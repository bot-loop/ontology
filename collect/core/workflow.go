package core

import (
	"context"
	"errors"
	"maps"
	"math"
	"slices"
	"sync"
	"time"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

// WorkflowID는 inbox를 읽는 워크플로의 ID, 이름, task queue. 네임스페이스에 하나만 돔.
const WorkflowID = "collect-inbox"

// Invalid는 ActivityError가 ErrInvalid에 붙이는 오류의 종류.
const Invalid = "invalid"

const (
	runFor     = 10 * time.Minute // 이만큼 지나면 새 실행으로 넘어가 새 버전이 더한 수집기를 읽음
	pollFor    = 30 * time.Second // 이벤트가 없을 때 활동 하나가 기다리는 시간
	pollEvery  = time.Second
	pageEvents = 50
	pageRefs   = 200
	maxPending = 100 // 수집기마다 동시에 재시도하는 객체. 차면 inbox를 더 읽지 않음
	concurrent = 8   // 프로세스에서 수집기마다 동시에 실행하는 활동
)

// queueOf는 수집기의 task queue. 한 출처가 느려도 다른 수집기의 자리를 차지하지 않게 나눔.
func queueOf(source string) string { return "collect-" + source }

// pendingRef는 아직 쓰지 못한 객체와 그 객체를 가리킨 이벤트.
type pendingRef struct {
	Event int64
	Ref   Ref
}

// progress는 수집기 하나의 자리. 다음 실행에 그대로 넘김.
type progress struct {
	After   int64 // 여기까지 읽음
	Pending []pendingRef
}

// done은 모두 처리한 마지막 이벤트.
func (p *progress) done() int64 {
	last := p.After
	for _, ref := range p.Pending {
		last = min(last, ref.Event-1)
	}
	return last
}

type opened struct {
	Cursor  int64
	Sources []string
}

// collectInbox는 수집기마다 따로 이벤트를 읽고, 모든 수집기가 처리한 곳까지 커서를 옮김.
// 수집기를 state에서 빼지 않음. 배포 중에 이전 버전이 목록을 돌려줘도 새 수집기의 이벤트를 건너뛰지 않음.
func collectInbox(ctx workflow.Context, state map[string]*progress) error {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: time.Minute,
		RetryPolicy:         &temporal.RetryPolicy{MaximumInterval: time.Minute},
	})
	var start opened
	if err := workflow.ExecuteActivity(ctx, "Open").Get(ctx, &start); err != nil {
		return err
	}
	if state == nil {
		state = map[string]*progress{}
	}
	for _, name := range start.Sources {
		if state[name] == nil {
			state[name] = &progress{After: start.Cursor}
		}
	}
	cursor := start.Cursor
	advance := func(ctx workflow.Context) error {
		last := int64(math.MaxInt64)
		for _, name := range slices.Sorted(maps.Keys(state)) {
			last = min(last, state[name].done())
		}
		if last <= cursor {
			return nil
		}
		cursor = last
		return workflow.ExecuteActivity(ctx, "Advance", last).Get(ctx, nil)
	}
	for _, name := range slices.Sorted(maps.Keys(state)) {
		workflow.GoNamed(ctx, name, func(ctx workflow.Context) {
			if err := collect(ctx, name, state[name], advance); !temporal.IsCanceledError(err) {
				workflow.GetLogger(ctx).Error("수집기가 멈춤. 다음 실행에서 이어 감", "source", name, "error", err)
			}
		})
	}
	_, err := workflow.AwaitWithTimeout(ctx, runFor, func() bool { return workflow.GetInfo(ctx).GetContinueAsNewSuggested() })
	if err != nil {
		return err
	}
	return workflow.NewContinueAsNewError(ctx, WorkflowID, state)
}

// collect는 수집기 하나의 이벤트를 계속 읽음. 쓰지 못한 객체는 재시도하면서 뒤의 이벤트를 읽음.
func collect(ctx workflow.Context, name string, p *progress, advance func(workflow.Context) error) error {
	local := workflow.WithTaskQueue(ctx, queueOf(name))
	running := workflow.NewSemaphore(ctx, maxPending)
	launch := func(ref pendingRef) {
		workflow.Go(local, func(ctx workflow.Context) {
			if running.Acquire(ctx, 1) != nil {
				return // 워크플로가 취소됨
			}
			defer running.Release(1)
			err := workflow.ExecuteActivity(ctx, "Sync", ref.Ref).Get(ctx, nil)
			if temporal.IsCanceledError(err) {
				return
			}
			if err != nil { // 재시도할 오류는 여기 오지 않음
				workflow.GetLogger(ctx).Error("객체를 건너뜀", "source", name, "id", ref.Ref.ID, "event", ref.Event, "error", err)
			}
			p.Pending = slices.DeleteFunc(p.Pending, func(other pendingRef) bool { return other == ref })
		})
	}
	for _, ref := range p.Pending {
		launch(ref)
	}
	for {
		if err := workflow.Await(ctx, func() bool { return len(p.Pending) < maxPending }); err != nil {
			return err
		}
		var page progress
		if err := workflow.ExecuteActivity(local, "Next", p.After).Get(ctx, &page); err != nil {
			return err
		}
		p.After, p.Pending = page.After, append(p.Pending, page.Pending...)
		for _, ref := range page.Pending {
			launch(ref)
		}
		if err := advance(ctx); err != nil {
			return err
		}
	}
}

