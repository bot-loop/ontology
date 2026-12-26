package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

// script는 수집기 하나의 이벤트를 흉내 냄. 읽은 자리마다 다음 페이지를 돌려주고 없으면 pollFor를 기다림.
type script struct {
	pages map[int64]progress
	sync  func(Ref) error
}

// simulate는 Temporal의 시험 환경에서 워크플로 한 실행을 돌리고, 옮긴 커서와 다음 실행에 넘긴 자리를 돌려줌.
func simulate(t *testing.T, start opened, state map[string]*progress, scripts map[string]script) (advanced []int64, next map[string]*progress) {
	t.Helper()
	var suite testsuite.WorkflowTestSuite
	suite.SetLogger(log.NewStructuredLogger(slog.New(slog.DiscardHandler)))
	env := suite.NewTestWorkflowEnvironment()
	env.SetTestTimeout(20 * time.Second)
	var mu sync.Mutex
	register := func(name string, f any) { env.RegisterActivityWithOptions(f, activity.RegisterOptions{Name: name}) }
	register("Open", func() (opened, error) { return start, nil })
	register("Advance", func(last int64) error {
		mu.Lock()
		defer mu.Unlock()
		advanced = append(advanced, last)
		return nil
	})
	queue := func(ctx context.Context) script { return scripts[activity.GetInfo(ctx).TaskQueue] }
	register("Next", func(ctx context.Context, after int64) (progress, error) {
		if page, ok := queue(ctx).pages[after]; ok {
			return page, nil
		}
		if activity.GetInfo(ctx).Attempt == 1 {
			return progress{}, retryIn(pollFor) // 가짜 시계는 실행 중인 활동이 없을 때만 감
		}
		return progress{After: after}, nil
	})
	register("Sync", func(ctx context.Context, ref Ref) (Result, error) {
		if f := queue(ctx).sync; f != nil {
			return Same, f(ref)
		}
		return Same, nil
	})
	env.RegisterWorkflowWithOptions(collectInbox, workflow.RegisterOptions{Name: WorkflowID})
	env.ExecuteWorkflow(WorkflowID, state)

	var again *workflow.ContinueAsNewError
	if err := env.GetWorkflowError(); !errors.As(err, &again) {
		t.Fatalf("새 실행으로 넘어가지 않음: %v", err)
	}
	if err := converter.GetDefaultDataConverter().FromPayloads(again.Input, &next); err != nil {
		t.Fatal(err)
	}
	return advanced, next
}

// retryIn은 wait 뒤에 다시 부르게 하는 오류. 시험 환경은 재시도를 10번에서 멈추므로 끝나지 않는 장애는 긴 간격으로 흉내 냄.
func retryIn(wait time.Duration) error {
	return temporal.NewApplicationErrorWithOptions("출처 오류", "test", temporal.ApplicationErrorOptions{NextRetryDelay: wait})
}

func wantState(t *testing.T, got, want map[string]*progress) {
	t.Helper()
	if !maps.EqualFunc(got, want, func(a, b *progress) bool { return a.After == b.After && slices.Equal(a.Pending, b.Pending) }) {
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(want)
		t.Errorf("넘긴 자리 %s, 기대값 %s", a, b)
	}
}

func issue(id string) Ref { return Ref{"Issue", "issue:" + id} }

func TestWorkflow_AdvancesToSlowestSource(t *testing.T) {
	advanced, next := simulate(t, opened{5, []string{"github", "issue"}}, nil, map[string]script{
		"collect-github": {pages: map[int64]progress{5: {After: 12, Pending: []pendingRef{{8, issue("1")}}}}},
		"collect-issue":  {pages: map[int64]progress{5: {After: 20}}},
	})
	if len(advanced) == 0 || !slices.IsSorted(advanced) || advanced[len(advanced)-1] != 12 {
		t.Errorf("옮긴 커서 %v, 마지막은 12여야 함", advanced)
	}
	wantState(t, next, map[string]*progress{"github": {After: 12}, "issue": {After: 20}})
}

