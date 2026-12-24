// Package reconcile은 출처마다 정해진 주기로 재대조를 실행하고 고친 객체 수를 셈.
// 규칙은 docs/design/reconcile.md에 있음.
package reconcile

import (
	"context"
	"time"
)

// Report는 재대조 한 번의 결과. Temporal 기록에 남으므로 수만 둠.
type Report struct {
	Listed  int // 출처의 목록에서 읽은 객체. 세지 않는 출처는 0
	Drift   int // 저장된 것과 달라 고친 객체. 지운 것을 포함
	Invalid int // DB가 거부해 건너뛴 객체
	Failed  int // 읽거나 쓰지 못해 다음 주기로 미룬 객체
	Left    int // 한 번에 읽는 상한을 넘어 다음 주기로 미룬 객체
}

// Job은 한 출처의 한 유형을 맞추는 일. 예약 하나가 됨.
type Job struct {
	Source string // 지표와 로그의 source. 예: github, gateway:edge-1
	Type   string // 정의의 유형 이름
	// Run은 한 번 맞춤. 오류여도 그때까지 고친 수를 Drift에 채움.
	// 출처의 목록을 끝까지 읽지 못했으면 아무것도 지우지 않고 오류를 돌려줌.
	Run func(context.Context) (Report, error)
}

// ID는 예약과 워크플로의 이름.
func (j Job) ID() string { return prefix + j.Source + "-" + j.Type }

// intervals는 유형마다의 재대조 주기. 정의의 freshness.reconcile과 같음.
var intervals = map[string]time.Duration{
	"Alert":       15 * time.Minute,
	"CheckRun":    time.Hour,
	"Commit":      6 * time.Hour,
	"Deploy":      time.Hour,
	"Incident":    time.Hour,
	"IpBlock":     15 * time.Minute,
	"Issue":       time.Hour,
	"PullRequest": time.Hour,
	"Repo":        6 * time.Hour,
}
