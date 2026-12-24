package resync

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"ontology/collect/core"
	"ontology/collect/reconcile"
	"ontology/defs"
)

func TestSources_MatchDefinitions(t *testing.T) {
	schema, err := os.ReadFile("../../schema/ontology.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	validator, err := defs.NewValidator(schema)
	if err != nil {
		t.Fatal(err)
	}
	set, err := validator.LoadSet(os.DirFS("../.."))
	if err != nil {
		t.Fatal(err)
	}
	collectors := []string{"alert", "deploy", "github", "incident", "issue"} // cmd/collector의 sources
	want := map[string]string{}
	for typ, object := range set.Objects {
		if name, ok := strings.CutPrefix(string(object.Common.Writer), "source:"); ok && slices.Contains(collectors, name) {
			want[typ] = name
		}
	}
	if !maps.Equal(sources, want) {
		t.Errorf("유형과 수집기 %v, 정의는 %v", sources, want)
	}
}

// script는 활동의 답. 없는 답은 빈 값임.
type script struct {
	plan      state
	events    map[int64]eventPage // 키는 읽기 시작한 자리
	stored    map[string][]string // 키는 앞서 넘긴 마지막 객체
	sync      func(id string) (core.Result, error)
	reconcile error
	split     bool // 쪽마다 다음 실행으로 넘어감
}

const typ = "PullRequest"

// simulate는 Temporal의 시험 환경에서 끝날 때까지 실행하고 부른 순서를 돌려줌.
func simulate(t *testing.T, s script) (calls []string, report Report, err error) {
	t.Helper()
	var mu sync.Mutex
	call := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, fmt.Sprintf(format, args...))
	}
	req := Request{Type: typ, Since: time.Unix(0, 0).UTC()}
	var at *state
	for {
		var suite testsuite.WorkflowTestSuite
		suite.SetLogger(log.NewStructuredLogger(slog.New(slog.DiscardHandler)))
		env := suite.NewTestWorkflowEnvironment()
		env.SetContinueAsNewSuggested(s.split)
		activities := map[string]any{
			"Plan": func(Request) (*state, error) { return &s.plan, nil },
			"Events": func(_ string, at cursor, _ time.Time) (eventPage, error) {
				call("events %d", at.After)
				return s.events[at.After], nil
			},
			"Stored": func(_ string, after string, _ time.Time) ([]string, error) {
				call("stored %q", after)
				return s.stored[after], nil
			},
			"Sync": func(ref core.Ref) (core.Result, error) {
				if ref.Type != typ {
					t.Errorf("다시 읽은 유형 %s", ref.Type)
				}
				call("sync %s", ref.ID)
				if s.sync != nil {
					return s.sync(ref.ID)
				}
				return core.Changed, nil
			},
		}
		for name, f := range activities {
			env.RegisterActivityWithOptions(f, activity.RegisterOptions{Name: name})
		}
		env.RegisterWorkflowWithOptions(resync, workflow.RegisterOptions{Name: name})
		env.RegisterWorkflowWithOptions(func(_ workflow.Context, id string) (reconcile.Report, error) {
			call("%s", id)
			return reconcile.Report{Listed: 7}, s.reconcile
		}, workflow.RegisterOptions{Name: reconcile.Name})
		env.ExecuteWorkflow(name, req, at)

		err = env.GetWorkflowError()
		var again *workflow.ContinueAsNewError
		if errors.As(err, &again) {
			at = nil
			if err := converter.GetDefaultDataConverter().FromPayloads(again.Input, &req, &at); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err == nil {
			err = env.GetWorkflowResult(&report)
		}
		return calls, report, err
	}
}

func wantCalls(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("부른 순서 %q\n기대값 %q", got, want)
	}
}

func TestWorkflow_ReplaysThenReconciles(t *testing.T) {
	for _, split := range []bool{false, true} {
		calls, report, err := simulate(t, script{
			split:  split,
			plan:   state{Cursor: cursor{After: 4, Until: 9, Mark: 5}},
			events: map[int64]eventPage{4: {Cursor: cursor{7, 9, 7}, IDs: []string{"a"}}, 7: {Cursor: cursor{9, 9, 9}, IDs: []string{"b"}}},
		})
		wantCalls(t, calls, "events 4", "sync a", "events 7", "sync b", "reconcile-github-PullRequest")
		if want := (Report{Changed: 2, Reconcile: reconcile.Report{Listed: 7}}); err != nil || report != want {
			t.Errorf("결과 %+v, %v, 기대값 %+v", report, err, want)
		}
	}
}

