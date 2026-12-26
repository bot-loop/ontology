// Package endpoint는 ops-board가 내보낸 시간 창별 지연을 Endpoint 객체와 파생 속성으로 반영함.
// 규칙은 docs/design/collector-endpoint.md, 파일 형식은 ops-board docs/design/tasks/ops-board-2.md에 있음.
package endpoint

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bot-loop/ops-board/sketch"
)

// ErrFormat은 약속한 형식이 아닌 파일. 일부만 읽지 않고 파일 전체를 거부함.
var ErrFormat = errors.New("ops-board.endpoint_window.v1 형식이 아님")

// Window는 엔드포인트 하나의 한 시간. 요청이 없던 시간에는 만들어지지 않음.
type Window struct {
	sketch.Key
	Start                      time.Time
	Revision, Requests, Errors int64
	P50, P99                   float64 // ms
}

// Export는 내보낸 파일 하나.
type Export struct {
	AsOf      time.Time
	Hours     []time.Time // 파일이 담은 모든 시간의 시작
	Windows   []Window
	RawRoutes int // 라우트가 템플릿이 아니라 뺀 줄 수
}

// 모르는 필드를 거부하므로 쓰지 않는 필드도 적음.
// 0이 정상인 필드는 포인터로 받아 빠졌거나 null인 값을 0으로 읽지 않음. 아래 줄들도 같음.
type headerLine struct {
	Type             string     `json:"type"`
	Schema           string     `json:"schema"`
	AsOf             time.Time  `json:"as_of"`
	From             time.Time  `json:"from"`
	To               time.Time  `json:"to"`
	RelativeAccuracy *float64   `json:"relative_accuracy"`
	CountBasis       string     `json:"count_basis"`
	Rows             *int       `json:"rows"`
	Windows          []hourLine `json:"windows"`
}

type hourLine struct {
	Start     time.Time `json:"window_start"`
	End       time.Time `json:"window_end"`
	Received  *int64    `json:"received_spans"`
	Accepted  *int64    `json:"accepted_spans"`
	NoService *int64    `json:"rejected_no_service"`
	NoRoute   *int64    `json:"rejected_no_route"`
	RawRoute  *int64    `json:"rejected_raw_route"`
	NoMethod  *int64    `json:"rejected_no_method"`
	KeyLimit  *int64    `json:"dropped_key_limit"`
}

func (w hourLine) valid() bool {
	for _, count := range []*int64{w.Received, w.Accepted, w.NoService, w.NoRoute, w.RawRoute, w.NoMethod, w.KeyLimit} {
		if count == nil || *count < 0 {
			return false
		}
	}
	return true
}

type windowLine struct {
	Type     string    `json:"type"`
	Service  string    `json:"service"`
	Method   string    `json:"method"`
	Route    string    `json:"route"`
	Start    time.Time `json:"window_start"`
	End      time.Time `json:"window_end"`
	Revision int64     `json:"revision"`
	Requests int64     `json:"request_count"`
	Errors   *int64    `json:"error_count"`
	P50      *float64  `json:"p50_ms"`
	P99      *float64  `json:"p99_ms"`
}

func (w windowLine) valid() bool {
	return w.Type == "window" && w.Service != "" && w.Method != "" && w.Revision >= 1 && w.Revision <= maxRevision && w.Requests >= 1 &&
		w.Errors != nil && *w.Errors >= 0 && *w.Errors <= w.Requests &&
		w.P50 != nil && *w.P50 >= 0 && w.P99 != nil && *w.P99 >= 0
}

// Read는 dir에서 이름순으로 마지막 내보내기 파일을 읽음.
func Read(dir string) (e Export, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return Export{}, err
	}
	var last string
	for _, entry := range entries {
		if name := entry.Name(); strings.HasPrefix(name, "endpoint-window.v1.") && strings.HasSuffix(name, ".jsonl") {
			last = name
		}
	}
	if last == "" {
		return Export{}, fmt.Errorf("%s에 endpoint-window.v1.*.jsonl이 없음", dir)
	}
	f, err := os.Open(filepath.Join(dir, last))
	if err != nil {
		return Export{}, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	if e, err = Decode(f); err != nil {
		return Export{}, fmt.Errorf("%s: %w", last, err)
	}
	return e, nil
}

