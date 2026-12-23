// Package core는 출처별 수집기가 함께 쓰는 골격. inbox의 이벤트에서 객체 ID만 얻고 값은 출처에서 다시 읽어 씀.
// 규칙은 docs/design/collector.md에 있음.
package core

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Event는 inbox의 이벤트 하나. 필드의 뜻은 bot-runtime의 event.v1과 같음.
type Event struct {
	ID     int64
	Source string // slack, github, jira
	Tenant string
	Type   string
	Body   json.RawMessage
}

// Ref는 다시 읽을 객체. Temporal 기록에 남으므로 ID에 제목이나 이름을 넣지 않음.
type Ref struct {
	Type string // 정의의 유형 이름. 예: PullRequest
	ID   string // 정의의 객체 ID
}

// Source는 출처에서 객체를 읽는 수집기 하나.
type Source interface {
	// Name은 정의의 source: 뒤에 적은 수집기 이름. DB 역할 ontology_sync_<이름>으로 씀.
	Name() string
	// Refs는 이벤트가 가리키는 객체. 이 수집기와 관계없는 이벤트면 비어 있음. 오류가 난 이벤트는 건너뜀.
	Refs(Event) ([]Ref, error)
	// Fetch는 출처 API로 객체를 읽음. 오류의 종류에 따라 할 일이 다름: ErrGone, ErrInvalid, RetryAfterError, 그 밖.
	Fetch(context.Context, Ref) (Snapshot, error)
}

var (
	// ErrGone은 출처에서 지워졌거나 접근할 수 없게 된 객체. deleted_at을 적음. 인증 실패에는 쓰지 않음.
	ErrGone = errors.New("출처에 없는 객체")
	// ErrInvalid는 다시 읽어도 결과가 같은 오류. 그 객체를 건너뜀.
	ErrInvalid = errors.New("반영할 수 없는 객체")
)

// RetryAfterError는 출처가 다시 부를 때를 정해 준 오류.
type RetryAfterError struct {
	Wait time.Duration
	Err  error
}

func (e *RetryAfterError) Error() string { return e.Err.Error() }
func (e *RetryAfterError) Unwrap() error { return e.Err }

// Snapshot은 출처에서 읽은 객체의 상태.
type Snapshot struct {
	System     string         // source_system. 예: github
	Version    time.Time      // 출처가 마지막으로 바꾼 시각
	Markings   []string       // 표지가 없으면 빈 목록. nil은 표지를 정하지 않은 것이라 쓰기를 거부함
	Properties map[string]any // 이 수집기가 쓰는 속성 전부. 빈 값은 nil. 빠뜨린 속성은 옛 값이 남음
	Links      []LinkSet
}

// LinkSet은 객체의 한 링크 유형 전부. 여기에 없는 링크는 끊긴 것으로 보고 지움.
type LinkSet struct {
	Link     string // 정의의 링크 이름
	Incoming bool   // 이 객체가 to 쪽이면 true
	Ends     []LinkEnd
}

// LinkEnd는 링크의 반대쪽 객체.
type LinkEnd struct {
	ID    string
	Props map[string]any
}
