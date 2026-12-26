//go:build integration

package endpoint

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bot-loop/ops-board/sketch"
	"github.com/jackc/pgx/v5/pgxpool"

	"ontology/internal/pgtest"
)

type database struct{ objects, derive *pgxpool.Pool }

func TestPostgres(t *testing.T) {
	pgtest.Deploy(t)
	db := database{connect(t, "ontology_sync"), connect(t, "ontology_derive")}
	for name, test := range map[string]func(*testing.T, database){
		"골든_파일":         testGolden,
		"다시_계산":         testRevision,
		"같은_as_of의_정정본": testCorrection,
		"14일이_지난_창":     testExpired,
		"읽지_않은_시간":      testGap,
		"원시_경로":         testRawRoute,
		"앞선_시계":         testClock,
		"중간에_멈춤":        testInterrupted,
	} {
		t.Run(name, func(t *testing.T) {
			pgtest.Run(t, pgtest.As("", "-c", "TRUNCATE endpoint_hour, endpoint_window, obj_endpoint, obj_endpoint_history, link_endpoint_of, link_endpoint_of_history"))
			test(t, db)
		})
	}
}

func connect(t *testing.T, user string) *pgxpool.Pool {
	t.Helper()
	config, err := pgxpool.ParseConfig("")
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.Database, config.ConnConfig.User, config.ConnConfig.Password = pgtest.Database, user, pgtest.Password
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// run은 text가 마지막 파일인 폴더로 Sync를 실행함.
func (db database) run(t *testing.T, text string) (Report, error) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "endpoint-window.v1.20261221T040000Z.jsonl"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return Sync(t.Context(), dir, db.objects, db.derive)
}

// sync는 바뀐 엔드포인트의 수까지 확인함.
func (db database) sync(t *testing.T, text string, endpoints, changed, derived int, want error) {
	t.Helper()
	report, err := db.run(t, text)
	if want == nil && err != nil || !errors.Is(err, want) {
		t.Errorf("오류 %v, 기대값 %v", err, want)
	}
	if report.Endpoints != endpoints || report.Changed != changed || report.Derived != derived {
		t.Errorf("결과 %+v, 기대값 %d, %d, %d", report, endpoints, changed, derived)
	}
}

const (
	propertiesOf = `SELECT concat_ws(' ', id, source_version, req_per_h, round(error_rate::numeric, 3), p50_ms_by_hour, p99_ms_by_hour, slow_hours_14d) FROM obj_endpoint ORDER BY id`
	slowHours    = `SELECT concat_ws(' ', id, slow_hours_14d, (SELECT count(*) FROM jsonb_object_keys(p50_ms_by_hour))) FROM obj_endpoint ORDER BY id`
)