// inboxActivities는 WorkflowID 큐의 활동.
type inboxActivities struct {
	inbox   *Inbox
	sources []string
}

func (a *inboxActivities) Open(ctx context.Context) (opened, error) {
	cursor, err := a.inbox.Cursor(ctx)
	return opened{cursor, a.sources}, err
}

func (a *inboxActivities) Advance(ctx context.Context, last int64) error {
	return a.inbox.Advance(ctx, last)
}

// sourceActivities는 수집기의 큐에 등록하는 활동.
type sourceActivities struct {
	source Source
	inbox  *Inbox
	store  *Store
}

// Next는 이 수집기의 객체를 가리키는 이벤트가 올 때까지 많아야 pollFor 동안 읽음.
func (a *sourceActivities) Next(ctx context.Context, after int64) (progress, error) {
	page := progress{After: after}
	seen := map[Ref]bool{}
	expired := time.After(pollFor)
	for {
		next, err := a.inbox.Read(ctx, page.After, pageEvents, func(e Event) bool {
			refs, err := a.source.Refs(e)
			if err != nil {
				activity.GetLogger(ctx).Error("이벤트를 건너뜀", "event", e.ID, "type", e.Type, "error", err)
			}
			for _, ref := range refs {
				if !seen[ref] {
					seen[ref] = true
					page.Pending = append(page.Pending, pendingRef{e.ID, ref})
				}
			}
			return len(page.Pending) < pageRefs
		})
		if err != nil {
			return progress{}, err
		}
		wait := pollEvery
		if next > page.After {
			wait = 0 // 관계없는 이벤트만 읽음. 밀린 이벤트가 많아도 expired에서 읽은 자리를 돌려줌
		}
		page.After = next
		if len(page.Pending) > 0 {
			return page, nil
		}
		select {
		case <-expired:
			return page, nil
		case <-activity.GetWorkerStopChannel(ctx):
			return page, nil
		case <-ctx.Done():
			return progress{}, ctx.Err()
		case <-time.After(wait):
		}
	}
}

// Sync는 객체 하나를 출처에서 다시 읽어 씀.
func (a *sourceActivities) Sync(ctx context.Context, ref Ref) (Result, error) {
	result, err := a.store.Sync(ctx, a.source, ref)
	return result, ActivityError(err)
}

// ActivityError는 Store.Sync의 오류를 Temporal의 재시도 규칙에 맞춤. ErrInvalid는 재시도하지 않고, RetryAfterError는 출처가 정한 시간 뒤에 재시도함.
func ActivityError(err error) error {
	var later *RetryAfterError
	switch {
	case errors.Is(err, ErrInvalid):
		return temporal.NewNonRetryableApplicationError(err.Error(), Invalid, nil)
	case errors.As(err, &later):
		return temporal.NewApplicationErrorWithOptions(err.Error(), "retry_after", temporal.ApplicationErrorOptions{NextRetryDelay: later.Wait})
	}
	return err
}

// Run은 수집기들의 워커를 띄우고 inbox 워크플로가 없으면 시작함. ctx가 끝나거나 워커가 멈추면 돌아옴.
func Run(ctx context.Context, c client.Client, inbox *Inbox, store *Store, sources []Source) error {
	if len(sources) == 0 {
		return errors.New("수집기가 없음")
	}
	stopped := make(chan error, len(sources)+1)
	options := worker.Options{
		MaxConcurrentActivityExecutionSize: concurrent,
		WorkerStopTimeout:                  10 * time.Second,
		OnFatalError:                       func(err error) { stopped <- err },
	}
	names := make([]string, len(sources))
	for i, source := range sources {
		names[i] = source.Name()
	}
	hub := worker.New(c, WorkflowID, options)
	hub.RegisterWorkflowWithOptions(collectInbox, workflow.RegisterOptions{Name: WorkflowID})
	hub.RegisterActivity(&inboxActivities{inbox, names})
	workers := []worker.Worker{hub}
	options.DisableWorkflowWorker = true
	for _, source := range sources {
		w := worker.New(c, queueOf(source.Name()), options)
		w.RegisterActivity(&sourceActivities{source, inbox, store})
		workers = append(workers, w)
	}
	var stopping sync.WaitGroup
	defer stopping.Wait()
	for _, w := range workers {
		if err := w.Start(); err != nil {
			return err
		}
		defer stopping.Go(w.Stop)
	}
	if _, err := c.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID:                       WorkflowID,
		TaskQueue:                WorkflowID,
		WorkflowIDConflictPolicy: enums.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING,
	}, WorkflowID, map[string]*progress(nil)); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return nil
	case err := <-stopped:
		return err
	}
}
