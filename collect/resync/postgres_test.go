//go:build integration

package resync

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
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
	"go.opentelemetry.io/otel/metric/noop"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"

	"ontology/collect/core"
	"ontology/collect/reconcile"
	"ontology/internal/pgtest"
)

// collect/core의 테스트와 같은 판.
const (
	botRuntime  = "github.com/bot-loop/bot-runtime@a54a706a0e689c3e58c905ac29c8482e11c0556f"
	temporalCLI = "v1.11.0"
	inboxDB     = "ontology_resync_inbox_test"
	inboxRole   = "inbox_resync_test"
)

var quiet = slog.New(slog.DiscardHandler)

func TestPostgres(t *testing.T) {
	pgtest.Deploy(t)
	w := &world{objects: connect(t, "", pgtest.Database), sync: connect(t, "ontology_sync", pgtest.Database), events: deployInbox(t)}
	w.inbox = connect(t, inboxRole, inboxDB)
	for _, test := range []struct {
		name string
		run  func(*testing.T, *world)
	}{
		{"범위", testPlan},
		{"읽을_객체", testEvents},
		{"지워진_이벤트", testLost},
		{"명령", testCommand},
	} {
		t.Run(test.name, func(t *testing.T) {
			w.exec(t, w.events, "TRUNCATE inbox RESTART IDENTITY")
			w.exec(t, w.objects, "TRUNCATE obj_pull_request, obj_repo")
			test.run(t, w)
		})
	}
}

// world의 objects와 events는 superuser, sync와 inbox는 수집기의 접속.
type world struct{ objects, sync, events, inbox *pgxpool.Pool }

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

