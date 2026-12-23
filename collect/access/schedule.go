package access

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"ontology/collect/core"
)

// ID는 예약, 워크플로, task queue의 이름.
const ID = "sync-access"

// 앞 실행이 읽은 직후에 거둔 권한도 every + finishIn 안에 반영됨. 1시간을 넘기면 안 됨.
const (
	every     = 30 * time.Minute
	attemptIn = 25 * time.Minute // 한 번의 시도. readFor에 표지 보충의 시간을 더함
	finishIn  = 28 * time.Minute // 재시도까지 모두
	silentFor = time.Minute      // 이만큼 heartbeat가 없으면 워커가 죽은 것으로 봄
	beatEvery = 15 * time.Second
)

// syncAccess는 접근 목록을 한 번 맞춤.
func syncAccess(ctx workflow.Context) (Report, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout:    attemptIn,
		ScheduleToCloseTimeout: finishIn,
		HeartbeatTimeout:       silentFor,
		RetryPolicy:            &temporal.RetryPolicy{MaximumInterval: time.Minute},
	})
	var report Report
	err := workflow.ExecuteActivity(ctx, "Sync").Get(ctx, &report)
	return report, err
}

type activities struct {
	db     core.DB
	source Source
	log    *slog.Logger
}

func (a *activities) Sync(ctx context.Context) (Report, error) {
	done := make(chan struct{})
	var beating sync.WaitGroup
	defer beating.Wait()
	defer close(done)
	beating.Go(func() {
		for {
			activity.RecordHeartbeat(ctx)
			select {
			case <-done:
				return
			case <-time.After(beatEvery):
			}
		}
	})
	return Sync(ctx, a.db, a.source, a.log)
}

// Run은 예약을 만들고 워커를 띄움. ctx가 끝나면 nil, 워커가 멈추면 오류.
func Run(ctx context.Context, c client.Client, db core.DB, source Source, log *slog.Logger) error {
	stopped := make(chan error, 1)
	w := worker.New(c, ID, worker.Options{OnFatalError: func(err error) { stopped <- err }})
	w.RegisterWorkflowWithOptions(syncAccess, workflow.RegisterOptions{Name: ID})
	w.RegisterActivity(&activities{db, source, log})
	if err := w.Start(); err != nil {
		return err
	}
	defer w.Stop()
	if err := ensureSchedule(ctx, c); err != nil && ctx.Err() == nil {
		return err
	}
	select {
	case <-ctx.Done():
		return nil
	case err := <-stopped:
		return err
	}
}

// ensureSchedule은 예약을 만들고 바로 한 번 실행함. 이미 있으면 간격과 실행할 것을 지금 코드에 맞추고 멈춤 상태는 그대로 둠.
func ensureSchedule(ctx context.Context, c client.Client) error {
	spec := client.ScheduleSpec{Intervals: []client.ScheduleIntervalSpec{{Every: every}}}
	action := &client.ScheduleWorkflowAction{ID: ID, Workflow: ID, TaskQueue: ID}
	_, err := c.ScheduleClient().Create(ctx, client.ScheduleOptions{
		ID: ID, Spec: spec, Action: action,
		Overlap:            enums.SCHEDULE_OVERLAP_POLICY_SKIP,
		CatchupWindow:      every,
		TriggerImmediately: true,
	})
	if !errors.Is(err, temporal.ErrScheduleAlreadyRunning) {
		return err
	}
	return c.ScheduleClient().GetHandle(ctx, ID).Update(ctx, client.ScheduleUpdateOptions{
		DoUpdate: func(in client.ScheduleUpdateInput) (*client.ScheduleUpdate, error) {
			schedule := in.Description.Schedule
			schedule.Spec, schedule.Action = &spec, action
			return &client.ScheduleUpdate{Schedule: &schedule}, nil
		},
	})
}