// 한 객체가 계속 실패해도 같은 수집기의 뒤 이벤트는 처리되고, 커서는 그 이벤트 앞에 머묾.
func TestWorkflow_StuckObjectHoldsOnlyCursor(t *testing.T) {
	var mu sync.Mutex
	done := map[string]bool{}
	advanced, next := simulate(t, opened{0, []string{"issue"}}, nil, map[string]script{
		"collect-issue": {
			pages: map[int64]progress{
				0: {After: 5, Pending: []pendingRef{{3, issue("ok")}, {4, issue("stuck")}}},
				5: {After: 9, Pending: []pendingRef{{8, issue("later")}}},
			},
			sync: func(ref Ref) error {
				mu.Lock()
				defer mu.Unlock()
				if ref == issue("stuck") {
					return retryIn(time.Hour)
				}
				done[ref.ID] = true
				return nil
			},
		},
	})
	if !done["issue:ok"] || !done["issue:later"] {
		t.Errorf("처리한 객체 %v", done)
	}
	for _, last := range advanced {
		if last > 3 {
			t.Errorf("쓰지 못한 이벤트 4를 커서 %d가 지나감", last)
		}
	}
	wantState(t, next, map[string]*progress{"issue": {After: 9, Pending: []pendingRef{{4, issue("stuck")}}}})
}

// 출처가 멈추면 이벤트는 inbox에 남고, 서버의 활동 수 상한을 넘기지 않음.
func TestWorkflow_StopsReadingDuringOutage(t *testing.T) {
	first := progress{After: 5}
	for i := range maxPending + 50 {
		first.Pending = append(first.Pending, pendingRef{4, issue(strconv.Itoa(i))})
	}
	var mu sync.Mutex
	tried := map[Ref]bool{}
	advanced, next := simulate(t, opened{0, []string{"issue"}}, nil, map[string]script{
		"collect-issue": {
			pages: map[int64]progress{0: first, 5: {After: 9}},
			sync: func(ref Ref) error {
				mu.Lock()
				defer mu.Unlock()
				tried[ref] = true
				return retryIn(time.Hour)
			},
		},
	})
	if len(tried) != maxPending {
		t.Errorf("동시에 재시도한 객체 %d개, 기대값 %d", len(tried), maxPending)
	}
	if !slices.Equal(advanced, []int64{3}) {
		t.Errorf("옮긴 커서 %v, 기대값 3", advanced)
	}
	wantState(t, next, map[string]*progress{"issue": &first})
}

func TestWorkflow_SkipsInvalidObject(t *testing.T) {
	calls := 0
	advanced, next := simulate(t, opened{0, []string{"issue"}}, nil, map[string]script{
		"collect-issue": {
			pages: map[int64]progress{0: {After: 5, Pending: []pendingRef{{4, issue("1")}}}},
			sync: func(Ref) error {
				calls++
				return temporal.NewNonRetryableApplicationError("값 오류", "invalid", nil)
			},
		},
	})
	if calls != 1 {
		t.Errorf("다시 읽어도 같은 객체를 %d번 읽음", calls)
	}
	if !slices.Contains(advanced, 5) {
		t.Errorf("옮긴 커서 %v, 5까지 가야 함", advanced)
	}
	wantState(t, next, map[string]*progress{"issue": {After: 5}})
}

// 앞 실행에서 넘겨받은 객체를 마저 쓰고, 목록에 없는 수집기의 자리를 지키고, 새 수집기는 커서부터 읽음.
func TestWorkflow_ResumesState(t *testing.T) {
	var mu sync.Mutex
	var synced []Ref
	state := map[string]*progress{
		"github": {After: 30},
		"issue":  {After: 25, Pending: []pendingRef{{11, issue("1")}}},
	}
	advanced, next := simulate(t, opened{10, []string{"github", "alert"}}, state, map[string]script{
		"collect-alert": {pages: map[int64]progress{10: {After: 40}}},
		"collect-issue": {sync: func(ref Ref) error {
			mu.Lock()
			defer mu.Unlock()
			synced = append(synced, ref)
			return nil
		}},
	})
	if !slices.Equal(synced, []Ref{issue("1")}) {
		t.Errorf("쓴 객체 %v", synced)
	}
	if len(advanced) == 0 || advanced[len(advanced)-1] != 25 {
		t.Errorf("옮긴 커서 %v, 마지막은 25여야 함", advanced)
	}
	wantState(t, next, map[string]*progress{"alert": {After: 40}, "github": {After: 30}, "issue": {After: 25}})
}

// 출처가 정한 대기 시간은 Temporal의 다음 재시도 간격이 됨. 빠지면 기본 간격으로 제한 중인 출처를 다시 부름.
func TestActivityError(t *testing.T) {
	var app *temporal.ApplicationError
	err := ActivityError(fmt.Errorf("읽기: %w", &RetryAfterError{Wait: 7 * time.Minute, Err: errors.New("한도")}))
	if !errors.As(err, &app) || app.NextRetryDelay() != 7*time.Minute || app.NonRetryable() {
		t.Errorf("기다릴 시간이 있는 오류 %v", err)
	}
}
