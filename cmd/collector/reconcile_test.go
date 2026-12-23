package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	metricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	"google.golang.org/protobuf/proto"
)

func TestRun_ReconcileRejectsBadSetup(t *testing.T) {
	const unreachable = "postgres://u:secret@127.0.0.1:1/db?sslmode=disable&connect_timeout=1"
	for name, c := range map[string]struct {
		args                 []string
		lists, objects, want string
		code                 int
	}{
		"모르는 인자":    {[]string{"reconcile", "github"}, "", unreachable, "모르는 인자", 2},
		"잘못된 차단 목록": {[]string{"reconcile"}, "edge-1", unreachable, "GATEWAY_BLOCKLISTS", 1},
		"주소 없음":     {[]string{"reconcile"}, "", "", "ONTOLOGY_DATABASE_URL가 비어 있음", 1},
		"닿지 않는 DB":  {[]string{"reconcile"}, "", unreachable, "ONTOLOGY_DATABASE_URL", 1},
	} {
		t.Run(name, func(t *testing.T) {
			setOps(t, map[string]string{"GATEWAY_BLOCKLISTS": c.lists, "ONTOLOGY_DATABASE_URL": c.objects})
			var stderr strings.Builder
			if code := run(t.Context(), c.args, &stderr); code != c.code || !strings.Contains(stderr.String(), c.want) {
				t.Errorf("종료 코드 %d, 출력 %q. 기대값 %d, %q", code, stderr.String(), c.code, c.want)
			}
			if strings.Contains(stderr.String(), "secret") {
				t.Errorf("비밀번호가 출력에 있음: %q", stderr.String())
			}
		})
	}
}

// 멈출 때 남은 지표를 OTLP로 보냄.
func TestNewMeters(t *testing.T) {
	var got []string
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		var request metricspb.ExportMetricsServiceRequest
		if err != nil || proto.Unmarshal(data, &request) != nil || r.URL.Path != "/v1/metrics" {
			t.Errorf("%s로 온 요청을 읽지 못함", r.URL.Path)
			return
		}
		for _, resource := range request.ResourceMetrics {
			for _, a := range resource.Resource.Attributes {
				if a.Key == "service.name" {
					got = append(got, a.Value.GetStringValue())
				}
			}
			for _, scope := range resource.ScopeMetrics {
				for _, m := range scope.Metrics {
					for _, point := range m.GetSum().GetDataPoints() {
						got = append(got, m.Name, point.Attributes[0].Value.GetStringValue(), strings.Repeat("+", int(point.GetAsInt())))
					}
				}
			}
		}
	}))
	t.Cleanup(server.Close)
	record := func(endpoint string) string {
		t.Helper()
		got = nil
		t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", endpoint)
		t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
		var logged strings.Builder
		meters, flush, err := newMeters(t.Context(), slog.New(slog.NewTextHandler(&logged, nil)))
		if err != nil {
			t.Fatal(err)
		}
		drift, err := meters.Meter("test").Int64Counter("ontology_reconcile_drift_total")
		if err != nil {
			t.Fatal(err)
		}
		drift.Add(t.Context(), 3, metric.WithAttributes(attribute.String("source", "github")))
		flush()
		return logged.String()
	}
	if logged := record(server.URL); strings.Join(got, " ") != "ontology-reconcile ontology_reconcile_drift_total github +++" || logged != "" {
		t.Errorf("받은 지표 %q, 로그 %q", got, logged)
	}
	t.Setenv("OTEL_SERVICE_NAME", "other")
	if record(server.URL); len(got) == 0 || got[0] != "other" {
		t.Errorf("OTEL_SERVICE_NAME을 따르지 않음: %q", got)
	}
	if logged := record(""); len(got) > 0 || !strings.Contains(logged, "지표를 보내지 않음") {
		t.Errorf("주소가 없는데 보낸 지표 %q, 로그 %q", got, logged)
	}
}