func TestWorkflow_FullRereadsStored(t *testing.T) {
	for _, split := range []bool{false, true} {
		calls, report, err := simulate(t, script{
			split:  split,
			plan:   state{Report: Report{Full: true}},
			stored: map[string][]string{"": {"a"}, "a": {"b"}},
		})
		wantCalls(t, calls, "reconcile-github-PullRequest", `stored ""`, "sync a", `stored "a"`, "sync b", `stored "b"`)
		if want := (Report{Full: true, Changed: 2, Reconcile: reconcile.Report{Listed: 7}}); err != nil || report != want {
			t.Errorf("결과 %+v, %v, 기대값 %+v", report, err, want)
		}
	}
}

// 재처리하는 사이 이벤트가 지워지면 남은 것을 건너뛰지 않고 전체로 바꿈.
func TestWorkflow_LostEventsSwitchToFull(t *testing.T) {
	calls, report, err := simulate(t, script{
		plan:   state{Cursor: cursor{After: 4, Until: 9, Mark: 5}},
		events: map[int64]eventPage{4: {Cursor: cursor{7, 9, 7}, IDs: []string{"a"}}, 7: {Lost: true}},
		stored: map[string][]string{"": {"b"}},
	})
	wantCalls(t, calls, "events 4", "sync a", "events 7", "reconcile-github-PullRequest", `stored ""`, "sync b", `stored "b"`)
	if err != nil || !report.Full || report.Changed != 2 {
		t.Errorf("결과 %+v, %v", report, err)
	}
}

func TestWorkflow_CountsResults(t *testing.T) {
	results := map[string]func() (core.Result, error){
		"same":    func() (core.Result, error) { return core.Same, nil },
		"skipped": func() (core.Result, error) { return core.Skipped, nil },
		"invalid": func() (core.Result, error) { return "", core.ActivityError(core.ErrInvalid) },
		"broken":  func() (core.Result, error) { return "", temporal.NewNonRetryableApplicationError("500", "", nil) },
	}
	ids := slices.Collect(maps.Keys(results))
	for i := range giveUp { // 성공한 객체가 있으면 실패가 많아도 계속함
		ids = append(ids, fmt.Sprintf("broken-%d", i))
	}
	calls, report, err := simulate(t, script{
		plan:   state{Report: Report{Full: true}},
		stored: map[string][]string{"": ids, ids[len(ids)-1]: {"after"}},
		sync: func(id string) (core.Result, error) {
			id, _, _ = strings.Cut(id, "-")
			if f := results[id]; f != nil {
				return f()
			}
			return core.Changed, nil
		},
	})
	want := Report{Full: true, Changed: 1, Same: 1, Skipped: 1, Invalid: 1, Failed: giveUp + 1, Reconcile: reconcile.Report{Listed: 7}}
	if err != nil || report != want {
		t.Errorf("결과 %+v, %v, 기대값 %+v", report, err, want)
	}
	if !slices.Contains(calls, "sync after") {
		t.Error("실패한 객체 뒤의 객체를 읽지 않음")
	}
}

// 출처가 멈추면 남은 객체를 모두 실패시키며 끝까지 가지 않음.
func TestWorkflow_StopsOnOutage(t *testing.T) {
	stored, last := map[string][]string{}, ""
	for i := range 3 * giveUp {
		id := fmt.Sprintf("%02d", i)
		stored[last], last = []string{id}, id
	}
	calls, _, err := simulate(t, script{
		plan: state{Report: Report{Full: true}}, stored: stored,
		sync: func(string) (core.Result, error) {
			return "", temporal.NewNonRetryableApplicationError("503", "", nil)
		},
	})
	if err == nil || !strings.Contains(err.Error(), "연달아") {
		t.Errorf("오류 %v", err)
	}
	if last := calls[len(calls)-1]; last != fmt.Sprintf("sync %02d", giveUp-1) {
		t.Errorf("마지막으로 한 일 %q", last)
	}
}

func TestWorkflow_ReconcileFailure(t *testing.T) {
	calls, _, err := simulate(t, script{plan: state{Report: Report{Full: true}}, reconcile: errors.New("목록을 읽지 못함")})
	if err == nil {
		t.Error("재대조의 실패가 성공으로 끝남")
	}
	wantCalls(t, calls, "reconcile-github-PullRequest")
}
