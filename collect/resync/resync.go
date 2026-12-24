// Package resync는 한 유형의 객체를 정한 시각부터 다시 읽어 고침. 수집기의 버그를 고쳐 배포한 뒤에 씀.
// 규칙은 docs/design/resync.md에 있음.
package resync

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"ontology/collect/core"
	"ontology/collect/reconcile"
	"ontology/defs"
)

const (
	name       = "resync"         // 워크플로와 task queue의 이름
	parallel   = 4                // 프로세스마다 동시에 읽는 객체. 이벤트 수집과 나눠 쓰는 API 한도를 다 쓰지 않게 함
	pageEvents = 200              // 한 번에 읽는 이벤트
	pageIDs    = 200              // 워크플로가 한 번에 넘겨받는 객체
	readFor    = 30 * time.Second // 관계없는 이벤트만 이어질 때 활동 하나가 읽는 시간
	attempts   = 30               // 객체 하나를 다시 읽는 수. 간격이 1분까지 늘어 25분쯤임
	giveUp     = 10               // 성공 없이 이만큼 실패하면 출처나 DB의 장애로 보고 멈춤
)

// sources는 inbox의 이벤트로 수집하는 유형과 그 수집기. 정의의 common.writer와 같음.
var sources = map[string]string{
	"Alert":       "alert",
	"CheckRun":    "github",
	"Commit":      "github",
	"Deploy":      "deploy",
	"Incident":    "incident",
	"Issue":       "issue",
	"PullRequest": "github",
	"Repo":        "github",
}

// JobID는 유형의 재대조. cmd/collector의 reconcileJobs에 같은 ID가 있어야 함.
func JobID(typ string) string {
	return reconcile.Job{Source: sources[typ], Type: typ}.ID()
}

// Types는 다시 처리할 수 있는 유형.
func Types() []string { return slices.Sorted(maps.Keys(sources)) }

// Request는 다시 처리할 유형과, 관문이 이벤트를 받은 시각의 시작.
type Request struct {
	Type  string
	Since time.Time
}

// Report는 다시 처리한 결과. Temporal 기록에 남으므로 수만 둠.
type Report struct {
	Full      bool // 이벤트가 남아 있지 않아 저장된 객체 전부를 다시 읽음
	Changed   int
	Same      int
	Skipped   int // 저장된 버전이 출처보다 더 새것이거나, 출처에도 저장소에도 없음
	Invalid   int // DB가 거부함
	Failed    int // 재시도해도 읽거나 쓰지 못함
	Reconcile reconcile.Report
}

// cursor는 다시 처리하는 자리. 이벤트 수집기의 inbox_cursor와 관계없음.
type cursor struct {
	After int64 // 여기까지 읽음
	Until int64 // 시작할 때 inbox의 마지막 이벤트. 뒤의 이벤트는 수집기가 처리함
	Mark  int64 // 이 이벤트가 남아 있으면 After 뒤의 이벤트도 모두 남아 있음
}

// state는 다음 실행에 넘기는 자리.
type state struct {
	Started    time.Time // 이 시각 뒤에 읽힌 객체는 다시 읽지 않음
	Cursor     cursor
	Reconciled bool
	LastID     string // 전부 다시 읽기에서 마지막으로 넘긴 객체
	Failures   int    // 성공 없이 이어진 실패
	Report     Report
}

// resync는 구간의 이벤트가 가리키는 객체를 다시 읽고 재대조를 한 번 실행함. 이벤트가 남아 있지 않으면 저장된 객체 전부도 다시 읽음.
func resync(ctx workflow.Context, req Request, s *state) (Report, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: time.Minute,
		RetryPolicy:         &temporal.RetryPolicy{MaximumInterval: time.Minute, MaximumAttempts: attempts},
	})
	if s == nil {
		s = &state{}
		if err := workflow.ExecuteActivity(ctx, "Plan", req).Get(ctx, s); err != nil {
			return Report{}, err
		}
	}
	for !s.Report.Full && s.Cursor.After < s.Cursor.Until {
		var page eventPage
		if err := workflow.ExecuteActivity(ctx, "Events", req.Type, s.Cursor, s.Started).Get(ctx, &page); err != nil {
			return Report{}, err
		}
		if page.Lost {
			s.Report.Full = true
			break
		}
		s.Cursor = page.Cursor
		if err := reread(ctx, req, page.IDs, s); err != nil {
			return Report{}, err
		}
	}
	if !s.Reconciled {
		child := workflow.WithChildOptions(ctx, workflow.ChildWorkflowOptions{WorkflowID: workflowID(req.Type) + "-reconcile", TaskQueue: reconcile.Name})
		if err := workflow.ExecuteChildWorkflow(child, reconcile.Name, JobID(req.Type)).Get(ctx, &s.Report.Reconcile); err != nil {
			return Report{}, err
		}
		s.Reconciled = true
	}
	for s.Report.Full {
		var ids []string
		if err := workflow.ExecuteActivity(ctx, "Stored", req.Type, s.LastID, s.Started).Get(ctx, &ids); err != nil {
			return Report{}, err
		}
		if len(ids) == 0 {
			break
		}
		s.LastID = ids[len(ids)-1]
		if err := reread(ctx, req, ids, s); err != nil {
			return Report{}, err
		}
	}
	return s.Report, nil
}

