package retention

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"ontology/collect/schedule"
)

const (
	ScheduleID = "ontology-retention"
	TaskQueue  = "ontology-retention"

	workflowName = "Workflow" // 이미 배포한 예약이 부르는 이름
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
	w.RegisterWorkflowWithOptions(Workflow, workflow.RegisterOptions{Name: workflowName})
	w.RegisterActivity(Clean)
	return w
}

// EnsureSchedule은 매일 18:00 UTC(03:00 KST)의 예약을 만듦. 이미 있으면 시각과 실행할 것이 지금 코드와 다를 때만 맞춤.
// namespace는 c가 접속한 네임스페이스.
func EnsureSchedule(ctx context.Context, c client.Client, namespace string) error {
	return schedule.Ensure(ctx, c, namespace, schedule.Definition{
		ID: ScheduleID, Spec: schedule.Daily(18), Workflow: workflowName, TaskQueue: TaskQueue,
		CatchupWindow: 24 * time.Hour,
	})
}
