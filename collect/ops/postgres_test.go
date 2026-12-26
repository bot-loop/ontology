//go:build integration

package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"

	"ontology/collect/core"
	"ontology/internal/pgtest"
)

// collect/core의 테스트와 같은 판.
const (
	botRuntime  = "github.com/bot-loop/bot-runtime@a54a706a0e689c3e58c905ac29c8482e11c0556f"
	temporalCLI = "v1.11.0"
	inboxDB     = "ontology_ops_inbox_test"
)

func TestPostgres(t *testing.T) {
	pgtest.Deploy(t)
	db := connect(t, "ontology_sync", pgtest.Database)
	store := core.NewStore(db)
	t.Run("알림_해소", func(t *testing.T) { testResolved(t, store, db) })
	t.Run("재대조", func(t *testing.T) { testReconcile(t, store, db) })
	t.Run("게이트웨이", func(t *testing.T) {
		testMarkBlocks(t, connect(t, "ontology_api", pgtest.Database), connect(t, "", pgtest.Database))
	})
	t.Run("반영_지연", func(t *testing.T) { testLag(t, store, db) })
}

// connect는 그 역할로 접속한 풀. user가 비면 PG* 환경 변수의 superuser임.
func connect(t *testing.T, user, database string) *pgxpool.Pool {
	t.Helper()
	config, err := pgxpool.ParseConfig("")
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.Database = database
	if user != "" {
		config.ConnConfig.User, config.ConnConfig.Password = user, pgtest.Password
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func must(t *testing.T, db *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := db.Exec(t.Context(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// query는 superuser로 읽은 첫 열. 접속을 바로 닫아 DB를 지우는 정리를 막지 않음.
func query(t *testing.T, sql string, args ...any) []string {
	t.Helper()
	config, err := pgx.ParseConfig("")
	if err != nil {
		t.Fatal(err)
	}
	config.Database = pgtest.Database
	conn, err := pgx.ConnectConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	rows, err := conn.Query(t.Context(), sql, args...)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func wantRows(t *testing.T, what, sql string, want ...string) {
	t.Helper()
	if got := query(t, sql); !slices.Equal(got, want) {
		t.Errorf("%s: %q, 기대값 %q", what, got, want)
	}
}

// fake는 출처의 지금 상태를 들고 있는 도구.
type fake struct {
	source string
	delay  time.Duration
	mu     sync.Mutex
	state  map[string]core.Snapshot
	fail   error
}

func (f *fake) Changed(e core.Event) ([]string, error) {
	return File[Deploy]{Source: f.source}.Changed(e)
}

func (f *fake) Get(ctx context.Context, key string) (core.Snapshot, error) {
	all, err := f.List(ctx, time.Time{})
	if err != nil {
		return core.Snapshot{}, err
	}
	if snap, ok := all[key]; ok {
		return snap, nil
	}
	return core.Snapshot{}, core.ErrGone
}

func (f *fake) List(context.Context, time.Time) (map[string]core.Snapshot, error) {
	time.Sleep(f.delay)
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.state), f.fail
}

func (f *fake) set(key string, snap core.Snapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state[key] = snap
}

func testResolved(t *testing.T, store *core.Store, db *pgxpool.Pool) {
	fired := time.Now().Add(-time.Hour).Truncate(time.Microsecond).Add(789) // DB의 시각 열이 자르는 자리까지 있음
	alert := Alert{Fingerprint: "a", FiredAt: fired, Rule: "slo-burn", Service: "api", Markings: []string{"security"}}
	tool := &fake{state: map[string]core.Snapshot{alert.Key(): alert.Snapshot()}}
	source := Alerts(tool, db)
	sync := func(key string, want core.Result) {
		t.Helper()
		if got, err := store.Sync(t.Context(), source, source.ref(key)); err != nil || got != want {
			t.Errorf("결과 %s, %v, 기대값 %s", got, err, want)
		}
	}
	const state = `SELECT concat_ws(' ', rule, markings[1], (SELECT to_id FROM link_alert_on WHERE from_id = id),
		CASE WHEN resolved_at IS NOT NULL THEN 'resolved' END, CASE WHEN deleted_at IS NOT NULL THEN 'deleted' END) FROM obj_alert WHERE id LIKE 'alert:a/%'`
	sync(alert.Key(), core.Changed)
	wantRows(t, "울리는 알림", state, "slo-burn security service:api")

	delete(tool.state, alert.Key())
	sync(alert.Key(), core.Changed)
	wantRows(t, "목록에서 사라진 알림", state, "slo-burn security service:api resolved")
	const at = "SELECT resolved_at::text FROM obj_alert WHERE id LIKE 'alert:a/%'"
	first := query(t, at)
	sync(alert.Key(), core.Same)
	wantRows(t, "다시 읽은 해소 시각", at, first...)

	// 알림 관리자를 다시 띄우면 목록이 잠깐 비었다가 같은 알림이 돌아옴
	tool.set(alert.Key(), alert.Snapshot())
	sync(alert.Key(), core.Changed)
	wantRows(t, "돌아온 알림", state, "slo-burn security service:api")

	sync("b/1", core.Skipped)
	wantRows(t, "울리는 동안 읽지 못한 알림", "SELECT id FROM obj_alert WHERE id LIKE 'alert:b/%' AND deleted_at IS NULL")
	wantRows(t, "울리는 동안 읽지 못한 알림의 삭제 표시", "SELECT markings::text FROM obj_alert WHERE id LIKE 'alert:b/%'", "{tombstone}")
}

func testReconcile(t *testing.T, store *core.Store, db *pgxpool.Pool) {
	start := time.Now().Add(-time.Hour)
	incident := func(id, title string, updated time.Time, resolved *time.Time) core.Snapshot {
		return Incident{ID: id, UpdatedAt: updated, Title: title, ResolvedAt: resolved, Markings: []string{}}.Snapshot()
	}
	old := start.Add(-2 * recent)
	tool := &fake{state: map[string]core.Snapshot{
		"open":   incident("open", "처음", start, nil),
		"closed": incident("closed", "끝남", start, &start),
		"old":    incident("old", "오래됨", old, &old),
	}}
	source := Incidents(tool)
	reconcile := func(want int) error {
		t.Helper()
		drift, err := Reconcile(t.Context(), store, db, source)
		if drift != want {
			t.Errorf("고친 객체 %d개, 기대값 %d개", drift, want)
		}
		return err
	}
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Error(err)
		}
	}
	const state = "SELECT concat_ws(' ', id, title, CASE WHEN deleted_at IS NOT NULL THEN 'deleted' END) FROM obj_incident ORDER BY id"
	ok(reconcile(3))
	ok(reconcile(0))

	// 웹훅을 놓친 변경과 삭제. 창보다 오래전에 끝난 장애는 목록에 없어도 다시 읽지 않음
	tool.set("open", incident("open", "바뀜", start.Add(time.Minute), nil))
	tool.set("new", incident("new", "새로 열림", start, nil))
	delete(tool.state, "closed")
	delete(tool.state, "old")

	tool.fail = errors.New("두 번째 쪽을 읽지 못함")
	if err := reconcile(0); err == nil {
		t.Error("목록을 읽지 못했는데 성공함")
	}
	wantRows(t, "목록을 읽지 못한 뒤", state, "incident:closed 끝남", "incident:old 오래됨", "incident:open 처음")

	tool.fail = nil
	bad := incident("bad", "표지 없음", start, nil)
	bad.Markings = nil
	tool.set("bad", bad)
	if err := reconcile(3); !errors.Is(err, core.ErrInvalid) || !strings.Contains(err.Error(), "incident:bad") {
		t.Errorf("쓰지 못한 객체의 오류 %v", err)
	}
	wantRows(t, "재대조 뒤", state, "incident:closed 끝남 deleted", "incident:new 새로 열림", "incident:old 오래됨", "incident:open 바뀜")

	// 목록에 없어도 하나씩 읽으면 있는 객체는 지우지 않음
	delete(tool.state, "bad")
	partial := Incidents(&short{tool})
	if drift, err := Reconcile(t.Context(), store, db, partial); err != nil || drift != 0 {
		t.Errorf("덜 온 목록으로 고친 객체 %d개, %v", drift, err)
	}
	wantRows(t, "덜 온 목록 뒤", state, "incident:closed 끝남 deleted", "incident:new 새로 열림", "incident:old 오래됨", "incident:open 바뀜")
}

// short는 오류 없이 빈 목록을 돌려주는 도구.
type short struct{ *fake }

func (*short) List(context.Context, time.Time) (map[string]core.Snapshot, error) { return nil, nil }

type gate struct{ read func() ([]Block, error) }

func (gate) Name() string                              { return "edge-1" }
func (g gate) Blocks(context.Context) ([]Block, error) { return g.read() }

// admin은 superuser. 주체 없는 ontology_api에는 고칠 행이 보이지 않아 준비하는 UPDATE를 대신 실행함.
func testMarkBlocks(t *testing.T, db, admin *pgxpool.Pool) {
	end := time.Now().Add(12 * time.Hour).Truncate(time.Second)
	insert := func(id, cidr, gateway string, expires time.Time) {
		t.Helper()
		must(t, db, `INSERT INTO obj_ip_block (id, source_system, source_version, observed_at, markings, cidr, gateway, expires_at, applied_at, readback_ok)
			VALUES ($1, 'ontology', '1', now(), '{security}', $2, $3, $4, now(), true)`, "ip_block:"+id, cidr, gateway, expires)
	}
	insert("same", "198.51.100.1/32", "edge-1", end.Add(time.Minute))
	insert("missing", "198.51.100.2/32", "edge-1", end)
	insert("widened", "198.51.100.3/32", "edge-1", end)
	insert("cleaned", "198.51.100.4/32", "edge-1", time.Now().Add(-time.Minute))
	insert("other", "198.51.100.5/32", "edge-2", end)
	insert("released", "198.51.100.7/32", "edge-1", end)
	must(t, admin, "UPDATE obj_ip_block SET removed_at = now() WHERE id = 'ip_block:released'")
	entries := []Block{{"same", "198.51.100.1/32", end}, {"widened", "198.51.100.0/24", end}, {"released", "198.51.100.7/32", end}, {"manual", "203.0.113.9/32", end}}
	mark := func(read func() ([]Block, error), want Marked) {
		t.Helper()
		got, err := MarkBlocks(t.Context(), db, gate{read})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.Mismatched, want.Mismatched) || !slices.Equal(got.Unrecorded, want.Unrecorded) || got.Drift != want.Drift {
			t.Errorf("대조 결과 %+v, 기대값 %+v", got, want)
		}
	}
	list := func() ([]Block, error) { return entries, nil }
	const state = `SELECT concat_ws(' ', id, readback_ok, CASE WHEN removed_at IS NOT NULL THEN 'removed' END) FROM obj_ip_block ORDER BY id`
	untouched := []string{"ip_block:cleaned t", "ip_block:missing t", "ip_block:other t", "ip_block:released t removed", "ip_block:same t", "ip_block:widened t"}
	wantRows(t, "처음", state, untouched...)
	if _, err := MarkBlocks(t.Context(), db, gate{func() ([]Block, error) { return nil, errors.New("읽지 못함") }}); err == nil {
		t.Error("목록을 읽지 못했는데 성공함")
	}
	wantRows(t, "목록을 읽지 못한 뒤", state, untouched...)

	differ := []Mismatch{{"ip_block:missing", "missing"}, {"ip_block:released", "not_removed"}, {"ip_block:widened", "cidr"}}
	mark(list, Marked{Mismatched: differ, Unrecorded: []string{"manual"}, Drift: 5})
	marked := []string{"ip_block:cleaned t removed", "ip_block:missing f", "ip_block:other t", "ip_block:released f removed", "ip_block:same t", "ip_block:widened f"}
	wantRows(t, "대조 뒤", state, marked...)
	wantRows(t, "맞춘 만료", "SELECT (expires_at = '"+end.Format(time.RFC3339)+"')::text FROM obj_ip_block WHERE id = 'ip_block:same'", "true")
	mark(list, Marked{Mismatched: differ, Unrecorded: []string{"manual"}})
	wantRows(t, "두 번째 대조 뒤", state, marked...)

	// 목록을 읽는 사이 실행기가 넣은 차단은 옛 목록으로 판정하지 않음
	entries = entries[:1]
	must(t, admin, "UPDATE obj_ip_block SET removed_at = now() WHERE id IN ('ip_block:missing', 'ip_block:widened')")
	mark(func() ([]Block, error) {
		insert("late", "198.51.100.6/32", "edge-1", end)
		return entries, nil
	}, Marked{Drift: 3})
	wantRows(t, "다시 같아진 뒤", state, "ip_block:cleaned t removed", "ip_block:late t", "ip_block:missing t removed",
		"ip_block:other t", "ip_block:released t removed", "ip_block:same t", "ip_block:widened t removed")
	mark(list, Marked{Mismatched: []Mismatch{{"ip_block:late", "missing"}}, Drift: 1})

	// 대조가 행을 읽는 때에 커밋되지 않은 해제가 있음. 잠그고 읽지 않으면 옛 값의 빈 removed_at으로 해제를 덮어씀
	mark(func() ([]Block, error) {
		release(t, admin, "ip_block:same")
		return entries, nil
	}, Marked{Mismatched: []Mismatch{{"ip_block:late", "missing"}}})
	wantRows(t, "대조 중의 해제", "SELECT (removed_at IS NOT NULL)::text FROM obj_ip_block WHERE id = 'ip_block:same'", "true")
}

// release는 차단을 해제하는 트랜잭션을 열고, 대조가 그 행을 기다리기 시작하면 커밋함.
func release(t *testing.T, admin *pgxpool.Pool, id string) {
	t.Helper()
	tx, err := admin.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), "UPDATE obj_ip_block SET removed_at = now() WHERE id = $1", id); err != nil {
		t.Fatal(errors.Join(err, tx.Rollback(context.Background())))
	}
	done := make(chan error, 1)
	t.Cleanup(func() {
		if err := <-done; err != nil {
			t.Errorf("해제: %v", err)
		}
	})
	go func() {
		var waiting bool
		for deadline := time.Now().Add(30 * time.Second); !waiting && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			err := admin.QueryRow(context.Background(), `SELECT EXISTS (SELECT FROM pg_stat_activity
				WHERE datname = current_database() AND usename = 'ontology_api' AND wait_event_type = 'Lock')`).Scan(&waiting)
			if err != nil {
				done <- errors.Join(err, tx.Rollback(context.Background()))
				return
			}
		}
		if !waiting {
			done <- errors.Join(errors.New("대조가 해제 중인 행을 기다리지 않음"), tx.Rollback(context.Background()))
			return
		}
		done <- tx.Commit(context.Background())
	}()
}

