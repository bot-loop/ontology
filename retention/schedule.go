package retention

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

const (
	ScheduleID = "ontology-retention"
	TaskQueue  = "ontology-retention"
)

// Workflow는 정리를 한 번 실행함. 실패하면 다음 예약 전까지 다시 시도함.
func Workflow(ctx workflow.Context) (Report, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout:    time.Hour,
		ScheduleToCloseTimeout: 20 * time.Hour,
	})
	var report Report
	err := workflow.ExecuteActivity(ctx, Clean).Get(ctx, &report)
	return report, err
}

// Clean은 PG* 환경 변수의 DB에 접속해 Run을 부름.
func Clean(ctx context.Context) (Report, error) {
	conn, err := pgx.Connect(ctx, "")
	if err != nil {
		return Report{}, err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	return Run(ctx, conn)
}

// NewWorker는 정리 워크플로를 받는 워커를 만듦.
func NewWorker(c client.Client) worker.Worker {
	w := worker.New(c, TaskQueue, worker.Options{})
	w.RegisterWorkflow(Workflow)
	w.RegisterActivity(Clean)
	return w
}

// EnsureSchedule은 매일 18:00 UTC(03:00 KST)의 예약을 만듦. 이미 있으면 시각과 실행할 것을 지금 코드에 맞추고 멈춤 상태는 그대로 둠.
func EnsureSchedule(ctx context.Context, c client.Client) error {
	spec := client.ScheduleSpec{Calendars: []client.ScheduleCalendarSpec{{Hour: []client.ScheduleRange{{Start: 18}}}}}
	action := &client.ScheduleWorkflowAction{ID: ScheduleID, Workflow: Workflow, TaskQueue: TaskQueue}
	_, err := c.ScheduleClient().Create(ctx, client.ScheduleOptions{
		ID: ScheduleID, Spec: spec, Action: action,
		Overlap:       enums.SCHEDULE_OVERLAP_POLICY_SKIP,
		CatchupWindow: 24 * time.Hour,
	})
	if !errors.Is(err, temporal.ErrScheduleAlreadyRunning) {
		return err
	}
	return c.ScheduleClient().GetHandle(ctx, ScheduleID).Update(ctx, client.ScheduleUpdateOptions{
		DoUpdate: func(in client.ScheduleUpdateInput) (*client.ScheduleUpdate, error) {
			schedule := in.Description.Schedule
			schedule.Spec, schedule.Action = &spec, action
			return &client.ScheduleUpdate{Schedule: &schedule}, nil
		},
	})
}
