package reconcile

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric/noop"
	"go.temporal.io/sdk/client"

	"ontology/defs"
)

func TestIntervals_MatchDefinitions(t *testing.T) {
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
	for typ, every := range intervals {
		object := set.Objects[typ]
		if object.Freshness == nil {
			t.Errorf("%s의 신선도가 정의에 없음", typ)
			continue
		}
		text := object.Freshness.Reconcile
		if days, ok := strings.CutSuffix(text, "d"); ok {
			text = days + "h"
			every /= 24
		}
		if want, err := time.ParseDuration(text); err != nil || every != want {
			t.Errorf("%s의 주기가 정의의 %s와 다름", typ, object.Freshness.Reconcile)
		}
	}
}

func TestRun_RejectsJobs(t *testing.T) {
	block := Job{Source: "gateway:edge-1", Type: "IpBlock"}
	for want, jobs := range map[string][]Job{
		"재대조할 출처가 없음":                              nil,
		"Thread의 재대조 주기가 없음":                       {{Source: "slack", Type: "Thread"}},
		"재대조 reconcile-gateway:edge-1-IpBlock가 둘임": {block, block},
	} {
		err := Run(t.Context(), nil, client.DefaultNamespace, noop.NewMeterProvider(), jobs, slog.New(slog.DiscardHandler))
		if err == nil || err.Error() != want {
			t.Errorf("%v, 기대값 %q", err, want)
		}
	}
}

func TestReconcile_UnknownJobIsRetried(t *testing.T) {
	a := &activities{jobs: map[string]Job{}, log: slog.New(slog.DiscardHandler)}
	if _, err := a.Reconcile(context.Background(), "reconcile-github-Repo"); err == nil {
		t.Error("모르는 재대조를 끝난 것으로 봄")
	}
}