// reread는 객체를 모두 다시 읽어 쓰고 결과를 셈. 기록이 길어졌으면 다음 실행으로 넘어가는 오류를 돌려줌.
func reread(ctx workflow.Context, req Request, ids []string, s *state) error {
	running := workflow.NewWaitGroup(ctx)
	succeeded, failed := false, 0
	for _, id := range ids {
		running.Add(1)
		workflow.Go(ctx, func(ctx workflow.Context) {
			defer running.Done()
			var result core.Result
			err := workflow.ExecuteActivity(ctx, "Sync", core.Ref{Type: req.Type, ID: id}).Get(ctx, &result)
			if temporal.IsCanceledError(err) {
				return
			}
			var refused *temporal.ApplicationError
			switch {
			case errors.As(err, &refused) && refused.Type() == core.Invalid:
				s.Report.Invalid++
			case err != nil:
				workflow.GetLogger(ctx).Error("객체를 고치지 못함", "id", id, "error", err)
				s.Report.Failed++
				failed++
				return
			case result == core.Changed:
				s.Report.Changed++
			case result == core.Same:
				s.Report.Same++
			default:
				s.Report.Skipped++
			}
			succeeded = true
		})
	}
	running.Wait(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	if succeeded {
		failed, s.Failures = 0, 0
	}
	s.Failures += failed
	if s.Failures >= giveUp {
		return temporal.NewNonRetryableApplicationError(fmt.Sprintf("객체 %d개를 연달아 고치지 못해 멈춤", s.Failures), "outage", nil)
	}
	if workflow.GetInfo(ctx).GetContinueAsNewSuggested() {
		return workflow.NewContinueAsNewError(ctx, name, req, s)
	}
	return nil
}

type activities struct {
	inbox   *pgxpool.Pool
	objects *pgxpool.Pool
	store   *core.Store
	sources map[string]core.Source
	log     *slog.Logger
}

func (a *activities) source(typ string) (core.Source, error) {
	if source := a.sources[sources[typ]]; source != nil {
		return source, nil
	}
	return nil, temporal.NewNonRetryableApplicationError(fmt.Sprintf("%s의 수집기가 설정되지 않음", typ), "unconfigured", nil)
}

// Plan은 다시 읽을 이벤트의 범위를 정함. 보관이 보장되는 30일보다 앞이면 전체 재대조로 바꿈.
func (a *activities) Plan(ctx context.Context, req Request) (*state, error) {
	if _, err := a.source(req.Type); err != nil {
		return nil, err
	}
	var future, kept bool
	var first, last *int64
	// 720시간은 bot-runtime의 inbox_drop_partition이 이벤트를 남겨 두는 기간. 시작할 id를 찾는 문장도 그 저장소의 rt-dedupe.md에 있음
	err := a.inbox.QueryRow(ctx, `SELECT $1 > now(), $1 >= now() - interval '720 hours',
		(SELECT min(id) FROM inbox WHERE received_at >= $1), (SELECT max(id) FROM inbox)`, req.Since).Scan(&future, &kept, &first, &last)
	if err != nil {
		return nil, fmt.Errorf("inbox의 범위 정하기: %w", err)
	}
	if future {
		return nil, temporal.NewNonRetryableApplicationError("시작 시각이 지금보다 뒤임", "future", nil)
	}
	s := &state{Report: Report{Full: !kept}}
	if kept && first != nil {
		s.Cursor = cursor{After: *first - 1, Until: *last, Mark: *first}
	}
	s.Started, err = a.store.Now(ctx) // 범위를 정한 뒤에 재야 이 시각 뒤에 읽힌 객체에 범위의 이벤트가 모두 반영돼 있음
	return s, err
}

type eventPage struct {
	Cursor cursor
	IDs    []string
	Lost   bool // 읽는 사이 보관 기간이 지나 지워진 이벤트가 있음
}

// Events는 at 뒤의 이벤트가 가리키는 typ의 객체. started 뒤에 이미 읽힌 객체는 뺌.
func (a *activities) Events(ctx context.Context, typ string, at cursor, started time.Time) (page eventPage, err error) {
	source, err := a.source(typ)
	if err != nil {
		return page, err
	}
	inbox := core.NewInbox(a.inbox)
	for expired := time.Now().Add(readFor); at.After < at.Until && len(page.IDs) == 0 && time.Now().Before(expired); {
		seen := map[string]bool{}
		next, err := inbox.Read(ctx, at.After, pageEvents, func(e core.Event) bool {
			refs, err := source.Refs(e)
			if err != nil {
				a.log.Error("이벤트를 건너뜀", "event", e.ID, "type", e.Type, "error", err)
			}
			for _, ref := range refs {
				if ref.Type == typ {
					seen[ref.ID] = true
				}
			}
			return len(seen) < pageIDs
		})
		if err != nil {
			return page, err
		}
		// 읽은 뒤에 확인해야 읽는 사이 지워진 것도 드러남. 파티션은 오래된 것부터 지워짐
		var kept bool
		if err := a.inbox.QueryRow(ctx, "SELECT EXISTS (SELECT FROM inbox WHERE id = $1)", at.Mark).Scan(&kept); err != nil {
			return page, fmt.Errorf("남은 이벤트 확인: %w", err)
		}
		if !kept || next == at.After {
			return eventPage{Lost: true}, nil
		}
		at.After, at.Mark = next, next
		page.IDs, err = a.ids(ctx, typ, `SELECT e.id FROM unnest($1::text[]) AS e (id)
			WHERE NOT EXISTS (SELECT FROM %s o WHERE o.id = e.id AND o.observed_at >= $2) ORDER BY e.id`,
			slices.Collect(maps.Keys(seen)), started)
		if err != nil {
			return page, err
		}
	}
	page.Cursor = at
	return page, nil
}

// Stored는 after 뒤의 저장된 객체 가운데 started 뒤에 읽히지 않은 것. 잘못 지운 것도 되살리도록 지운 객체를 포함함.
func (a *activities) Stored(ctx context.Context, typ, after string, started time.Time) ([]string, error) {
	return a.ids(ctx, typ, fmt.Sprintf("SELECT id FROM %%s WHERE id > $1 AND observed_at < $2 ORDER BY id LIMIT %d", pageIDs), after, started)
}

// ids는 수집기의 역할로 읽은 ID. sql의 %s는 typ의 표.
func (a *activities) ids(ctx context.Context, typ, sql string, args ...any) (ids []string, err error) {
	err = pgx.BeginTxFunc(ctx, a.objects, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+pgx.Identifier{"ontology_sync_" + sources[typ]}.Sanitize()); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, fmt.Sprintf(sql, pgx.Identifier{"obj_" + defs.TableName(typ)}.Sanitize()), args...)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("저장된 %s: %w", typ, err)
	}
	return ids, nil
}

