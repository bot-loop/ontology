// Package schedule은 Temporal 예약을 코드의 정의에 맞춤. 놓친 실행과 사람이 멈춘 상태를 남김.
package schedule

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	schedulepb "go.temporal.io/api/schedule/v1"
	"go.temporal.io/api/serviceerror"
	taskqueuepb "go.temporal.io/api/taskqueue/v1"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/durationpb"
)

const (
	settleIn = time.Minute // 이 안에 맞추지 못하면 오류
	maxWait  = 5 * time.Second
	identity = "ontology"
)

// Definition은 예약 하나의 정의. 앞 실행이 끝나지 않았으면 다음 실행을 건너뜀.
type Definition struct {
	ID        string // 시작하는 워크플로 ID의 앞부분으로도 씀
	Spec      *schedulepb.ScheduleSpec
	Workflow  string
	TaskQueue string
	Args      []any // SDK의 기본 변환기로 부호화함

	// 아래 둘은 처음 만들 때만 씀.
	CatchupWindow      time.Duration
	TriggerImmediately bool
}

// Every는 every마다 실행하는 주기.
func Every(every time.Duration) *schedulepb.ScheduleSpec {
	return &schedulepb.ScheduleSpec{Interval: []*schedulepb.IntervalSpec{{Interval: durationpb.New(every)}}}
}

// Daily는 매일 hour시 정각(UTC)에 실행하는 주기. 서버가 돌려주는 모양대로 끝과 간격까지 적음.
func Daily(hour int32) *schedulepb.ScheduleSpec {
	between := func(start, end int32) []*schedulepb.Range {
		return []*schedulepb.Range{{Start: start, End: end, Step: 1}}
	}
	return &schedulepb.ScheduleSpec{StructuredCalendar: []*schedulepb.StructuredCalendarSpec{{
		Second: between(0, 0), Minute: between(0, 0), Hour: between(hour, hour),
		DayOfMonth: between(1, 31), Month: between(1, 12), DayOfWeek: between(0, 6),
	}}}
}

// Ensure는 예약이 없으면 만들고, 주기나 실행할 것이 want와 다르면 고침. 정책, 멈춤 상태와 메모는 그대로 둠.
// namespace는 c가 접속한 네임스페이스. c가 알려 주지 않아 따로 받음.
//
//   - 같으면 고치지 않음. 같은 값으로 고쳐도 Temporal은 고친 시각보다 앞선 실행을 따라잡지 않음.
//   - 읽은 뒤에 바뀌었으면 덮어쓰지 않고 다시 읽음. SDK의 Update는 충돌 토큰을 보내지 않아 WorkflowService를 직접 부름.
func Ensure(ctx context.Context, c client.Client, namespace string, want Definition) error {
	args, err := converter.GetDefaultDataConverter().ToPayloads(want.Args...)
	if err != nil {
		return err
	}
	action := &schedulepb.ScheduleAction{Action: &schedulepb.ScheduleAction_StartWorkflow{StartWorkflow: &workflowpb.NewWorkflowExecutionInfo{
		WorkflowId:   want.ID,
		WorkflowType: &commonpb.WorkflowType{Name: want.Workflow},
		TaskQueue:    &taskqueuepb.TaskQueue{Name: want.TaskQueue, Kind: enums.TASK_QUEUE_KIND_NORMAL},
		Input:        args,
	}}}

	ctx, cancel := context.WithTimeout(ctx, settleIn)
	defer cancel()
	for wait := 100 * time.Millisecond; ; wait = min(2*wait, maxWait) {
		done, err := put(ctx, c.WorkflowService(), namespace, want, action)
		if done || err != nil && !again(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(fmt.Errorf("예약 %s를 정의에 맞추지 못함: %w", want.ID, ctx.Err()), err)
		case <-time.After(wait):
		}
	}
}

// put은 예약을 만들거나 정의에 맞는지 봄. 고쳤으면 false를 돌려주어 다시 읽게 함.
// 서버의 워크플로 기반 예약은 충돌한 갱신을 오류 없이 버리므로 성공한 응답만으로는 고쳐졌는지 알 수 없음.
func put(ctx context.Context, service workflowservice.WorkflowServiceClient, namespace string, want Definition, action *schedulepb.ScheduleAction) (done bool, err error) {
	var patch *schedulepb.SchedulePatch
	if want.TriggerImmediately {
		patch = &schedulepb.SchedulePatch{TriggerImmediately: &schedulepb.TriggerImmediatelyRequest{OverlapPolicy: enums.SCHEDULE_OVERLAP_POLICY_SKIP}}
	}
	_, err = service.CreateSchedule(ctx, &workflowservice.CreateScheduleRequest{
		Namespace: namespace, ScheduleId: want.ID, Identity: identity, RequestId: rand.Text(),
		Schedule: &schedulepb.Schedule{
			Spec: want.Spec, Action: action,
			Policies: &schedulepb.SchedulePolicies{
				OverlapPolicy: enums.SCHEDULE_OVERLAP_POLICY_SKIP, CatchupWindow: durationpb.New(want.CatchupWindow),
			},
		},
		InitialPatch: patch,
	})
	if serviceerror.ToStatus(err).Code() != codes.AlreadyExists {
		return err == nil, err
	}

	got, err := service.DescribeSchedule(ctx, &workflowservice.DescribeScheduleRequest{Namespace: namespace, ScheduleId: want.ID})
	if err != nil {
		return false, err
	}
	next := proto.CloneOf(got.Schedule)
	next.Spec, next.Action = want.Spec, action
	if same(got.Schedule, next) {
		return true, nil
	}
	_, err = service.UpdateSchedule(ctx, &workflowservice.UpdateScheduleRequest{
		Namespace: namespace, ScheduleId: want.ID, Identity: identity, RequestId: rand.Text(),
		Schedule: next, ConflictToken: got.ConflictToken,
	})
	return false, err
}

// again은 다시 읽고 시도할 오류인지 봄. FailedPrecondition은 충돌 토큰이 어긋난 갱신, NotFound는 만들기와 읽기 사이에 지워진 예약.
func again(err error) bool {
	switch serviceerror.ToStatus(err).Code() {
	case codes.FailedPrecondition, codes.NotFound, codes.Unavailable, codes.ResourceExhausted, codes.Aborted:
		return true
	}
	return false
}

// same은 비어 있는 메시지와 없는 메시지를 같게 봄. SDK는 쓰지 않는 값에 0초나 빈 목록을 채워 보냄.
func same(a, b *schedulepb.Schedule) bool {
	a, b = proto.CloneOf(a), proto.CloneOf(b)
	prune(a.ProtoReflect())
	prune(b.ProtoReflect())
	return proto.Equal(a, b)
}

// prune은 m에서 비어 있는 메시지 필드를 지움. 목록의 원소는 비어 있어도 남김.
func prune(m protoreflect.Message) {
	m.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		switch {
		case field.IsMap() || field.Message() == nil:
		case field.IsList():
			for i := range value.List().Len() {
				prune(value.List().Get(i).Message())
			}
		default:
			prune(value.Message())
			if proto.Size(value.Message().Interface()) == 0 {
				m.Clear(field)
			}
		}
		return true
	})
}
