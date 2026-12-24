package reconcile

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"ontology/collect/core"
)

const (
	window      = 7 * 24 * time.Hour // Commit의 목록이 거슬러 가는 기간
	rereadLimit = 1000               // 저장소의 표지가 바뀌어 다시 읽는 객체. 이벤트 수집과 나눠 쓰는 한도를 다 쓰지 않게 함
	giveUpAfter = 10                 // 연달아 이만큼 실패하면 출처나 DB의 장애로 보고 멈춤
)

// GitHubSource는 *github.Source. List는 끝까지 읽지 못하면 오류를 돌려줌.
type GitHubSource interface {
	core.Source
	List(ctx context.Context, typ string, since time.Time, visit func(core.Ref) error) error
}

// GitHub은 GitHub의 유형마다의 재대조. db는 ontology_sync로 접속한 풀.
func GitHub(source GitHubSource, db *pgxpool.Pool, log *slog.Logger) []Job {
	g := &gitHub{source, db, core.NewStore(db), log}
	var jobs []Job
	for _, typ := range []string{"Repo", "PullRequest", "Commit", "CheckRun"} {
		jobs = append(jobs, Job{Source: source.Name(), Type: typ, Run: func(ctx context.Context) (Report, error) { return g.reconcile(ctx, typ) }})
	}
	return jobs
}

type gitHub struct {
	source GitHubSource
	db     *pgxpool.Pool
	store  *core.Store
	log    *slog.Logger
}

// absent는 목록에 있어야 하는데 이번에 읽지 못한 객체. $1은 목록을 읽기 시작한 시각.
// 커밋은 목록에서 빠질 이유가 지워진 것 말고도 많아(다른 브랜치) 넣지 않음.
var absent = map[string]string{
	"Repo":        `SELECT id FROM obj_repo WHERE deleted_at IS NULL AND observed_at < $1 ORDER BY id`,
	"PullRequest": `SELECT id FROM obj_pull_request WHERE deleted_at IS NULL AND observed_at < $1 AND (state IS NULL OR state = 'open') ORDER BY id`,
	"CheckRun":    `SELECT id FROM obj_check_run WHERE deleted_at IS NULL AND observed_at < $1 AND status IS DISTINCT FROM 'completed' ORDER BY id`,
}

// inRepo는 저장소에 딸린 객체 o와 그 저장소의 ID.
var inRepo = map[string]string{
	"PullRequest": `obj_pull_request o JOIN obj_repo r ON r.id = 'repo:' || substring(o.id FROM '^pr:(.+)#')`,
	"Commit":      `obj_commit o JOIN obj_repo r ON r.id = 'repo:' || substring(o.id FROM '^commit:(.+)@')`,
	"CheckRun":    `obj_check_run o JOIN link_check_for l ON l.from_id = o.id JOIN obj_repo r ON r.id = 'repo:' || substring(l.to_id FROM '^commit:(.+)@')`,
}

// outdated는 저장소와 표지가 다르거나, 저장소와 함께 지우거나 되살려야 하는 객체. 닫힌 PR과 옛 커밋은 목록에 없어 여기서만 나옴.
// 되살릴 것은 저장소가 마지막으로 바뀐 뒤 한 번만 읽음.
const outdated = `SELECT o.id FROM %s
	WHERE o.deleted_at IS NULL AND (r.deleted_at IS NOT NULL OR o.markings <> r.markings)
	   OR o.deleted_at IS NOT NULL AND r.deleted_at IS NULL AND o.observed_at < r.valid_from
	ORDER BY o.observed_at, o.id`

// reconcile은 목록의 객체를 모두 다시 읽어 쓰고, 목록에 없는 저장된 객체를 하나씩 확인함.
// 목록에 없다는 것만으로 지우지 않음. 출처가 없다고 답한 객체만 지움.
func (g *gitHub) reconcile(ctx context.Context, typ string) (report Report, err error) {
	started, err := g.store.Now(ctx)
	if err != nil {
		return report, err
	}
	var listed []core.Ref
	err = patiently(ctx, func() error {
		listed = nil
		return g.source.List(ctx, typ, started.Add(-window), func(ref core.Ref) error {
			listed = append(listed, ref)
			return nil
		})
	})
	if err != nil { // 일부만 읽은 목록으로는 없는 객체를 가릴 수 없음
		return report, fmt.Errorf("%s 목록: %w", typ, err)
	}
	slices.SortFunc(listed, func(a, b core.Ref) int { return cmp.Compare(a.ID, b.ID) })
	listed = slices.Compact(listed) // 한 커밋이 두 PR의 head이면 그 체크가 두 번 나옴
	report.Listed = len(listed)
	if err := g.sync(ctx, listed, &report); err != nil {
		return report, err
	}

	if absent[typ] != "" {
		refs, err := g.stored(ctx, typ, absent[typ], started)
		if err != nil {
			return report, err
		}
		seen := map[core.Ref]bool{}
		for _, ref := range listed {
			seen[ref] = true
		}
		refs = slices.DeleteFunc(refs, func(ref core.Ref) bool { return seen[ref] }) // 앞에서 쓰지 못한 객체
		if err := g.sync(ctx, refs, &report); err != nil {
			return report, err
		}
	}
	if inRepo[typ] != "" {
		refs, err := g.stored(ctx, typ, fmt.Sprintf(outdated, inRepo[typ]))
		if err != nil {
			return report, err
		}
		report.Left = max(0, len(refs)-rereadLimit)
		if err := g.sync(ctx, refs[:len(refs)-report.Left], &report); err != nil {
			return report, err
		}
	}
	return report, nil
}

// sync는 refs를 하나씩 다시 읽어 씀. 객체 하나의 실패는 세고 넘어감. 다음 주기에 다시 읽음.
func (g *gitHub) sync(ctx context.Context, refs []core.Ref, report *Report) error {
	failures := 0
	for _, ref := range refs {
		var result core.Result
		err := patiently(ctx, func() (err error) {
			result, err = g.store.Sync(ctx, g.source, ref)
			return err
		})
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, core.ErrInvalid):
			report.Invalid++
			g.log.Error("객체를 건너뜀", "source", g.source.Name(), "id", ref.ID, "error", err)
		case err != nil:
			report.Failed++
			g.log.Error("객체를 다음 주기로 미룸", "source", g.source.Name(), "id", ref.ID, "error", err)
			if failures++; failures == giveUpAfter {
				return fmt.Errorf("객체 %d개를 연달아 맞추지 못함: %w", failures, err)
			}
			continue
		case result == core.Changed:
			report.Drift++
		}
		failures = 0
	}
	return nil
}

// stored는 수집기의 역할로 읽은 typ의 객체.
func (g *gitHub) stored(ctx context.Context, typ, sql string, args ...any) (refs []core.Ref, err error) {
	err = pgx.BeginTxFunc(ctx, g.db, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+pgx.Identifier{"ontology_sync_" + g.source.Name()}.Sanitize()); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, sql, args...)
		if err != nil {
			return err
		}
		refs, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (core.Ref, error) {
			ref := core.Ref{Type: typ}
			return ref, row.Scan(&ref.ID)
		})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("저장된 %s: %w", typ, err)
	}
	return refs, nil
}

// patiently는 출처가 정한 시간을 기다려 다시 부름.
func patiently(ctx context.Context, call func() error) error {
	for {
		err := call()
		var later *core.RetryAfterError
		if !errors.As(err, &later) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(later.Wait):
		}
	}
}