// Sync는 객체 하나를 출처에서 다시 읽어 씀.
func (a *activities) Sync(ctx context.Context, ref core.Ref) (core.Result, error) {
	source, err := a.source(ref.Type)
	if err != nil {
		return "", err
	}
	result, err := a.store.Sync(ctx, source, ref)
	if errors.Is(err, core.ErrInvalid) {
		a.log.Error("객체를 건너뜀", "id", ref.ID, "error", err)
	}
	return result, core.ActivityError(err)
}

// Run은 이벤트 수집기의 프로세스에서 다시 처리하는 워커를 띄움. ctx가 끝나면 nil, 워커가 멈추면 오류.
func Run(ctx context.Context, c client.Client, inbox, objects *pgxpool.Pool, built []core.Source, log *slog.Logger) error {
	a := &activities{inbox: inbox, objects: objects, store: core.NewStore(objects), sources: map[string]core.Source{}, log: log}
	for _, source := range built {
		a.sources[source.Name()] = source
	}
	stopped := make(chan error, 1)
	w := worker.New(c, name, worker.Options{
		MaxConcurrentActivityExecutionSize: parallel,
		WorkerStopTimeout:                  10 * time.Second,
		OnFatalError:                       func(err error) { stopped <- err },
	})
	register(w, a)
	if err := w.Start(); err != nil {
		return err
	}
	defer w.Stop()
	select {
	case <-ctx.Done():
		return nil
	case err := <-stopped:
		return err
	}
}

func register(w worker.Registry, a *activities) {
	w.RegisterWorkflowWithOptions(resync, workflow.RegisterOptions{Name: name})
	for activityName, f := range map[string]any{"Plan": a.Plan, "Events": a.Events, "Stored": a.Stored, "Sync": a.Sync} {
		w.RegisterActivityWithOptions(f, activity.RegisterOptions{Name: activityName})
	}
}

func workflowID(typ string) string { return name + "-" + typ }

// Start는 다시 처리하기를 시작함. 같은 유형이 이미 실행 중이면 오류.
func Start(ctx context.Context, c client.Client, req Request) (client.WorkflowRun, error) {
	run, err := c.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID: workflowID(req.Type), TaskQueue: name, WorkflowExecutionErrorWhenAlreadyStarted: true,
	}, name, req, (*state)(nil))
	var running *serviceerror.WorkflowExecutionAlreadyStarted
	if errors.As(err, &running) {
		return nil, fmt.Errorf("%s가 이미 실행 중임", workflowID(req.Type))
	}
	return run, err
}
