package schedule

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"go.temporal.io/api/enums/v1"
	schedulepb "go.temporal.io/api/schedule/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"google.golang.org/grpc"
)

// fake는 예약이 이미 있고, 읽을 때마다 다른 정의를 돌려주는 서버.
type fake struct {
	workflowservice.WorkflowServiceClient
	describe []error // 읽기마다의 오류. 다 쓰면 성공
	updates  int
}

type fakeClient struct {
	client.Client
	service *fake
}

func (c fakeClient) WorkflowService() workflowservice.WorkflowServiceClient { return c.service }

func (f *fake) CreateSchedule(context.Context, *workflowservice.CreateScheduleRequest, ...grpc.CallOption) (*workflowservice.CreateScheduleResponse, error) {
	return nil, serviceerror.NewAlreadyExists("있음")
}

func (f *fake) DescribeSchedule(context.Context, *workflowservice.DescribeScheduleRequest, ...grpc.CallOption) (*workflowservice.DescribeScheduleResponse, error) {
	if len(f.describe) > 0 {
		err := f.describe[0]
		f.describe = f.describe[1:]
		return nil, err
	}
	return &workflowservice.DescribeScheduleResponse{Schedule: &schedulepb.Schedule{Spec: Every(2 * time.Hour)}}, nil
}

func (f *fake) UpdateSchedule(context.Context, *workflowservice.UpdateScheduleRequest, ...grpc.CallOption) (*workflowservice.UpdateScheduleResponse, error) {
	f.updates++
	return &workflowservice.UpdateScheduleResponse{}, nil
}

func TestEnsure_Errors(t *testing.T) {
	denied := serviceerror.NewPermissionDenied("거부", "")
	for name, test := range map[string]struct {
		describe []error
		denied   bool
		took     time.Duration
		updated  bool
	}{
		"다시 해도 같은 오류는 바로 돌려줌": {[]error{denied}, true, 0, false},
		"잠깐의 오류는 다시 시도함": {[]error{
			serviceerror.NewUnavailable("잠깐"), serviceerror.NewNotFound("지움"), serviceerror.NewAborted("겹침"),
			serviceerror.NewResourceExhausted(enums.RESOURCE_EXHAUSTED_CAUSE_RPS_LIMIT, "한도"), denied,
		}, true, 1500 * time.Millisecond, false},
		"성공이라고 답해도 고쳐지지 않으면 기한 뒤 오류": {nil, false, settleIn, true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, start := &fake{describe: test.describe}, time.Now()
				err := Ensure(t.Context(), fakeClient{service: f}, "default", Definition{ID: "a", Spec: Every(time.Hour), Workflow: "w", TaskQueue: "q"})
				if test.denied && !errors.Is(err, denied) ||
					!test.denied && (!errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "예약 a를 정의에 맞추지 못함")) {
					t.Errorf("오류 %v", err)
				}
				if took := time.Since(start); took != test.took {
					t.Errorf("%v 걸림, 원함 %v", took, test.took)
				}
				if (f.updates > 0) != test.updated {
					t.Errorf("갱신 %d번", f.updates)
				}
			})
		})
	}
}
