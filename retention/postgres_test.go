//go:build integration

package retention

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"

	"ontology/internal/pgtest"
)

const cleaner = "ontology_derive" // 정리 함수를 부르는 역할

func TestPostgres(t *testing.T) {
	pgtest.Deploy(t)
	t.Run("달_경계", testMonthBoundary)
	t.Run("기간_안_분리_거부", testKeepsRecentMonths)
	t.Run("보관_기간_설정", testPolicy)
	t.Run("밀린_기본_파티션", testBacklog)
	t.Run("지워진_객체", testDeletedObjects)
	t.Run("되살아난_객체", testRevivedObject)
	t.Run("같은_ID", testDuplicateID)
	t.Run("잠금_대기", testLockTimeout)
	t.Run("새_유형", testNewType)
	t.Run("있던_행", testExistingRows)
	t.Run("예약", testSchedule)
}

// as는 PG* 환경 변수를 그 역할로 바꿈. Clean이 같은 변수를 읽음.
func as(t *testing.T, user string) {
	t.Helper()
	t.Setenv("PGDATABASE", pgtest.Database)
	t.Setenv("PGUSER", user)
	t.Setenv("PGPASSWORD", pgtest.Password)
}

func connect(t *testing.T, user string) *pgx.Conn {
	t.Helper()
	as(t, user)
	conn, err := pgx.Connect(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

func must(t *testing.T, conn *pgx.Conn, sql string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(t.Context(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func query[T any](t *testing.T, conn *pgx.Conn, sql string, args ...any) []T {
	t.Helper()
	rows, err := conn.Query(t.Context(), sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	values, err := pgx.CollectRows(rows, pgx.RowTo[T])
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return values
}

func expect[T comparable](t *testing.T, conn *pgx.Conn, sql string, want ...T) {
	t.Helper()
	if got := query[T](t, conn, sql); !slices.Equal(got, want) {
		t.Errorf("%s\n얻음 %v, 원함 %v", sql, got, want)
	}
}

func expectRefusal(t *testing.T, what string, err error, code string) {
	t.Helper()
	var refused *pgconn.PgError
	if !errors.As(err, &refused) || refused.Code != code {
		t.Errorf("%s: 오류 %v, 원함 %s", what, err, code)
	}
}

func clean(t *testing.T) Report {
	t.Helper()
	as(t, cleaner)
	report, err := Clean(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return report
}

// monthsAgo는 이번 달에서 n달 앞인 달의 첫 시각.
func monthsAgo(n int) time.Time {
	now := time.Now().UTC()
	return time.Date(now.Year(), now.Month()-time.Month(n), 1, 0, 0, 0, 0, time.UTC)
}

func partition(base string, month time.Time) string {
	return "monthly." + base + month.Format("_200601")
}

func addHistory(t *testing.T, owner *pgx.Conn, id string, end time.Time) {
	t.Helper()
	must(t, owner, "INSERT INTO obj_repo_history VALUES ($1::timestamptz - interval '1h', $1, jsonb_build_object('id', $2::text))", end, id)
}

const historyIDs = "SELECT state->>'id' FROM obj_repo_history ORDER BY valid_to"

func addRun(id string) string {
	return fmt.Sprintf("INSERT INTO obj_bot_run (id, source_system, source_version, observed_at, markings, bot) VALUES ('bot_run:%s', 'otel', '1', now(), '{}', 'a')", id)
}

func testMonthBoundary(t *testing.T) {
	owner := connect(t, pgtest.Owner)
	must(t, owner, "SET timezone = 'America/Los_Angeles'")
	for _, test := range []struct {
		end, at string
		months  int
		want    bool
	}{
		{"2025-12-01T00:00:00Z", "2026-12-31T23:59:59.999999Z", 13, false},
		{"2025-12-01T00:00:00Z", "2027-01-01T00:00:00Z", 13, true},
		{"2026-01-01T00:00:00Z", "2027-01-01T00:00:00Z", 13, false},
		{"2025-12-01T00:00:00Z", "2026-12-31T23:59:59.999999Z", 12, true},
		{"2026-03-01T00:00:00Z", "2027-03-31T00:00:00Z", 13, false}, // 13달 전은 2월 28일
	} {
		got := query[bool](t, owner, "SELECT month_expired($1::text::timestamptz, $2, $3::text::timestamptz)", test.end, test.months, test.at)
		if got[0] != test.want {
			t.Errorf("끝이 %s인 달을 %s에 %d개월로 본 결과 %v", test.end, test.at, test.months, got[0])
		}
	}
}

func testKeepsRecentMonths(t *testing.T) {
	owner, worker := connect(t, pgtest.Owner), connect(t, cleaner)
	kept, expired := monthsAgo(13), monthsAgo(14)
	addHistory(t, owner, "expired", kept.Add(-time.Microsecond))
	addHistory(t, owner, "kept", kept)
	must(t, worker, "SELECT add_month_partitions('obj_repo_history')")
	expect(t, owner, "SELECT tableoid::regclass::text FROM obj_repo_history ORDER BY valid_to",
		partition("obj_repo_history", expired), partition("obj_repo_history", kept))

	for _, name := range []string{partition("obj_repo_history", kept), partition("obj_repo_history", monthsAgo(0)), "monthly.obj_repo_history_default", "obj_repo_history", "obj_repo"} {
		oid := query[uint32](t, owner, "SELECT $1::text::regclass::oid", name)[0]
		_, err := worker.Exec(t.Context(), "SELECT drop_expired_partition($1::oid)", oid)
		expectRefusal(t, name, err, "55000")
	}
	expect(t, owner, historyIDs, "expired", "kept")

	if got, want := clean(t).Dropped, []string{partition("obj_repo_history", expired)}; !slices.Equal(got, want) {
		t.Errorf("지운 파티션 %v, 원함 %v", got, want)
	}
	expect(t, owner, historyIDs, "kept")
	expect[string](t, owner, fmt.Sprintf("SELECT relname::text FROM pg_class WHERE oid = to_regclass('%s')", partition("obj_repo_history", expired)))
	if again := clean(t); again.Added != 0 || len(again.Dropped) != 0 {
		t.Errorf("할 일이 없는데 %v", again)
	}
}

func testPolicy(t *testing.T) {
	owner, worker := connect(t, pgtest.Owner), connect(t, cleaner)
	expect(t, owner, "SELECT keep_months || ' ' || deleted_days FROM retention_policy", "13 90")
	pgtest.Denied(t, cleaner, "UPDATE retention_policy SET keep_months = 1")
	for _, sql := range []string{"UPDATE retention_policy SET keep_months = 0", "UPDATE retention_policy SET deleted_days = 0"} {
		_, err := owner.Exec(t.Context(), sql)
		expectRefusal(t, sql, err, "23514")
	}
	expect[string](t, worker, "SELECT expired_partitions()::text")
	must(t, owner, "UPDATE retention_policy SET keep_months = 12")
	expect(t, owner, "SELECT expired_partitions()::text", partition("obj_repo_history", monthsAgo(13)))
	must(t, owner, "UPDATE retention_policy SET keep_months = 13")
	for _, function := range []string{"attach_history()", "partition_by_month('obj_repo', 'valid_from')", "erase_action('proposal:1')"} {
		pgtest.Denied(t, cleaner, "SELECT "+function)
	}
	for _, function := range []string{"expired_partitions()", "add_month_partitions(0)", "drop_expired_partition(0)", "purge_deleted(0)"} {
		pgtest.Denied(t, "ontology_api", "SELECT "+function)
	}
}

func testBacklog(t *testing.T) {
	owner := connect(t, pgtest.Owner)
	must(t, owner, "TRUNCATE obj_repo_history")
	// 두 달 동안 정리 작업이 멈춰 이번 달 파티션이 없는 상태
	for _, base := range []string{"obj_repo_history", "obj_bot_run"} {
		must(t, owner, "DROP TABLE "+partition(base, monthsAgo(0)))
	}
	addHistory(t, owner, "old", monthsAgo(1))
	addHistory(t, owner, "now", time.Now())
	addHistory(t, owner, "future", monthsAgo(-900))
	must(t, owner, addRun("backlog"))
	expect(t, owner, "SELECT DISTINCT tableoid::regclass::text FROM obj_repo_history", "monthly.obj_repo_history_default")

	if got := clean(t); got.Added != 3 {
		t.Errorf("만든 파티션 %d개, 원함 3", got.Added)
	}
	expect(t, owner, historyIDs, "old", "now", "future")
	expect(t, owner, "SELECT tableoid::regclass::text FROM obj_repo_history ORDER BY valid_to",
		partition("obj_repo_history", monthsAgo(1)), partition("obj_repo_history", monthsAgo(0)), "monthly.obj_repo_history_default")
	expect(t, owner, "SELECT tableoid::regclass::text FROM obj_bot_run", partition("obj_bot_run", monthsAgo(0)))
	expect[string](t, owner, "SELECT state::text FROM obj_bot_run_history")

	// 기본 파티션의 트리거도 다시 켜져 있음
	must(t, owner, strings.NewReplacer("(id,", "(id, recorded_at,", "'bot_run:future',", "'bot_run:future', now() + interval '10 years',").Replace(addRun("future")))
	must(t, owner, "UPDATE obj_bot_run SET bot = 'b'")
	expect(t, owner, "SELECT state->>'id' || ' ' || (state->>'bot') FROM obj_bot_run_history ORDER BY 1", "bot_run:backlog a", "bot_run:future a")
	must(t, owner, "DELETE FROM obj_bot_run")
	must(t, owner, "TRUNCATE obj_repo_history, obj_bot_run_history")
}

func testDeletedObjects(t *testing.T) {
	owner := connect(t, pgtest.Owner)
	must(t, owner, `INSERT INTO obj_repo (id, source_system, source_version, observed_at, markings, full_name, deleted_at)
		SELECT 'repo:' || name, 'github', '1', now(), '{}', name, at FROM (VALUES
			('old', now() - interval '90 days'), ('recent', now() - interval '90 days' + interval '1 minute'), ('live', NULL)) v (name, at)`)
	must(t, owner, addRun("old"))
	must(t, owner, "UPDATE obj_bot_run SET deleted_at = now() - interval '91 days'")
	must(t, owner, `INSERT INTO obj_commit (id, source_system, source_version, observed_at, markings, deleted_at)
		SELECT 'commit:' || n, 'github', '1', now(), '{}', now() - interval '91 days' FROM generate_series(1, 2500) n`)
	must(t, owner, `INSERT INTO obj_proposal (id, source_system, source_version, observed_at, markings, action_type, deleted_at)
		VALUES ('proposal:1', 'api', '1', now(), '{}', 'block_ip', now() - interval '1 year')`)

	if got := clean(t); got.Purged != 2502 {
		t.Errorf("지운 객체 %d개, 원함 2502", got.Purged)
	}
	expect(t, owner, "SELECT id FROM obj_repo ORDER BY id", "repo:live", "repo:recent")
	expect(t, owner, "SELECT state->>'full_name' FROM obj_repo_history", "old")
	expect(t, owner, "SELECT count(*) FROM obj_bot_run UNION ALL SELECT count(*) FROM obj_commit", int64(0), 0)
	expect(t, owner, "SELECT count(*) FROM obj_commit_history", int64(2500))
	// 앞의 갱신과 정리가 한 번씩 남김
	expect(t, owner, "SELECT count(*) FROM obj_bot_run_history WHERE state->>'id' = 'bot_run:old'", int64(2))

	expect(t, owner, "SELECT id FROM obj_proposal", "proposal:1")
	expect(t, owner, "SELECT count(*) FROM purgeable_tables() WHERE purgeable_tables::text ~ '_(proposal|approval|execution|outcome|history)'", int64(0))
	expect(t, owner, "SELECT count(*) FROM purgeable_tables()", int64(20))
	_, err := connect(t, cleaner).Exec(t.Context(), "SELECT purge_deleted('obj_proposal')")
	expectRefusal(t, "액션 기록", err, "42809")
}

// 정리가 행을 찾은 뒤에 수집기가 객체를 되살리면 그 객체는 남음.
func testRevivedObject(t *testing.T) {
	owner, worker := connect(t, pgtest.Owner), connect(t, cleaner)
	must(t, owner, `INSERT INTO obj_repo (id, source_system, source_version, observed_at, markings, deleted_at)
		VALUES ('repo:back', 'github', '1', now(), '{}', now() - interval '91 days')`)
	tx, err := owner.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), "UPDATE obj_repo SET deleted_at = NULL WHERE id = 'repo:back'"); err != nil {
		t.Fatal(err)
	}
	purged := make(chan error, 1)
	go func() {
		_, err := worker.Exec(t.Context(), "SELECT purge_deleted('obj_repo')")
		purged <- err
	}()
	waitBlocked(t, worker, purged)
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-purged; err != nil {
		t.Fatal(err)
	}
	expect(t, owner, "SELECT count(*) FROM obj_repo WHERE id = 'repo:back'", int64(1))
}

// waitBlocked는 접속이 잠금을 기다리기 시작할 때까지 봄. 그 전에 끝나면 실패함.
func waitBlocked(t *testing.T, conn *pgx.Conn, done <-chan error) {
	t.Helper()
	observer := connect(t, pgtest.Owner)
	for !query[bool](t, observer, "SELECT cardinality(pg_blocking_pids($1)) > 0", int32(conn.PgConn().PID()))[0] {
		if len(done) > 0 {
			t.Fatalf("기다리지 않고 끝남: %v", <-done)
		}
	}
}

func testDuplicateID(t *testing.T) {
	owner, other := connect(t, pgtest.Owner), connect(t, pgtest.Owner)
	must(t, owner, strings.NewReplacer("(id,", "(id, recorded_at,", "'bot_run:1',", "'bot_run:1', now() - interval '3 months',").Replace(addRun("1")))
	_, err := owner.Exec(t.Context(), addRun("1"))
	expectRefusal(t, "다른 달의 같은 ID", err, "23505")

	tx, err := owner.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), addRun("2")); err != nil {
		t.Fatal(err)
	}
	added := make(chan error, 1)
	go func() {
		_, err := other.Exec(t.Context(), addRun("2"))
		added <- err
	}()
	waitBlocked(t, other, added)
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	expectRefusal(t, "동시에 더한 같은 ID", <-added, "23505")
	expect(t, owner, "SELECT id FROM obj_bot_run ORDER BY id", "bot_run:1", "bot_run:2")

	// 수집기의 권한으로는 기록 시각을 정하지 못함
	pgtest.Denied(t, "ontology_sync", "BEGIN; SET LOCAL ROLE ontology_sync_botrun; UPDATE obj_bot_run SET recorded_at = now()")
	pgtest.Run(t, pgtest.As("ontology_sync", "-c", "BEGIN; SET LOCAL ROLE ontology_sync_botrun; "+addRun("3")+"; COMMIT"))
}

func testLockTimeout(t *testing.T) {
	owner := connect(t, pgtest.Owner)
	must(t, owner, "DROP TABLE "+partition("link_authored_history", monthsAgo(-2)))
	tx, err := owner.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), "SELECT count(*) FROM link_authored_history"); err != nil {
		t.Fatal(err)
	}
	as(t, cleaner)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err = Clean(ctx)
	expectRefusal(t, "긴 조회와 겹친 정리", err, "55P03")
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	clean(t)
	expect(t, owner, fmt.Sprintf("SELECT to_regclass('%s') IS NOT NULL", partition("link_authored_history", monthsAgo(-2))), true)
}

func testNewType(t *testing.T) {
	owner := connect(t, pgtest.Owner)
	must(t, owner, "CREATE TABLE obj_new (id text PRIMARY KEY, deleted_at timestamptz)")
	must(t, owner, "SELECT attach_history()")
	must(t, owner, "INSERT INTO obj_new VALUES ('new:1', now() - interval '91 days')")
	expect(t, owner, "SELECT count(*) FROM pg_inherits WHERE inhparent = 'obj_new_history'::regclass", int64(4))
	if got := clean(t); got.Purged != 1 {
		t.Errorf("지운 객체 %d개, 원함 1", got.Purged)
	}
	expect(t, owner, "SELECT tableoid::regclass::text FROM obj_new_history", partition("obj_new_history", monthsAgo(0)))
	expect(t, owner, "SELECT count(*) FROM pg_class WHERE relname ~ '_history.*_history'", int64(0))
}

// 파티션 마이그레이션보다 먼저 쌓인 행이 그대로 그 달의 파티션으로 옮겨 가는지 봄.
func testExistingRows(t *testing.T) {
	const database = "ontology_before"
	before := func(args ...string) string {
		return pgtest.Run(t, pgtest.As("", append([]string{"-d", database}, args...)...))
	}
	pgtest.Run(t, pgtest.As("", "-c", "CREATE DATABASE "+database))
	t.Cleanup(func() { pgtest.Run(t, pgtest.As("", "-c", "DROP DATABASE "+database)) })
	files, err := filepath.Glob("../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	const rows = "SELECT id, valid_from, bot FROM obj_bot_run; SELECT * FROM obj_repo_history ORDER BY valid_to"
	var want string
	for _, file := range files {
		if filepath.Base(file) == "0013_partitions.sql" {
			before("-c", addRun("1"), "-c", `INSERT INTO obj_repo_history
				SELECT at, at, '{"id": "repo:1"}' FROM generate_series(now() - interval '3 months', now(), interval '1 month') at`)
			want = before("-c", rows)
		}
		before("-1", "-f", file)
	}
	if got := before("-c", rows); got != want || strings.Count(got, "\n") != 5 {
		t.Errorf("얻음\n%s\n원함\n%s", got, want)
	}
	if got := before("-c", "SELECT count(*) FROM monthly.obj_repo_history_default; SELECT count(DISTINCT tableoid) FROM obj_repo_history"); got != "0\n4\n" {
		t.Errorf("기본 파티션에 남은 행과 나뉜 파티션의 수 %q", got)
	}
}

func testSchedule(t *testing.T) {
	as(t, cleaner)
	server, err := testsuite.StartDevServer(t.Context(), testsuite.DevServerOptions{
		CachedDownload: testsuite.CachedDownload{Version: "v1.11.0"}, LogLevel: "error",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.Stop(); err != nil {
			t.Error(err)
		}
	})
	c := server.Client()
	w := NewWorker(c)
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Stop)
	if err := EnsureSchedule(t.Context(), c, client.DefaultNamespace); err != nil {
		t.Fatal(err)
	}
	handle := c.ScheduleClient().GetHandle(t.Context(), ScheduleID)
	if err := EnsureSchedule(t.Context(), c, client.DefaultNamespace); err != nil {
		t.Fatal(err)
	}
	if about, err := handle.Describe(t.Context()); err != nil || about.Info.LastUpdateAt.Unix() > 0 {
		t.Fatalf("같은 정의인데 고침 %+v, %v", about, err)
	}
	// 앞 버전이 다른 시각으로 만들었고 사람이 멈춰 둔 예약
	err = handle.Update(t.Context(), client.ScheduleUpdateOptions{DoUpdate: func(in client.ScheduleUpdateInput) (*client.ScheduleUpdate, error) {
		schedule := in.Description.Schedule
		schedule.Spec = &client.ScheduleSpec{Calendars: []client.ScheduleCalendarSpec{{Hour: []client.ScheduleRange{{Start: 3}}}}}
		schedule.State.Paused = true
		return &client.ScheduleUpdate{Schedule: &schedule}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := EnsureSchedule(t.Context(), c, client.DefaultNamespace); err != nil {
		t.Fatal(err)
	}
	described, err := handle.Describe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !described.Schedule.State.Paused {
		t.Error("멈춰 둔 예약이 다시 켜짐")
	}
	if next := described.Info.NextActionTimes; len(next) < 2 || next[0].UTC().Hour() != 18 || next[1].Sub(next[0]) != 24*time.Hour {
		t.Errorf("다음 실행 %v, 원함 매일 18시 UTC", next)
	}

	owner := connect(t, pgtest.Owner)
	as(t, cleaner)
	addHistory(t, owner, "scheduled", monthsAgo(13).Add(-time.Second))
	if err := handle.Trigger(t.Context(), client.ScheduleTriggerOptions{Overlap: enums.SCHEDULE_OVERLAP_POLICY_SKIP}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var id string
	for ; id == ""; time.Sleep(100 * time.Millisecond) {
		described, err := handle.Describe(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if actions := described.Info.RecentActions; len(actions) > 0 {
			id = actions[0].StartWorkflowResult.WorkflowID
		}
	}
	var report Report
	if err := c.GetWorkflow(ctx, id, "").Get(ctx, &report); err != nil {
		t.Fatal(err)
	}
	if want := []string{partition("obj_repo_history", monthsAgo(14))}; !slices.Equal(report.Dropped, want) {
		t.Errorf("예약으로 지운 파티션 %v, 원함 %v", report.Dropped, want)
	}
}
