package endpoint

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bot-loop/ops-board/rules"
	"github.com/bot-loop/ops-board/sketch"

	"ontology/collect/core"
)

const goldenFile = "testdata/endpoint-window.v1.golden.jsonl"

func golden(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(goldenFile)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// go.mod의 ops-board에 있는 파일. 버전을 올리면 형식과 규칙이 바뀌었는지 아래 테스트가 봄.
func opsBoard(t *testing.T, name string) []byte {
	t.Helper()
	dir, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/bot-loop/ops-board").Output()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(dir)), name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestOpsBoardGolden(t *testing.T) {
	if string(opsBoard(t, "export/"+goldenFile)) != golden(t) {
		t.Errorf("%s이 ops-board의 것과 다름", goldenFile)
	}
}

func TestOpsBoardRules(t *testing.T) {
	rule, err := rules.LoadSlow(bytes.NewReader(opsBoard(t, "rules/slow.yaml")))
	if err != nil {
		t.Fatal(err)
	}
	if rule.LevelsMS[0] != slowMS || rule.MinRequestsPerHour != minSlowRequests || time.Duration(rule.LookbackDays)*24*time.Hour != period {
		t.Errorf("ops-board의 기준 %vms, %d건, %d일", rule.LevelsMS[0], rule.MinRequestsPerHour, rule.LookbackDays)
	}
	w := Window{Key: sketch.Key{Service: "api", Method: "GET", Route: "/orders/{id}"}}
	if got, want := ref(w).ID, rules.EndpointID(w.Key); got != want {
		t.Errorf("객체 ID %q, ops-board는 %q", got, want)
	}
}

func hour(h int) time.Time { return time.Date(2026, 12, 21, h, 0, 0, 0, time.UTC) }

// 02시는 자료가 없는 창, 03시는 orders에 요청이 없던 창임.
func TestGolden(t *testing.T) {
	e, err := Decode(strings.NewReader(golden(t)))
	if err != nil {
		t.Fatal(err)
	}
	if !e.AsOf.Equal(hour(4).Add(10*time.Minute)) || !slices.Equal(e.Hours, []time.Time{hour(1), hour(2), hour(3)}) || e.RawRoutes != 0 {
		t.Errorf("머리글 %v, %v, 뺀 줄 %d", e.AsOf, e.Hours, e.RawRoutes)
	}
	type state struct {
		Snapshot core.Snapshot
		Derived  derived
	}
	want := func(service, method, route string, start time.Time, requests, errorRate, ms float64) state {
		hours := map[string]float64{start.Format(time.RFC3339): ms}
		return state{core.Snapshot{System: "ops_board", Version: start.Add(time.Hour), Markings: []string{},
			Properties: map[string]any{"service": service, "method": method, "route": route, "req_per_h": requests, "error_rate": errorRate},
			Links:      []core.LinkSet{{Link: "endpoint_of", Ends: []core.LinkEnd{{ID: "service:" + service}}}},
		}, derived{hours, hours, 0}}
	}
	got := map[string]state{}
	for _, w := range e.Windows {
		got[ref(w).ID] = state{snapshot(w), properties([]Window{w})}
	}
	if want := map[string]state{
		"endpoint:orders/GET /orders/{id}": want("orders", "GET", "/orders/{id}", hour(1), 3, 1.0/3, 198.368),
		"endpoint:orders/POST /orders":     want("orders", "POST", "/orders", hour(1), 1, 0, 45.154),
		"endpoint:catalog/GET /items/{id}": want("catalog", "GET", "/items/{id}", hour(3), 2, 0, 347.285),
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("계산한 속성\n%+v\n기대값\n%+v", got, want)
	}
}

func TestProperties(t *testing.T) {
	window := func(h int, requests int64, p50 float64) Window {
		return Window{Start: hour(h), Requests: requests, P50: p50, P99: p50 * 2}
	}
	got := properties([]Window{window(0, 10, 300), window(1, 10, 299.999), window(3, 9, 5000), window(4, 10, 0)})
	want := derived{
		P50:       map[string]float64{"2026-12-21T00:00:00Z": 300, "2026-12-21T01:00:00Z": 299.999, "2026-12-21T03:00:00Z": 5000, "2026-12-21T04:00:00Z": 0},
		P99:       map[string]float64{"2026-12-21T00:00:00Z": 600, "2026-12-21T01:00:00Z": 599.998, "2026-12-21T03:00:00Z": 10000, "2026-12-21T04:00:00Z": 0},
		SlowHours: 1,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("얻음 %+v\n기대값 %+v", got, want)
	}
}

func TestDecode_RawRoute(t *testing.T) {
	e, err := Decode(strings.NewReader(strings.Replace(golden(t), `"route":"/orders/{id}"`, `"route":"/orders/12345"`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	if e.RawRoutes != 1 || len(e.Windows) != 2 {
		t.Errorf("뺀 줄 %d, 남은 창 %+v", e.RawRoutes, e.Windows)
	}
}

func TestDecode_Rejects(t *testing.T) {
	lines := strings.SplitAfter(golden(t), "\n")
	order := lines[1]
	const empty = `{"window_start":"2026-12-21T02:00:00Z","window_end":"2026-12-21T03:00:00Z","received_spans":0,"accepted_spans":0,"rejected_no_service":0,"rejected_no_route":0,"rejected_raw_route":0,"rejected_no_method":0,"dropped_key_limit":0},`
	for name, c := range map[string]struct{ old, new, want string }{
		"모르는 스키마":       {"endpoint_window.v1", "endpoint_window.v2", "1번째 줄: 머리글"},
		"다르게 센 요청 수":    {"received_server_spans", "sampled", "1번째 줄: 머리글"},
		"머리글이 아닌 첫 줄":   {`"type":"header"`, `"type":"window"`, "1번째 줄: 머리글"},
		"끝나기 전에 내보낸 창":  {`"as_of":"2026-12-21T04`, `"as_of":"2026-12-21T03`, "1번째 줄: 머리글"},
		"머리글의 모르는 필드":   {`"rows":3`, `"rows":3,"extra":1`, "1번째 줄: /extra"},
		"빠진 창":          {empty, "", "이어지지 않음"},
		"from보다 늦은 첫 창": {`"from":"2026-12-21T01`, `"from":"2026-12-21T00`, "이어지지 않음"},
		"to보다 이른 마지막 창": {`"to":"2026-12-21T04:00`, `"to":"2026-12-21T04:10`, "from에서 to까지"},
		"한 시간이 아닌 창":    {`"window_end":"2026-12-21T03:00`, `"window_end":"2026-12-21T02:30`, "이어지지 않음"},
		"정시가 아닌 창":      {golden(t), strings.ReplaceAll(golden(t), ":00:00Z", ":05:00Z"), "이어지지 않음"},
		"잘린 파일":         {lines[3], "", "창 2줄, 머리글의 rows 3"},
		"중간에 잘린 줄":      {`"p99_ms":347.285}` + "\n", "", "4번째 줄"},
		"JSON이 아닌 끝":    {lines[3], lines[3] + "x", "5번째 줄: JSON이 아님"},
		"창 줄의 모르는 필드":   {`"revision":1`, `"revision":1,"p95_ms":1`, "2번째 줄: /p95_ms"},
		"형식이 다른 값":      {`"request_count":3`, `"request_count":"3"`, "2번째 줄: /request_count"},
		"머리글에 없는 창":     {order, strings.NewReplacer("T01:", "T04:", "T02:", "T05:").Replace(order), "2번째 줄: 머리글에 없는 창"},
		"한 시간이 아닌 창 줄":  {order, strings.Replace(order, "T02:", "T03:", 1), "2번째 줄: 머리글에 없는 창"},
		"두 번 나온 창":      {lines[2], order, "3번째 줄: 앞에 나온 창"},
		"창 줄이 아닌 줄":     {`"type":"window"`, `"type":"total"`, "2번째 줄: 빠졌거나"},
		"빈 서비스":         {`"service":"orders"`, `"service":""`, "2번째 줄: 빠졌거나"},
		"빈 메서드":         {`"method":"GET"`, `"method":""`, "2번째 줄: 빠졌거나"},
		"0인 revision":   {`"revision":1`, `"revision":0`, "2번째 줄: 빠졌거나"},
		"너무 큰 revision": {`"revision":1`, `"revision":3600000000001`, "2번째 줄: 빠졌거나"},
		"빠진 rows":       {`"rows":3,`, "", "1번째 줄: 머리글"},
		"null인 rows":    {`"rows":3`, `"rows":null`, "1번째 줄: 머리글"},
		"빠진 정확도":        {`"relative_accuracy":0.01,`, "", "1번째 줄: 머리글"},
		"null인 정확도":     {`"relative_accuracy":0.01`, `"relative_accuracy":null`, "1번째 줄: 머리글"},
		"요청이 없는 창 줄":    {`"request_count":3,"error_count":1`, `"request_count":0,"error_count":0`, "2번째 줄: 빠졌거나"},
		"요청보다 많은 오류":    {`"error_count":1`, `"error_count":4`, "2번째 줄: 빠졌거나"},
		"음수 오류":         {`"error_count":1`, `"error_count":-1`, "2번째 줄: 빠졌거나"},
		"빠진 오류 수":       {`"error_count":1,`, "", "2번째 줄: 빠졌거나"},
		"null인 p50":     {`"p50_ms":198.368`, `"p50_ms":null`, "2번째 줄: 빠졌거나"},
		"빠진 p50":        {`"p50_ms":198.368,`, "", "2번째 줄: 빠졌거나"},
		"음수 p50":        {`"p50_ms":198.368`, `"p50_ms":-1`, "2번째 줄: 빠졌거나"},
		"빠진 p99":        {`,"p99_ms":198.368`, "", "2번째 줄: 빠졌거나"},
		"음수 p99":        {`"p99_ms":198.368`, `"p99_ms":-1`, "2번째 줄: 빠졌거나"},
		"빈 파일":          {golden(t), "", "1번째 줄"},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(golden(t), c.old) {
				t.Fatalf("골든 파일에 %q가 없음", c.old)
			}
			e, err := Decode(strings.NewReader(strings.Replace(golden(t), c.old, c.new, 1)))
			if !errors.Is(err, ErrFormat) || !strings.Contains(err.Error(), c.want) || !reflect.DeepEqual(e, Export{}) {
				t.Errorf("오류 %v, 기대값 %q. 읽은 것 %+v", err, c.want, e)
			}
			if err != nil && strings.Contains(err.Error(), "orders") {
				t.Errorf("오류에 파일의 값이 있음: %v", err)
			}
		})
	}
}

// 머리글의 건수는 0이 정상이라 빠진 값을 0으로 읽으면 잘린 파일이 통과함. 요청이 없던 02시 창에서 봄.
func TestDecode_RejectsHourCounts(t *testing.T) {
	header, rows, _ := strings.Cut(golden(t), "\n")
	before, hour2, found := strings.Cut(header, `{"window_start":"2026-12-21T02:00:00Z"`)
	if !found {
		t.Fatal("골든 파일에 02시 창이 없음")
	}
	for _, field := range []string{"received_spans", "accepted_spans", "rejected_no_service", "rejected_no_route",
		"rejected_raw_route", "rejected_no_method", "dropped_key_limit"} {
		member := `,"` + field + `":`
		if !strings.Contains(hour2, member+"0") {
			t.Fatalf("골든 파일의 02시 창에 %s가 없음", field)
		}
		for name, value := range map[string]string{"빠짐": "", "null": member + "null", "음수": member + "-1"} {
			t.Run(field+"/"+name, func(t *testing.T) {
				text := before + `{"window_start":"2026-12-21T02:00:00Z"` + strings.Replace(hour2, member+"0", value, 1) + "\n" + rows
				e, err := Decode(strings.NewReader(text))
				if !errors.Is(err, ErrFormat) || !strings.Contains(err.Error(), "2026-12-21T02:00:00Z 창의 건수") || !reflect.DeepEqual(e, Export{}) {
					t.Errorf("오류 %v, 읽은 것 %+v", err, e)
				}
			})
		}
	}
}

// 버전은 창의 끝, revision 순서로 커짐.
func TestVersion(t *testing.T) {
	at := func(h int, revision int64) time.Time {
		return snapshot(Window{Start: hour(h), Revision: revision, Requests: 1}).Version
	}
	order := []time.Time{at(1, 1), at(1, 2), at(1, maxRevision), at(2, 1)}
	if !order[0].Equal(hour(2)) || !slices.IsSortedFunc(order, time.Time.Compare) || len(slices.CompactFunc(order, time.Time.Equal)) != 4 {
		t.Errorf("버전의 순서 %v", order)
	}
}

func TestRead(t *testing.T) {
	dir := t.TempDir()
	put := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(".endpoint-window.v1.20261221T050000Z.jsonl", "쓰는 중")
	put("endpoint-window.v1.20261221T050000Z.jsonl.tmp", "쓰는 중")
	put("notes.jsonl", "다른 파일")
	if _, err := Read(dir); err == nil || !strings.Contains(err.Error(), "없음") {
		t.Errorf("내보낸 파일이 없을 때의 오류 %v", err)
	}
	put("endpoint-window.v1.20261221T030000Z.jsonl", "앞 파일")
	put("endpoint-window.v1.20261221T040000Z.jsonl", golden(t))
	if e, err := Read(dir); err != nil || len(e.Windows) != 3 {
		t.Errorf("창 %d개, 오류 %v", len(e.Windows), err)
	}
	put("endpoint-window.v1.20261221T050000Z.jsonl", "{}")
	if _, err := Read(dir); !errors.Is(err, ErrFormat) || !strings.Contains(err.Error(), "20261221T050000Z") {
		t.Errorf("마지막 파일이 깨졌을 때의 오류 %v", err)
	}
}