// Decode의 오류에는 줄 번호와 필드 이름만 있음. 서비스 이름과 라우트는 적지 않음.
func Decode(r io.Reader) (Export, error) {
	lines := jsontext.NewDecoder(r)
	var h headerLine
	if err := decodeLine(lines, 1, &h); err != nil {
		return Export{}, err
	}
	if h.Type != "header" || h.Schema != "ops-board.endpoint_window.v1" || h.CountBasis != "received_server_spans" || h.AsOf.Before(h.To) || h.RelativeAccuracy == nil || h.Rows == nil {
		return Export{}, fmt.Errorf("%w: 1번째 줄: 머리글", ErrFormat)
	}
	e := Export{AsOf: h.AsOf}
	hours := map[int64]bool{}
	next := h.From
	for _, w := range h.Windows {
		if !w.Start.Equal(next) || !w.Start.Equal(w.Start.Truncate(time.Hour)) || !w.End.Equal(w.Start.Add(time.Hour)) {
			return Export{}, fmt.Errorf("%w: 1번째 줄: windows가 한 시간씩 이어지지 않음", ErrFormat)
		}
		if !w.valid() {
			return Export{}, fmt.Errorf("%w: 1번째 줄: %s 창의 건수가 빠졌거나 음수임", ErrFormat, w.Start.UTC().Format(time.RFC3339))
		}
		e.Hours, hours[w.Start.Unix()] = append(e.Hours, w.Start), true
		next = w.End
	}
	if len(e.Hours) == 0 || !next.Equal(h.To) {
		return Export{}, fmt.Errorf("%w: 1번째 줄: windows가 from에서 to까지가 아님", ErrFormat)
	}

	type hourOf struct {
		sketch.Key
		start int64
	}
	seen := map[hourOf]bool{}
	rows := 0
	for ; lines.PeekKind() != jsontext.KindInvalid; rows++ {
		var w windowLine
		if err := decodeLine(lines, rows+2, &w); err != nil {
			return Export{}, err
		}
		if !w.valid() {
			return Export{}, fmt.Errorf("%w: %d번째 줄: 빠졌거나 범위 밖인 값", ErrFormat, rows+2)
		}
		if !hours[w.Start.Unix()] || !w.End.Equal(w.Start.Add(time.Hour)) {
			return Export{}, fmt.Errorf("%w: %d번째 줄: 머리글에 없는 창", ErrFormat, rows+2)
		}
		key := sketch.Key{Service: w.Service, Method: w.Method, Route: w.Route}
		at := hourOf{key, w.Start.Unix()}
		if seen[at] {
			return Export{}, fmt.Errorf("%w: %d번째 줄: 앞에 나온 창", ErrFormat, rows+2)
		}
		seen[at] = true
		if sketch.CheckRoute(w.Route) != nil {
			e.RawRoutes++
			continue
		}
		e.Windows = append(e.Windows, Window{key, w.Start, w.Revision, w.Requests, *w.Errors, *w.P50, *w.P99})
	}
	if _, err := lines.ReadToken(); !errors.Is(err, io.EOF) {
		return Export{}, fmt.Errorf("%w: %d번째 줄: JSON이 아님", ErrFormat, rows+2)
	}
	if rows != *h.Rows {
		return Export{}, fmt.Errorf("%w: 창 %d줄, 머리글의 rows %d", ErrFormat, rows, *h.Rows)
	}
	return e, nil
}

func decodeLine(lines *jsontext.Decoder, n int, into any) error {
	err := json.UnmarshalDecode(lines, into, json.RejectUnknownMembers(true))
	if err == nil {
		return nil
	}
	if at, ok := errors.AsType[*json.SemanticError](err); ok {
		return fmt.Errorf("%w: %d번째 줄: %s", ErrFormat, n, at.JSONPointer)
	}
	return fmt.Errorf("%w: %d번째 줄을 끝까지 읽지 못함", ErrFormat, n)
}
