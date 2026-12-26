//go:build integration

package schedule

import (
	"bytes"
	"context"
	"testing"
	"time"

	"go.temporal.io/api/enums/v1"
	schedulepb "go.temporal.io/api/schedule/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
	"google.golang.org/grpc"
)

const temporalCLI = "v1.11.0" // collect/core와 같은 판

// TestTemporal은 서버의 두 예약 구현에서 모두 실행함. 충돌한 갱신을 workflow는 오류 없이 버리고 chasm은 거부함.
func TestTemporal(t *testing.T) {
	for name, args := range map[string][]string{
		"workflow": nil,
		"chasm": {
			"--dynamic-config-value", "history.enableChasm=true",
			"--dynamic-config-value", "history.enableCHASMSchedulerCreation=true",
			"--dynamic-config-value", "history.chasmSchedulerCreationRolloutPercent=100",
		},
	} {
		t.Run(name, func(t *testing.T) {
			server, err := testsuite.StartDevServer(t.Context(), testsuite.DevServerOptions{
				CachedDownload: testsuite.CachedDownload{Version: temporalCLI}, ClientOptions: &client.Options{}, LogLevel: "error", ExtraArgs: args,
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := server.Stop(); err != nil {
					t.Error(err)
				}
			})
			c := server.Client()
			t.Run("SDK로_만든_예약", func(t *testing.T) { testCreatedBySDK(t, c) })
			t.Run("다른_정의", func(t *testing.T) { testChanged(t, c) })
			t.Run("읽고_쓰는_사이에_멈춤", func(t *testing.T) { testPausedBetween(t, c, name == "chasm") })
		})
	}
}

