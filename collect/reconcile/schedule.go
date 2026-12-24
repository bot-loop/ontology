package reconcile

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

// Name은 워크플로와 task queue의 이름. 워크플로의 인자는 Job.ID.
const Name = "reconcile"

const (
	prefix = Name + "-"

	driftMetric = "ontology_reconcile_drift_total"

	finishIn  = 12 * time.Hour // 한 번의 시도. 속도 제한이 풀리기를 기다리는 시간을 포함
	attempts  = 5              // 1, 2, 4, 8분 뒤에 재시도하고 그 뒤는 다음 주기에 맡김
	silentFor = time.Minute    // 이만큼 heartbeat가 없으면 워커가 죽은 것으로 봄
	beatEvery = 15 * time.Second
)

// reconcile은 id의 재대조를 한 번 실행함.
func reconcile(ctx workflow.Context, id string) (Report, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: finishIn,
		HeartbeatTimeout:    silentFor,
		RetryPolicy:         &temporal.RetryPolicy{InitialInterval: time.Minute, MaximumAttempts: attempts},
	})
	var report Report
	err := workflow.ExecuteActivity(ctx, "Reconcile", id).Get(ctx, &report)
	return report, err
}

type activities struct {
	jobs  map[string]Job
	drift metric.Int64Counter
	log   *slog.Logger
}

func (a *activities) Reconcile(ctx context.Context, id string) (Report, error) {
	job, ok := a.jobs[id]
	if !ok { // 배포 중에 이전 버전의 워커가 새 예약을 받음. 재시도하면 새 워커가 받음
		return Report{}, fmt.Errorf("이 프로세스의 설정에 없는 재대조 %s", id)
	}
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
	report, err := job.Run(ctx)
	a.drift.Add(ctx, int64(report.Drift), labels(job)) // 실패한 실행이 고친 것도 셈
	log := a.log.With("source", job.Source, "type", job.Type, "listed", report.Listed, "drift", report.Drift,
		"invalid", report.Invalid, "failed", report.Failed, "left", report.Left)
	if err != nil {
		log.Error("재대조를 끝내지 못함", "error", err)
		return report, err
	}
	log.Info("재대조")
	return report, nil
}

func labels(job Job) metric.MeasurementOption {
	return metric.WithAttributes(attribute.String("source", job.Source), attribute.String("type", job.Type))
}

// Run은 jobs의 예약을 만들고 워커를 띄움. ctx가 끝나면 nil, 워커가 멈추면 오류.
func Run(ctx context.Context, c client.Client, meters metric.MeterProvider, jobs []Job, log *slog.Logger) error {
	byID := map[string]Job{}
	for _, job := range jobs {
		if intervals[job.Type] == 0 {
			return fmt.Errorf("%s의 재대조 주기가 없음", job.Type)
		}
		if _, ok := byID[job.ID()]; ok {
			return fmt.Errorf("재대조 %s가 둘임", job.ID())
		}
		byID[job.ID()] = job
	}
	if len(byID) == 0 {
		return errors.New("재대조할 출처가 없음")
	}
	drift, err := meters.Meter("ontology/collect/reconcile").Int64Counter(driftMetric, metric.WithDescription("재대조에서 고친 객체 수"))
	if err != nil {
		return err
	}
	stopped := make(chan error, 1)
	w := worker.New(c, Name, worker.Options{WorkerStopTimeout: 10 * time.Second, OnFatalError: func(err error) { stopped <- err }})
	w.RegisterWorkflowWithOptions(reconcile, workflow.RegisterOptions{Name: Name})
	w.RegisterActivity(&activities{byID, drift, log})
	if err := w.Start(); err != nil {
		return err
	}
	defer w.Stop()
	for _, id := range slices.Sorted(maps.Keys(byID)) {
		drift.Add(ctx, 0, labels(byID[id])) // 시계열이 0에서 시작해야 첫 drift가 증가로 잡힘
		if err := ensureSchedule(ctx, c, byID[id]); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("예약 %s: %w", id, err)
		}
	}
	select {
	case <-ctx.Done():
		return nil
	case err := <-stopped:
		return err
	}
}

// ensureSchedule은 예약을 만들고 바로 한 번 실행함. 이미 있으면 주기와 실행할 것을 지금 코드에 맞추고 멈춤 상태는 그대로 둠.
func ensureSchedule(ctx context.Context, c client.Client, job Job) error {
	id, every := job.ID(), intervals[job.Type]
	spec := client.ScheduleSpec{Intervals: []client.ScheduleIntervalSpec{{Every: every}}}
	action := &client.ScheduleWorkflowAction{ID: id, Workflow: Name, TaskQueue: Name, Args: []any{id}}
	_, err := c.ScheduleClient().Create(ctx, client.ScheduleOptions{
		ID: id, Spec: spec, Action: action,
		Overlap:            enums.SCHEDULE_OVERLAP_POLICY_SKIP,
		CatchupWindow:      every, // Temporal이 멈췄던 동안의 실행을 몰아서 하지 않음
		TriggerImmediately: true,
	})
	if !errors.Is(err, temporal.ErrScheduleAlreadyRunning) {
		return err
	}
	return c.ScheduleClient().GetHandle(ctx, id).Update(ctx, client.ScheduleUpdateOptions{
		DoUpdate: func(in client.ScheduleUpdateInput) (*client.ScheduleUpdate, error) {
			schedule := in.Description.Schedule
			schedule.Spec, schedule.Action = &spec, action
			return &client.ScheduleUpdate{Schedule: &schedule}, nil
		},
	})
}