func wantRows(t *testing.T, sql string, want ...string) {
	t.Helper()
	got := strings.Split(strings.TrimSpace(pgtest.Run(t, pgtest.As("", "-c", sql))), "\n")
	if !slices.Equal(got, want) {
		t.Errorf("%s\n얻음\n%s\n기대값\n%s", sql, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// file은 [to-hours시간, to)를 담고 to에서 10분 뒤에 만든 파일.
func file(t *testing.T, to time.Time, hours int, windows ...Window) string {
	t.Helper()
	accuracy, rows, zero := 0.01, len(windows), int64(0)
	h := headerLine{Type: "header", Schema: "ops-board.endpoint_window.v1", AsOf: to.Add(10 * time.Minute),
		From: to.Add(-time.Duration(hours) * time.Hour), To: to, RelativeAccuracy: &accuracy, CountBasis: "received_server_spans", Rows: &rows}
	for start := h.From; start.Before(to); start = start.Add(time.Hour) {
		h.Windows = append(h.Windows, hourLine{start, start.Add(time.Hour), &zero, &zero, &zero, &zero, &zero, &zero, &zero})
	}
	var out bytes.Buffer
	write := func(line any) {
		if err := json.MarshalWrite(&out, line); err != nil {
			t.Fatal(err)
		}
		out.WriteByte('\n')
	}
	write(h)
	for _, w := range windows {
		write(windowLine{"window", w.Service, w.Method, w.Route, w.Start, w.Start.Add(time.Hour), w.Revision, w.Requests, &w.Errors, &w.P50, &w.P99})
	}
	return out.String()
}

func window(route string, start time.Time, revision, requests int64, p50 float64) Window {
	return Window{sketch.Key{Service: "api", Method: "GET", Route: route}, start, revision, requests, 0, p50, p50}
}

const fortnight = 14 * 24

func testGolden(t *testing.T, db database) {
	want := []string{
		`endpoint:catalog/GET /items/{id} 2026-12-21T04:00:00.000000000Z 2 0.000 {"2026-12-21T03:00:00Z": 347.285} {"2026-12-21T03:00:00Z": 347.285} 0`,
		`endpoint:orders/GET /orders/{id} 2026-12-21T02:00:00.000000000Z 3 0.333 {"2026-12-21T01:00:00Z": 198.368} {"2026-12-21T01:00:00Z": 198.368} 0`,
		`endpoint:orders/POST /orders 2026-12-21T02:00:00.000000000Z 1 0.000 {"2026-12-21T01:00:00Z": 45.154} {"2026-12-21T01:00:00Z": 45.154} 0`,
	}
	db.sync(t, golden(t), 3, 3, 3, ErrGap) // 세 시간만 담은 파일
	wantRows(t, propertiesOf, want...)
	wantRows(t, "SELECT from_id || ' ' || to_id FROM link_endpoint_of ORDER BY from_id",
		"endpoint:catalog/GET /items/{id} service:catalog", "endpoint:orders/GET /orders/{id} service:orders", "endpoint:orders/POST /orders service:orders")
	const observed = "SELECT DISTINCT observed_at = '2026-12-21T04:10:00Z' FROM obj_endpoint"
	wantRows(t, observed, "t")

	const history = "SELECT count(*) FROM obj_endpoint_history"
	wantRows(t, history, "3") // 객체를 쓴 뒤 파생 속성을 채움
	db.sync(t, golden(t), 3, 0, 0, ErrGap)
	wantRows(t, propertiesOf, want...)
	wantRows(t, observed, "t")
	wantRows(t, history, "3")
}

// 겹쳐 내보낸 창은 revision이 큰 쪽이 남음. 옛 파일을 나중에 읽어도 뒤로 가지 않음.
func testRevision(t *testing.T, db database) {
	first := file(t, hour(3), fortnight, window("/a", hour(3).Add(-fortnight*time.Hour), 1, 10, 100), window("/a", hour(1), 1, 10, 100), window("/a", hour(2), 2, 10, 100))
	db.sync(t, first, 1, 1, 1, nil)
	wantRows(t, slowHours, "endpoint:api/GET /a 0 3")

	// 14일이 지난 첫 창이 빠지고 01시 창에 늦은 span이 더해지고 03시 창이 닫힘
	db.sync(t, file(t, hour(4), 48, window("/a", hour(1), 2, 12, 500), window("/a", hour(2), 1, 99, 900), window("/a", hour(3), 1, 20, 400)), 1, 1, 1, nil)
	want := `endpoint:api/GET /a 2026-12-21T04:00:00.000000000Z 20 0.000 ` +
		strings.Repeat(`{"2026-12-21T01:00:00Z": 500, "2026-12-21T02:00:00Z": 100, "2026-12-21T03:00:00Z": 400} `, 2) + `2`
	wantRows(t, propertiesOf, want)
	db.sync(t, first, 1, 0, 0, nil)
	wantRows(t, propertiesOf, want)
}

// as_of가 초까지 같고 마지막 창의 revision만 오른 파일은 시간별 값과 객체 속성을 함께 바꿈. 앞의 파일을 다시 읽어도 뒤로 가지 않음.
func testCorrection(t *testing.T, db database) {
	first, corrected := window("/a", hour(2), 1, 10, 100), window("/a", hour(2), 2, 40, 500)
	corrected.Errors = 10
	db.sync(t, file(t, hour(3), fortnight, first), 1, 1, 1, nil)
	wantRows(t, propertiesOf, `endpoint:api/GET /a 2026-12-21T03:00:00.000000000Z 10 0.000 {"2026-12-21T02:00:00Z": 100} {"2026-12-21T02:00:00Z": 100} 0`)

	want := `endpoint:api/GET /a 2026-12-21T03:00:00.000000001Z 40 0.250 {"2026-12-21T02:00:00Z": 500} {"2026-12-21T02:00:00Z": 500} 1`
	db.sync(t, file(t, hour(3), fortnight, corrected), 1, 1, 1, nil)
	wantRows(t, propertiesOf, want)
	db.sync(t, file(t, hour(3), fortnight, corrected), 1, 0, 0, nil)
	db.sync(t, file(t, hour(3), fortnight, first), 1, 0, 0, nil)
	wantRows(t, propertiesOf, want)
}

// 요청이 끊긴 엔드포인트도 14일이 지난 창이 빠짐.
func testExpired(t *testing.T, db database) {
	start := hour(0).Add(-fortnight * time.Hour)
	db.sync(t, file(t, hour(0), fortnight, window("/a", start, 1, 10, 500), window("/a", start.Add(time.Hour), 1, 10, 500), window("/b", hour(-1), 1, 10, 500)), 2, 2, 2, nil)
	wantRows(t, slowHours, "endpoint:api/GET /a 2 2", "endpoint:api/GET /b 1 1")
	db.sync(t, file(t, hour(1), 48), 2, 0, 1, nil)
	wantRows(t, slowHours, "endpoint:api/GET /a 1 1", "endpoint:api/GET /b 1 1")
	db.sync(t, file(t, hour(2), 48), 1, 0, 1, nil)
	wantRows(t, slowHours, "endpoint:api/GET /a 0 0", "endpoint:api/GET /b 1 1")
	wantRows(t, "SELECT (SELECT count(*) FROM endpoint_window), (SELECT count(*) FROM endpoint_hour)", "1|336")
	wantRows(t, "SELECT count(*) FROM obj_endpoint WHERE deleted_at IS NULL", "2")
}

func testGap(t *testing.T, db database) {
	db.sync(t, file(t, hour(0), fortnight), 0, 0, 0, nil)
	next := hour(0).Add(51 * time.Hour)
	_, err := db.run(t, file(t, next, 48, window("/a", next.Add(-time.Hour), 1, 10, 500)))
	if !errors.Is(err, ErrGap) || !strings.Contains(err.Error(), "3시간.") || !strings.Contains(err.Error(), "--window 51h") {
		t.Errorf("빠진 시간의 오류 %v", err)
	}
	wantRows(t, slowHours, "endpoint:api/GET /a 1 1") // 읽은 시간은 반영함
	_, err = db.run(t, file(t, next.Add(time.Hour), 48))
	if !errors.Is(err, ErrGap) || !strings.Contains(err.Error(), "--window 52h") {
		t.Errorf("채우지 않은 채 다시 실행한 오류 %v", err)
	}
	db.sync(t, file(t, next.Add(time.Hour), 52), 1, 0, 0, nil)
}

func testRawRoute(t *testing.T, db database) {
	report, err := db.run(t, file(t, hour(3), fortnight, window("/orders/12345", hour(1), 1, 10, 500), window("/orders/{id}", hour(1), 1, 10, 500)))
	if !errors.Is(err, ErrRawRoute) || !strings.Contains(err.Error(), "1줄") || strings.Contains(err.Error(), "12345") || report.Endpoints != 1 {
		t.Errorf("결과 %+v, 오류 %v", report, err)
	}
	wantRows(t, "SELECT id FROM obj_endpoint UNION ALL SELECT route FROM endpoint_window", "endpoint:api/GET /orders/{id}", "/orders/{id}")
}

func testClock(t *testing.T, db database) {
	to := time.Now().Truncate(time.Hour).Add(2 * time.Hour)
	if _, err := db.run(t, file(t, to, fortnight, window("/a", to.Add(-time.Hour), 1, 10, 500))); err == nil || !strings.Contains(err.Error(), "as_of") {
		t.Errorf("앞선 시계로 만든 파일의 오류 %v", err)
	}
	wantRows(t, "SELECT (SELECT count(*) FROM endpoint_hour) + (SELECT count(*) FROM obj_endpoint)", "0")
}

// 창만 저장하고 멈춰도 다음 실행이 나머지를 채움.
func testInterrupted(t *testing.T, db database) {
	text := file(t, hour(3), fortnight, window("/a", hour(1), 1, 10, 500))
	e, err := Decode(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := save(t.Context(), db.objects, e); err != nil {
		t.Fatal(err)
	}
	db.sync(t, text, 1, 1, 1, nil)
	wantRows(t, slowHours, "endpoint:api/GET /a 1 1")
}
