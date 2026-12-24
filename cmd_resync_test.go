package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ontology/collect/reconcile"
	"ontology/collect/resync"
)

func TestResync_RejectsBadUsage(t *testing.T) {
	t.Setenv("TEMPORAL_ADDRESS", "127.0.0.1:1")
	t.Setenv("TEMPORAL_CONFIG_FILE", filepath.Join(t.TempDir(), "none"))
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"유형 없음":      {[]string{"resync"}, "--since <시각>으로 씁니다"},
		"모르는 유형":     {[]string{"resync", "IpBlock", "--since", "3d"}, "유형: Alert, "},
		"시각 없음":      {[]string{"resync", "PullRequest"}, "--since <시각>으로 씁니다"},
		"읽을 수 없는 시각": {[]string{"resync", "PullRequest", "--since", "어제"}, "읽을 수 없습니다"},
		"남는 인자":      {[]string{"resync", "PullRequest", "--since", "3d", "Repo"}, "--since <시각>으로 씁니다"},
		"앞의 플래그":     {[]string{"-json", "resync", "PullRequest", "--since", "3d"}, "-json"},
		"닿지 않는 서버":   {[]string{"resync", "PullRequest", "--since", "3d"}, "temporal 접속"},
	} {
		var out, errs bytes.Buffer
		if code := cli(c.args, &out, &errs, testNow); code != 1 || out.Len() != 0 || !strings.Contains(errs.String(), c.want) {
			t.Errorf("%s: 종료 코드 %d, 표준 출력 %q, 표준 오류 %q", name, code, out.String(), errs.String())
		}
	}
}

func TestResyncRequest(t *testing.T) {
	for since, want := range map[string]time.Time{
		"30d":                       testNow.AddDate(0, 0, -30),
		"2026-12-01T09:00:00+09:00": time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	} {
		got, err := resyncRequest([]string{"Repo", "--since", since}, quiet(), testNow)
		if err != nil || got.Type != "Repo" || !got.Since.Equal(want) {
			t.Errorf("--since %s: %+v, %v, 기대값 %s", since, got, err, want)
		}
	}
}

func TestPrintResync(t *testing.T) {
	report := resync.Report{Full: true, Changed: 1, Same: 2, Skipped: 3, Invalid: 4,
		Reconcile: reconcile.Report{Listed: 5, Drift: 6, Invalid: 7, Failed: 8, Left: 9}}
	const want = "전체 재대조 (이벤트의 보관 기간 30일 밖)\n다시 읽은 객체: 고침 1, 그대로 2, 쓰지 않음 3, 거부 4, 실패 0\n재대조: 목록 5, 고침 6, 거부 7, 실패 8, 다음 주기 9\n"
	var out bytes.Buffer
	if err := printResync(report, &out); err != nil || out.String() != want {
		t.Errorf("%v\n%s", err, out.String())
	}
	report.Failed = 1
	if err := printResync(report, new(bytes.Buffer)); err == nil {
		t.Error("고치지 못한 객체가 있는데 성공으로 끝남")
	}
}