// 이벤트가 inbox에 들어온 때부터 객체가 바뀔 때까지. 출처의 응답은 100ms가 걸림.
func testLag(t *testing.T, store *core.Store, db *pgxpool.Pool) {
	const events = 200 // 수집기마다
	admin := deployInbox(t)
	server, err := testsuite.StartDevServer(t.Context(), testsuite.DevServerOptions{
		CachedDownload: testsuite.CachedDownload{Version: temporalCLI}, ClientOptions: &client.Options{}, LogLevel: "error",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.Stop(); err != nil {
			t.Error(err)
		}
	})
	tools := map[string]*fake{}
	for _, name := range []string{"alert", "incident", "deploy"} {
		tools[name] = &fake{source: name, delay: 100 * time.Millisecond, state: map[string]core.Snapshot{}}
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- core.Run(ctx, server.Client(), core.NewInbox(admin), store,
			[]core.Source{Alerts(tools["alert"], db), Incidents(tools["incident"]), Deploys(tools["deploy"])})
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run: %v", err)
		}
	}()
	received := map[string]time.Time{}
	for i := range events {
		at, key := time.Now(), fmt.Sprintf("lag-%d", i)
		tools["alert"].set(key, Alert{Fingerprint: key, FiredAt: at, Markings: []string{}}.Snapshot())
		tools["incident"].set(key, Incident{ID: key, UpdatedAt: at, Markings: []string{}}.Snapshot())
		tools["deploy"].set(key, Deploy{ID: key, UpdatedAt: at, Markings: []string{}}.Snapshot())
		for name := range tools {
			var got time.Time
			err := admin.QueryRow(t.Context(), `INSERT INTO inbox (received_at, state, source, dedupe_key, tenant, type, body_role, body_origin, body)
				VALUES (clock_timestamp(), 'stored', $1, gen_random_uuid(), 'acme', 'changed', 'data', $1, jsonb_build_object('id', $2::text)) RETURNING received_at`, name, key).Scan(&got)
			if err != nil {
				t.Fatal(err)
			}
			received[name+":"+key] = got
		}
		time.Sleep(100 * time.Millisecond)
	}
	const written = `SELECT id || ' ' || to_char(valid_from AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"') FROM
		(SELECT id, valid_from FROM obj_alert UNION ALL SELECT id, valid_from FROM obj_incident UNION ALL SELECT id, valid_from FROM obj_deploy) o WHERE id LIKE '%:lag-%'`
	var rows []string
	for deadline := time.Now().Add(2 * time.Minute); len(rows) < 3*events; time.Sleep(time.Second) {
		if time.Now().After(deadline) {
			t.Fatalf("2분 안에 쓴 객체 %d개, 기대값 %d개", len(rows), 3*events)
		}
		rows = query(t, written)
	}
	lags := map[string][]time.Duration{}
	for _, row := range rows {
		id, at, _ := strings.Cut(row, " ")
		changed, err := time.Parse(time.RFC3339Nano, at)
		if err != nil {
			t.Fatal(err)
		}
		name, _, _ := strings.Cut(id, ":")
		lags[name] = append(lags[name], changed.Sub(received[id]))
	}
	for _, name := range slices.Sorted(maps.Keys(tools)) {
		all := lags[name]
		slices.Sort(all)
		p95 := all[len(all)*95/100]
		t.Logf("%s %d건: p50 %s, p95 %s, 최대 %s", name, len(all), all[len(all)/2].Round(time.Millisecond), p95.Round(time.Millisecond), all[len(all)-1].Round(time.Millisecond))
		if p95 > 2*time.Minute {
			t.Errorf("%s의 반영 p95 %s가 2분을 넘음", name, p95)
		}
	}
}

// deployInbox는 bot-runtime의 마이그레이션을 적용한 DB.
func deployInbox(t *testing.T) *pgxpool.Pool {
	t.Helper()
	server := connect(t, "", "postgres")
	must(t, server, "CREATE DATABASE "+inboxDB)
	t.Cleanup(func() {
		if _, err := server.Exec(context.Background(), "DROP DATABASE "+inboxDB+" WITH (FORCE)"); err != nil {
			t.Error(err)
		}
	})
	var module struct{ Dir string }
	if err := json.Unmarshal([]byte(pgtest.Run(t, exec.Command("go", "mod", "download", "-json", botRuntime))), &module); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(module.Dir, "migrations", "*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("bot-runtime의 마이그레이션 %v: %v", files, err)
	}
	admin := connect(t, "", inboxDB)
	for _, file := range files {
		sql, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		must(t, admin, string(sql))
	}
	must(t, admin, "SELECT inbox_add_partition((now() AT TIME ZONE 'UTC')::date + d) FROM generate_series(0, 1) d")
	return admin
}
