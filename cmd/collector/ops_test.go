package main

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"ontology/collect/ops"
)

const missing = "/없는/파일.json"

func setOps(t *testing.T, env map[string]string) {
	t.Helper()
	for _, name := range []string{"ALERTMANAGER_URL", "ALERTMANAGER_TOKEN_FILE", "ALERTMANAGER_SECURITY_MATCHER", "INCIDENT_FILE", "DEPLOY_FILE",
		"GATEWAY_BLOCKLISTS", "ONTOLOGY_DATABASE_URL", "ONTOLOGY_API_DATABASE_URL"} {
		t.Setenv(name, env[name])
	}
}

func TestOpsSources(t *testing.T) {
	setOps(t, nil)
	if got := opsSources(); len(got) > 0 {
		t.Errorf("설정하지 않은 수집기 %v", got)
	}
	setOps(t, map[string]string{"ALERTMANAGER_URL": "http://127.0.0.1:1", "INCIDENT_FILE": missing, "DEPLOY_FILE": missing})
	built := opsSources()
	if got := slices.Sorted(maps.Keys(built)); !slices.Equal(got, []string{"alert", "deploy", "incident"}) {
		t.Errorf("수집기 %v", got)
	}
	for _, name := range []string{"deploy", "incident"} {
		if source, err := built[name](t.Context()); err != nil || source.Name() != name {
			t.Errorf("%s: %v, %v", name, source, err)
		}
	}
	if _, err := built["alert"](t.Context()); err == nil || !strings.Contains(err.Error(), "보안 알림의 매처") {
		t.Errorf("매처 없는 알림 수집기: %v", err)
	}
}

func TestGateways(t *testing.T) {
	setOps(t, map[string]string{"GATEWAY_BLOCKLISTS": "edge-1=/a.json,edge-2=/b=c.json"})
	got, err := gateways()
	want := []ops.Gateway{ops.Blocklist{Gateway: "edge-1", Path: "/a.json"}, ops.Blocklist{Gateway: "edge-2", Path: "/b=c.json"}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("게이트웨이 %v, %v", got, err)
	}
	for _, bad := range []string{"edge-1", "=/a.json", "edge-1=", "edge-1=/a.json,"} {
		t.Setenv("GATEWAY_BLOCKLISTS", bad)
		if got, err := gateways(); err == nil {
			t.Errorf("%q: %v", bad, got)
		}
	}
}

func TestRun_ReconcileOpsRejectsBadSetup(t *testing.T) {
	for want, env := range map[string]map[string]string{
		"재대조할 출처가 설정되지 않음":                 nil,
		"GATEWAY_BLOCKLISTS":               {"GATEWAY_BLOCKLISTS": "edge-1"},
		"ONTOLOGY_DATABASE_URL가 비어 있음":     {"INCIDENT_FILE": missing},
		"ONTOLOGY_API_DATABASE_URL가 비어 있음": {"GATEWAY_BLOCKLISTS": "edge-1=" + missing},
	} {
		setOps(t, env)
		var stderr strings.Builder
		if code := run(t.Context(), []string{"reconcile-ops"}, &stderr); code != 1 || !strings.Contains(stderr.String(), want) {
			t.Errorf("%q: 종료 코드 %d, 출력 %q", want, code, stderr.String())
		}
	}
}

func TestRun_ReconcileOpsRejectsUnknownArgs(t *testing.T) {
	setOps(t, map[string]string{"INCIDENT_FILE": missing})
	var stderr strings.Builder
	if code := run(t.Context(), []string{"reconcile-ops", "alert"}, &stderr); code != 2 || !strings.Contains(stderr.String(), "모르는 인자 [\"alert\"]") {
		t.Errorf("종료 코드 %d, 출력 %q", code, stderr.String())
	}
}