func describe(t *testing.T, c client.Client, id string) *workflowservice.DescribeScheduleResponse {
	t.Helper()
	got, err := c.WorkflowService().DescribeSchedule(t.Context(), &workflowservice.DescribeScheduleRequest{
		Namespace: client.DefaultNamespace, ScheduleId: id,
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func ensure(t *testing.T, c client.Client, want Definition) {
	t.Helper()
	if err := Ensure(t.Context(), c, client.DefaultNamespace, want); err != nil {
		t.Fatal(err)
	}
}

// 앞 버전이 SDK로 만들어 둔 예약과 Ensure가 만든 예약 모두, 정의가 같으면 고치지 않음.
func testCreatedBySDK(t *testing.T, c client.Client) {
	for id, test := range map[string]struct {
		spec client.ScheduleSpec
		want Definition
	}{
		"sdk-interval": {
			client.ScheduleSpec{Intervals: []client.ScheduleIntervalSpec{{Every: time.Hour}}},
			Definition{Spec: Every(time.Hour), Args: []any{"sdk-interval"}},
		},
		"sdk-daily": {
			client.ScheduleSpec{Calendars: []client.ScheduleCalendarSpec{{Hour: []client.ScheduleRange{{Start: 18}}}}},
			Definition{Spec: Daily(18)},
		},
	} {
		want := test.want
		want.ID, want.Workflow, want.TaskQueue, want.CatchupWindow = id, "w", "q", time.Hour
		if _, err := c.ScheduleClient().Create(t.Context(), client.ScheduleOptions{
			ID: id, Spec: test.spec, Overlap: enums.SCHEDULE_OVERLAP_POLICY_SKIP, CatchupWindow: time.Hour,
			Action: &client.ScheduleWorkflowAction{ID: id, Workflow: "w", TaskQueue: "q", Args: want.Args},
		}); err != nil {
			t.Fatal(err)
		}
		sdk := describe(t, c, id)
		ensure(t, c, want)
		if got := describe(t, c, id); got.Info.UpdateTime.AsTime().Unix() > 0 || !bytes.Equal(got.ConflictToken, sdk.ConflictToken) {
			t.Errorf("%s: 같은 정의인데 고침. 갱신 시각 %v", id, got.Info.UpdateTime.AsTime())
		}

		want.ID, want.Args = "new-"+id, nil
		ensure(t, c, want)
		created := describe(t, c, want.ID)
		if !same(&schedulepb.Schedule{Policies: created.Schedule.Policies}, &schedulepb.Schedule{Policies: sdk.Schedule.Policies}) {
			t.Errorf("%s: 정책 %v, SDK로 만든 것 %v", want.ID, created.Schedule.Policies, sdk.Schedule.Policies)
		}
		ensure(t, c, want)
		if got := describe(t, c, want.ID); got.Info.UpdateTime.AsTime().Unix() > 0 || !bytes.Equal(got.ConflictToken, created.ConflictToken) {
			t.Errorf("%s: 같은 정의인데 고침. 갱신 시각 %v", want.ID, got.Info.UpdateTime.AsTime())
		}
	}
}

// 주기와 실행할 것 가운데 하나만 달라도 고침. 정책은 그대로 둠.
func testChanged(t *testing.T, c client.Client) {
	want := Definition{ID: "changed", Spec: Every(time.Hour), Workflow: "w", TaskQueue: "q", Args: []any{"a"}, CatchupWindow: time.Hour}
	ensure(t, c, want)
	policies := describe(t, c, want.ID).Schedule.Policies
	for name, change := range map[string]func(){
		"주기":         func() { want.Spec = Every(2 * time.Hour) },
		"워크플로":       func() { want.Workflow = "w2" },
		"task queue": func() { want.TaskQueue = "q2" },
		"인자":         func() { want.Args = []any{"b"} },
	} {
		change()
		want.CatchupWindow += time.Hour
		ensure(t, c, want)
		got := describe(t, c, want.ID).Schedule
		start := got.Action.GetStartWorkflow()
		if got.Spec.Interval[0].Interval.AsDuration() != want.Spec.Interval[0].Interval.AsDuration() ||
			start.WorkflowType.Name != want.Workflow || start.TaskQueue.Name != want.TaskQueue ||
			string(start.Input.Payloads[0].Data) != `"`+want.Args[0].(string)+`"` {
			t.Errorf("%s를 바꾼 뒤 %v", name, got)
		}
		if !same(&schedulepb.Schedule{Policies: got.Policies}, &schedulepb.Schedule{Policies: policies}) {
			t.Errorf("%s를 바꾼 뒤 정책 %v, 앞의 정책 %v", name, got.Policies, policies)
		}
	}
}

// racing은 처음 읽은 직후에 between을 부르고, 갱신의 응답을 모음.
type racing struct {
	workflowservice.WorkflowServiceClient
	between func()
	updates []error
}

// through는 WorkflowService만 바꾼 클라이언트.
type through struct {
	client.Client
	service *racing
}

func (c through) WorkflowService() workflowservice.WorkflowServiceClient { return c.service }

func (r *racing) DescribeSchedule(ctx context.Context, in *workflowservice.DescribeScheduleRequest, opts ...grpc.CallOption) (*workflowservice.DescribeScheduleResponse, error) {
	got, err := r.WorkflowServiceClient.DescribeSchedule(ctx, in, opts...)
	if between := r.between; between != nil {
		r.between = nil
		between()
	}
	return got, err
}

func (r *racing) UpdateSchedule(ctx context.Context, in *workflowservice.UpdateScheduleRequest, opts ...grpc.CallOption) (*workflowservice.UpdateScheduleResponse, error) {
	got, err := r.WorkflowServiceClient.UpdateSchedule(ctx, in, opts...)
	r.updates = append(r.updates, err)
	return got, err
}

func testPausedBetween(t *testing.T, c client.Client, refuses bool) {
	want := Definition{ID: "paused", Spec: Every(2 * time.Hour), Workflow: "w", TaskQueue: "q", CatchupWindow: time.Hour}
	ensure(t, c, want)
	r := &racing{WorkflowServiceClient: c.WorkflowService(), between: func() {
		if err := c.ScheduleClient().GetHandle(t.Context(), want.ID).Pause(t.Context(), client.SchedulePauseOptions{Note: "점검"}); err != nil {
			t.Error(err)
		}
	}}
	want.Spec = Every(time.Hour)
	ensure(t, through{c, r}, want)
	got := describe(t, c, want.ID).Schedule
	if !got.State.Paused || got.State.Notes != "점검" {
		t.Errorf("사이에 멈춘 상태가 사라짐: %v", got.State)
	}
	if every := got.Spec.Interval[0].Interval.AsDuration(); every != time.Hour {
		t.Errorf("주기 %v", every)
	}
	if len(r.updates) < 2 || (r.updates[0] != nil) != refuses || r.updates[len(r.updates)-1] != nil {
		t.Errorf("갱신의 응답 %v, 원함 충돌 뒤 다시 고침", r.updates)
	}
}