func (w *world) exec(t *testing.T, db *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := db.Exec(t.Context(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// deployInbox는 bot-runtime의 마이그레이션과 지난 33일의 파티션이 있는 DB와, 수집기의 권한만 가진 역할을 만듦.
func deployInbox(t *testing.T) *pgxpool.Pool {
	t.Helper()
	server := connect(t, "", "postgres")
	w := &world{}
	w.exec(t, server, "CREATE DATABASE "+inboxDB)
	w.exec(t, server, "CREATE ROLE "+inboxRole+" LOGIN PASSWORD '"+pgtest.Password+"'")
	t.Cleanup(func() {
		_, dropDB := server.Exec(context.Background(), "DROP DATABASE "+inboxDB+" WITH (FORCE)")
		_, dropRole := server.Exec(context.Background(), "DROP ROLE "+inboxRole)
		if err := errors.Join(dropDB, dropRole); err != nil {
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
		w.exec(t, admin, string(sql))
	}
	// inbox_add_partition은 지난 날짜를 거부함
	w.exec(t, admin, `DO $$ DECLARE d date; BEGIN
		FOR d IN SELECT (now() AT TIME ZONE 'UTC')::date + n FROM generate_series(-33, 1) n LOOP
			EXECUTE format('CREATE TABLE %I PARTITION OF inbox FOR VALUES FROM (%L) TO (%L)', 'inbox_' || to_char(d, 'YYYYMMDD'), d || ' 00:00:00+00', d + 1 || ' 00:00:00+00');
		END LOOP; END $$`)
	w.exec(t, admin, "GRANT SELECT ON inbox, inbox_cursor TO "+inboxRole)
	w.exec(t, admin, "GRANT UPDATE (last_id) ON inbox_cursor TO "+inboxRole)
	return admin
}

// receive는 ago 전에 받은 이벤트를 넣고 id를 돌려줌. ref는 `유형 ID`.
func (w *world) receive(t *testing.T, ago time.Duration, ref string) (id int64) {
	t.Helper()
	err := w.events.QueryRow(t.Context(), `INSERT INTO inbox (received_at, state, source, dedupe_key, tenant, type, body_role, body_origin, body)
		VALUES (now() - make_interval(secs => $1), 'stored', 'github', gen_random_uuid(), 'acme', 'changed', 'data', 'github_webhook', to_jsonb($2::text)) RETURNING id`,
		ago.Seconds(), ref).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// store는 버그가 있는 수집기가 쓴 것처럼 title이 `틀림`인 PR을 저장함.
func (w *world) store(t *testing.T, ids ...string) {
	t.Helper()
	store := core.NewStore(w.sync)
	for _, id := range ids {
		now, err := store.Now(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Write(t.Context(), "github", core.Ref{Type: typ, ID: id}, now, pull("틀림")); err != nil {
			t.Fatal(err)
		}
	}
}

func (w *world) want(t *testing.T, want ...string) {
	t.Helper()
	rows, err := w.objects.Query(t.Context(), "SELECT concat_ws(' ', id, title, CASE WHEN deleted_at IS NOT NULL THEN '지움' END) FROM obj_pull_request ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := pgx.CollectRows(rows, pgx.RowTo[string]); err != nil || !slices.Equal(got, want) {
		t.Errorf("저장된 PR %q, %v\n기대값 %q", got, err, want)
	}
}

func (w *world) activities(source core.Source) *activities {
	return &activities{inbox: w.inbox, objects: w.sync, store: core.NewStore(w.sync), sources: map[string]core.Source{"github": source}, log: quiet}
}

// pull의 버전은 늘 같음. 버그를 고쳐도 출처의 버전은 그대로임.
func pull(title string) core.Snapshot {
	return core.Snapshot{System: "github", Version: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Markings: []string{},
		Properties: map[string]any{"title": title, "state": "merged"}}
}

// fake는 어떤 PR이든 title이 `맞음`인 병합된 PR로 돌려주는 고친 수집기.
type fake struct {
	mu    sync.Mutex
	reads []string
	wait  chan struct{} // nil이 아니면 닫힐 때까지 Fetch가 기다림
}

func (f *fake) Name() string { return "github" }

func (f *fake) Refs(e core.Event) ([]core.Ref, error) {
	var body string
	if err := json.Unmarshal(e.Body, &body); err != nil {
		return nil, err
	}
	kind, id, _ := strings.Cut(body, " ")
	return []core.Ref{{Type: kind, ID: id}}, nil
}

func (f *fake) Fetch(ctx context.Context, ref core.Ref) (core.Snapshot, error) {
	f.mu.Lock()
	f.reads = append(f.reads, ref.ID)
	wait := f.wait
	f.mu.Unlock()
	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
			return core.Snapshot{}, ctx.Err()
		}
	}
	return pull("맞음"), nil
}

func (f *fake) List(context.Context, string, time.Time, func(core.Ref) error) error { return nil }

// take는 지금까지 읽은 객체를 돌려주고 비움.
func (f *fake) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	got := slices.Sorted(slices.Values(f.reads))
	f.reads = nil
	return got
}

func (f *fake) block(wait chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.wait = wait
}

// 보관이 보장되는 30일의 안과 밖.
func testPlan(t *testing.T, w *world) {
	a := w.activities(&fake{})
	const day = 24 * time.Hour
	for _, ago := range []time.Duration{31 * day, 20 * day, 2 * day, day} { // id 1~4
		w.receive(t, ago, typ+" pr:R_1#1")
	}
	for name, c := range map[string]struct {
		ago    time.Duration
		full   bool
		cursor cursor
	}{
		"보관 안":      {30*day - time.Minute, false, cursor{After: 1, Until: 4, Mark: 2}},
		"보관 밖":      {30*day + time.Minute, true, cursor{}},
		"가운데부터":     {3 * day, false, cursor{After: 2, Until: 4, Mark: 3}},
		"뒤의 이벤트 없음": {time.Hour, false, cursor{}},
	} {
		s, err := a.Plan(t.Context(), Request{typ, time.Now().Add(-c.ago)})
		if err != nil || s.Report.Full != c.full || s.Cursor != c.cursor || s.Started.IsZero() {
			t.Errorf("%s: %+v, %v", name, s, err)
		}
	}
	for want, req := range map[string]Request{
		"지금보다 뒤임":     {typ, time.Now().Add(time.Hour)},
		"설정되지 않음":     {"Issue", time.Now()},
		"Thread의 수집기": {"Thread", time.Now()},
	} {
		if _, err := a.Plan(t.Context(), req); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, 기대값 %q", req, err, want)
		}
	}
}

// 다른 유형과, 시작한 뒤에 이미 읽힌 객체는 다시 읽지 않음.
func testEvents(t *testing.T, w *world) {
	a := w.activities(&fake{})
	for _, ref := range []string{"PullRequest pr:R_1#1", "Repo repo:R_1", "PullRequest pr:R_1#2", "PullRequest pr:R_1#1", "PullRequest pr:R_1#3"} {
		w.receive(t, time.Hour, ref)
	}
	w.store(t, "pr:R_1#1")
	started, err := a.store.Now(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	w.store(t, "pr:R_1#2")
	page, err := a.Events(t.Context(), typ, cursor{After: 0, Until: 5, Mark: 1}, started)
	if err != nil || page.Lost || page.Cursor != (cursor{5, 5, 5}) || !slices.Equal(page.IDs, []string{"pr:R_1#1", "pr:R_1#3"}) {
		t.Errorf("%+v, %v", page, err)
	}
	if ids, err := a.Stored(t.Context(), typ, "", started); err != nil || !slices.Equal(ids, []string{"pr:R_1#1"}) {
		t.Errorf("저장된 객체 %q, %v", ids, err)
	}
}

// 재처리하는 사이 bot-runtime이 지난 파티션을 지우면 알아챔.
func testLost(t *testing.T, w *world) {
	a := w.activities(&fake{})
	w.receive(t, 32*24*time.Hour, typ+" pr:R_1#1")
	last := w.receive(t, time.Hour, typ+" pr:R_1#2")
	at := cursor{After: 0, Until: last, Mark: 1}
	if page, err := a.Events(t.Context(), typ, at, time.Now()); err != nil || page.Lost || len(page.IDs) != 2 {
		t.Errorf("지우기 전 %+v, %v", page, err)
	}
	w.exec(t, w.events, "UPDATE inbox_cursor SET last_id = 2")
	var dropped bool
	if err := w.events.QueryRow(t.Context(), "SELECT inbox_drop_partition((now() AT TIME ZONE 'UTC')::date - 32)").Scan(&dropped); err != nil || !dropped {
		t.Fatalf("파티션을 지우지 못함: %v", err)
	}
	if page, err := a.Events(t.Context(), typ, at, time.Now()); err != nil || !page.Lost {
		t.Errorf("지운 뒤 %+v, %v", page, err)
	}
	if page, err := a.Events(t.Context(), typ, cursor{After: last, Until: last + 1, Mark: last}, time.Now()); err != nil || !page.Lost {
		t.Errorf("뒤의 이벤트가 없음 %+v, %v", page, err)
	}
}

// 실제 Temporal 서버, 재대조 워커, ontology 명령으로 처음부터 끝까지.
func testCommand(t *testing.T, w *world) {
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
	c, source := server.Client(), &fake{}
	jobs := slices.DeleteFunc(reconcile.GitHub(source, w.sync, quiet), func(job reconcile.Job) bool { return job.ID() != JobID(typ) })
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 2)
	go func() { done <- reconcile.Run(ctx, c, client.DefaultNamespace, noop.NewMeterProvider(), jobs, quiet) }()
	go func() { done <- Run(ctx, c, w.inbox, w.sync, []core.Source{source}, quiet) }()
	defer func() {
		cancel()
		if err := errors.Join(<-done, <-done); err != nil {
			t.Errorf("Run: %v", err)
		}
	}()
	waitSchedule(t, c)

	binary := filepath.Join(t.TempDir(), "ontology")
	build := exec.Command("go", "build", "-o", binary, ".")
	build.Dir = "../.."
	pgtest.Run(t, build)
	command := func(args ...string) (string, error) {
		ctx, stop := context.WithTimeout(t.Context(), time.Minute) // 겹친 실행을 거부하지 못하면 앞의 실행을 끝없이 기다림
		defer stop()
		cmd := exec.CommandContext(ctx, binary, append([]string{"resync"}, args...)...)
		cmd.Env = append(os.Environ(), "TEMPORAL_ADDRESS="+server.FrontendHostPort(), "TEMPORAL_CONFIG_FILE="+filepath.Join(t.TempDir(), "none"))
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	run := func(since, want string) {
		t.Helper()
		if out, err := command(typ, "--since", since); err != nil || !strings.Contains(out, want) {
			t.Errorf("--since %s: %v\n%s\n기대값 %q", since, err, out, want)
		}
	}

	const day = 24 * time.Hour
	w.receive(t, 10*day, "PullRequest pr:R_1#1")
	w.receive(t, 2*day, "PullRequest pr:R_1#2")
	middle := w.receive(t, 2*day, "Repo repo:R_1")
	w.receive(t, day, "PullRequest pr:R_1#2")
	w.exec(t, w.events, "UPDATE inbox_cursor SET last_id = $1", middle) // 앞으로도 뒤로도 옮기지 않는지 보도록 구간의 가운데에 둠
	w.store(t, "pr:R_1#1", "pr:R_1#2", "pr:R_1#3", "pr:R_1#4")
	store := core.NewStore(w.sync)
	now, err := store.Now(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Delete(t.Context(), "github", core.Ref{Type: typ, ID: "pr:R_1#4"}, now); err != nil { // 수집기가 잘못 지움
		t.Fatal(err)
	}

	run("3d", "이벤트 재처리와 재대조\n다시 읽은 객체: 고침 1, 그대로 0, 쓰지 않음 0, 거부 0, 실패 0\n")
	w.want(t, "pr:R_1#1 틀림", "pr:R_1#2 맞음", "pr:R_1#3 틀림", "pr:R_1#4 틀림 지움")
	if got := source.take(); !slices.Equal(got, []string{"pr:R_1#2"}) {
		t.Errorf("다시 읽은 객체 %q", got)
	}
	if at, err := core.NewInbox(w.inbox).Cursor(t.Context()); err != nil || at != middle {
		t.Errorf("수집기의 커서 %d, %v, 기대값 %d", at, err, middle)
	}

	run("31d", "전체 재대조 (이벤트의 보관 기간 30일 밖)\n다시 읽은 객체: 고침 3, 그대로 1,")
	w.want(t, "pr:R_1#1 맞음", "pr:R_1#2 맞음", "pr:R_1#3 맞음", "pr:R_1#4 맞음")
	if got := source.take(); !slices.Equal(got, []string{"pr:R_1#1", "pr:R_1#2", "pr:R_1#3", "pr:R_1#4"}) {
		t.Errorf("다시 읽은 객체 %q", got)
	}

	// 같은 유형을 두 번 실행하지 않음
	release := make(chan struct{})
	source.block(release)
	first, err := Start(t.Context(), c, Request{typ, time.Now().Add(-3 * day)})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := command(typ, "--since", "3d"); err == nil || !strings.Contains(out, "이미 실행 중") {
		t.Errorf("겹친 실행: %v\n%s", err, out)
	}
	close(release)
	var report Report
	if err := first.Get(t.Context(), &report); err != nil || report.Same != 1 {
		t.Errorf("먼저 시작한 실행 %+v, %v", report, err)
	}
}

// waitSchedule은 예약을 만들 때 바로 도는 재대조가 끝나기를 기다림. 뒤에서 세는 읽기와 섞이지 않게 함.
func waitSchedule(t *testing.T, c client.Client) {
	t.Helper()
	for range 600 {
		about, err := c.ScheduleClient().GetHandle(t.Context(), JobID(typ)).Describe(t.Context())
		if err == nil && about.Info.NumActions > 0 {
			started := about.Info.RecentActions[0].StartWorkflowResult
			if err := c.GetWorkflow(t.Context(), started.WorkflowID, started.FirstExecutionRunID).Get(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("60초 안에 첫 재대조가 끝나지 않음")
}
