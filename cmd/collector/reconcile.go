package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"slices"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"

	"ontology/collect/core"
	"ontology/collect/ops"
	"ontology/collect/reconcile"
)

func init() { commands["reconcile"] = runReconcile }

// runReconcile은 설정한 출처를 모두 주기마다 재대조함. 이벤트 수집기에 주지 않는 ontology_api의 접속을 쓰므로 프로세스를 나눔.
func runReconcile(ctx context.Context, args []string, stderr io.Writer) int {
	if len(args) > 0 {
		_, _ = fmt.Fprintf(stderr, "모르는 인자 %q\n", args)
		return 2
	}
	if err := reconcileOnSchedule(ctx, slog.New(slog.NewJSONHandler(stderr, nil))); err != nil {
		_, _ = fmt.Fprintln(stderr, "재대조를 멈춤:", err)
		return 1
	}
	return 0
}

func reconcileOnSchedule(ctx context.Context, log *slog.Logger) error {
	jobs, err := reconcileJobs(ctx, log)
	if err != nil {
		return err
	}
	meters, flush, err := newMeters(ctx, log)
	if err != nil {
		return err
	}
	defer flush()
	c, namespace, err := dialTemporal(ctx, log)
	if err != nil {
		return err
	}
	defer c.Close()
	return reconcile.Run(ctx, c, namespace, meters, jobs, log)
}

// reconcileJobs의 DB 풀은 프로세스가 끝날 때까지 씀.
func reconcileJobs(ctx context.Context, log *slog.Logger) ([]reconcile.Job, error) {
	lists, err := gateways()
	if err != nil {
		return nil, err
	}
	db, err := open(ctx, "ONTOLOGY_DATABASE_URL")
	if err != nil {
		return nil, err
	}
	built, err := newGitHub(ctx)
	if err != nil {
		return nil, fmt.Errorf("수집기 github: %w", err)
	}
	source, ok := built.(reconcile.GitHubSource)
	if !ok {
		return nil, errors.New("GitHub 수집기에 목록이 없음")
	}
	jobs := reconcile.GitHub(source, db, log)

	issues, err := newIssue(ctx)
	if err != nil {
		return nil, fmt.Errorf("수집기 issue: %w", err)
	}
	jobs = append(jobs, reconcile.Job{Source: issues.Name(), Type: "Issue", Run: func(ctx context.Context) (reconcile.Report, error) {
		report, err := issues.Reconcile(ctx, log)
		return reconcile.Report{Listed: report.Listed, Drift: report.Drift, Invalid: report.Invalid}, err
	}})

	types := map[string]string{"alert": "Alert", "deploy": "Deploy", "incident": "Incident"}
	configured := opsSources()
	for _, name := range slices.Sorted(maps.Keys(configured)) {
		tool, err := configured[name](ctx)
		if err != nil {
			return nil, fmt.Errorf("수집기 %s: %w", name, err)
		}
		jobs = append(jobs, reconcile.Job{Source: name, Type: types[name], Run: func(ctx context.Context) (reconcile.Report, error) {
			drift, err := ops.Reconcile(ctx, core.NewStore(db), db, tool)
			return reconcile.Report{Drift: drift}, err
		}})
	}

	if len(lists) == 0 {
		return jobs, nil
	}
	api, err := open(ctx, "ONTOLOGY_API_DATABASE_URL")
	if err != nil {
		return nil, err
	}
	for _, gateway := range lists {
		jobs = append(jobs, reconcile.Job{Source: gatewaySource(gateway), Type: "IpBlock", Run: func(ctx context.Context) (reconcile.Report, error) {
			drift, err := markGateway(ctx, log, api, gateway)
			return reconcile.Report{Drift: drift}, err
		}})
	}
	return jobs, nil
}

// newMeters는 OTEL_EXPORTER_OTLP_*가 가리키는 곳으로 1분마다 지표를 보냄. flush는 남은 지표를 보내고 끝냄.
func newMeters(ctx context.Context, log *slog.Logger) (meters metric.MeterProvider, flush func(), err error) {
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" && os.Getenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT") == "" {
		log.Warn("OTEL_EXPORTER_OTLP_ENDPOINT가 비어 있어 지표를 보내지 않음")
		return noop.NewMeterProvider(), func() {}, nil
	}
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) { log.Error("지표를 보내지 못함", "error", err) }))
	exporter, err := otlpmetrichttp.New(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("지표 설정: %w", err)
	}
	host, err := os.Hostname()
	if err != nil {
		return nil, nil, err
	}
	// 뒤의 것이 이김. OTEL_SERVICE_NAME과 OTEL_RESOURCE_ATTRIBUTES로 바꿀 수 있음
	about, err := resource.New(ctx, resource.WithTelemetrySDK(),
		resource.WithAttributes(attribute.String("service.name", "ontology-reconcile"), attribute.String("service.instance.id", host)), resource.WithFromEnv())
	if err != nil {
		return nil, nil, fmt.Errorf("지표의 resource: %w", err)
	}
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithResource(about), sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exporter)))
	return provider, func() {
		closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if err := provider.Shutdown(closing); err != nil {
			log.Error("남은 지표를 보내지 못함", "error", err)
		}
	}, nil
}
