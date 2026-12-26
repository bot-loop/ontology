//go:build integration

package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"

	"ontology/defs"
	"ontology/internal/pgtest"
)

const (
	botRuntime   = "github.com/bot-loop/bot-runtime@a54a706a0e689c3e58c905ac29c8482e11c0556f" // inbox의 마이그레이션
	temporalCLI  = "v1.11.0"                                                                  // bot-runtime의 통합 테스트와 같은 판. 서버 1.33.0
	inboxDB      = "ontology_inbox_test"
	inboxRole    = "inbox_ontology_test"
	inboxBarrier = "SELECT pg_advisory_xact_lock_shared(1768841839, 1)" // 관문이 넣기 전에 잡는 잠금
)

func TestPostgres(t *testing.T) {
	pgtest.Deploy(t)
	store := NewStore(connect(t, "ontology_sync", pgtest.Database))
	t.Run("버전_역전", func(t *testing.T) { testVersion(t, store) })
	t.Run("늦게_온_응답", func(t *testing.T) { testObserved(t, store) })
	t.Run("다시_쓰기", func(t *testing.T) { testIdempotent(t, store) })
	t.Run("동시_쓰기", func(t *testing.T) { testConcurrent(t, store) })
	t.Run("삭제", func(t *testing.T) { testDelete(t, store) })
	t.Run("다시_확인한_삭제", func(t *testing.T) { testGoneAgain(t, store) })
	t.Run("삭제_표시의_접근", func(t *testing.T) { testTombstoneHidden(t, store) })
	for _, typ := range []string{"Repo", "BotRun", "Commit"} {
		t.Run("저장_전_삭제_"+typ, func(t *testing.T) { testUnstored(t, store, typ) })
		t.Run("겹친_삭제_"+typ, func(t *testing.T) { testOverlapDelete(t, store, typ) })
		t.Run("쓰기_순서_"+typ, func(t *testing.T) { testOrder(t, store, typ) })
		t.Run("겹친_쓰기_"+typ, func(t *testing.T) { testOverlap(t, store, typ) })
	}
	t.Run("지난_달의_행", func(t *testing.T) { testOldMonth(t, store) })
	t.Run("링크", func(t *testing.T) { testLinks(t, store) })
	t.Run("거부", func(t *testing.T) { testRefused(t, store) })
	t.Run("거부된_값", func(t *testing.T) { testRefusedValue(t) })

	admin := deployInbox(t)
	inbox := NewInbox(connect(t, inboxRole, inboxDB))
	t.Run("inbox_읽기", func(t *testing.T) { testRead(t, admin, inbox) })
	t.Run("늦게_커밋된_이벤트", func(t *testing.T) { testLateCommit(t, admin, inbox) })
	t.Run("커서", func(t *testing.T) { testCursor(t, admin, inbox) })
	t.Run("워크플로", func(t *testing.T) { testRun(t, admin, inbox, store) })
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

func must(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// deployInbox는 bot-runtime의 마이그레이션을 적용한 DB와, 그 문서가 소비자에게 정한 권한만 가진 역할을 만듦.
func deployInbox(t *testing.T) *pgxpool.Pool {
	t.Helper()
	server := connect(t, "", "postgres")
	must(t, server, "CREATE DATABASE "+inboxDB)
	must(t, server, "CREATE ROLE "+inboxRole+" LOGIN PASSWORD '"+pgtest.Password+"'")
	t.Cleanup(func() {
		ctx := context.Background()
		_, dropDB := server.Exec(ctx, "DROP DATABASE "+inboxDB+" WITH (FORCE)")
		_, dropRole := server.Exec(ctx, "DROP ROLE "+inboxRole)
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
		must(t, admin, string(sql))
	}
	must(t, admin, "SELECT inbox_add_partition((now() AT TIME ZONE 'UTC')::date + d) FROM generate_series(0, 1) d")
	must(t, admin, "GRANT SELECT ON inbox, inbox_cursor TO "+inboxRole)
	must(t, admin, "GRANT UPDATE (last_id) ON inbox_cursor TO "+inboxRole)
	return admin
}

type execer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// receive는 관문처럼 이벤트 하나를 넣고 id를 돌려줌.
func receive(t *testing.T, db execer, source, typ, body string) (id int64) {
	t.Helper()
	err := db.QueryRow(t.Context(), `WITH gate AS MATERIALIZED (`+inboxBarrier+`)
		INSERT INTO inbox (received_at, state, source, dedupe_key, tenant, type, body_role, body_origin, body)
		SELECT now(), CASE WHEN $3 = '' THEN 'rejected_body' ELSE 'stored' END, $1, gen_random_uuid(), 'acme', $2, 'data', $1 || '_webhook', nullif($3, '')::jsonb
		  FROM gate RETURNING id`, source, typ, body).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

var (
	v1 = time.Date(2026, 12, 23, 9, 0, 0, 0, time.FixedZone("KST", 9*3600))
	v2 = v1.Add(time.Nanosecond) // 자릿수가 달라지는 글로 비교하면 v1보다 작음
)

func repo(version time.Time, name string) Snapshot {
	return Snapshot{System: "github", Version: version, Markings: []string{}, Properties: map[string]any{"full_name": name}}
}

func write(t *testing.T, s *Store, ref Ref, observed time.Time, snap Snapshot, want Result) {
	t.Helper()
	got, err := s.Write(t.Context(), "github", ref, observed, snap)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("쓰기의 결과 %s, 기대값 %s", got, want)
	}
}

func now(t *testing.T, s *Store) time.Time {
	t.Helper()
	at, err := s.Now(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return at
}

// query는 superuser로 읽은 첫 열을 돌려줌.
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

func wantRepo(t *testing.T, ref Ref, want string) {
	t.Helper()
	got := query(t, "SELECT concat_ws(' ', full_name, CASE WHEN deleted_at IS NOT NULL THEN 'deleted' END) FROM obj_repo WHERE id = $1", ref.ID)
	if !slices.Equal(got, []string{want}) {
		t.Errorf("저장된 객체 %q, 기대값 %q", got, want)
	}
}

func histories(t *testing.T, table, key, id string) string {
	t.Helper()
	return query(t, fmt.Sprintf("SELECT count(*)::text FROM %s_history WHERE state->>'%s' = $1", table, key), id)[0]
}

// 작은 버전은 나중에 읽었어도 쓰지 않음.
func testVersion(t *testing.T, s *Store) {
	ref := Ref{"Repo", "repo:version"}
	write(t, s, ref, now(t, s), repo(v1, "old"), Changed)
	write(t, s, ref, now(t, s), repo(v2, "new"), Changed)
	write(t, s, ref, now(t, s), repo(v1, "late"), Skipped)
	wantRepo(t, ref, "new")
	if n := histories(t, "obj_repo", "id", ref.ID); n != "1" {
		t.Errorf("이력 %s개", n)
	}
	// v2는 KST임. 시간대를 맞추지 않고 글로 저장하면 1초 뒤의 UTC 버전이 더 옛것이 됨
	write(t, s, ref, now(t, s), repo(v2.Add(time.Second).UTC(), "utc"), Changed)
	wantRepo(t, ref, "utc")
}

// 버전이 같으면 나중에 읽은 상태가 남음. 출처가 버전을 올리지 않는 변경과 새 속성의 백필이 이 경로로 들어옴.
func testObserved(t *testing.T, s *Store) {
	ref := Ref{"Repo", "repo:observed"}
	first, second, third := now(t, s), now(t, s), now(t, s)
	write(t, s, ref, second, repo(v1, "second"), Changed)
	write(t, s, ref, first, repo(v1, "first"), Skipped)
	write(t, s, ref, third, repo(v1, "third"), Changed)
	wantRepo(t, ref, "third")
	// 먼저 시작한 읽기라도 버전이 크면 새 상태임. observed_at은 뒤로 가지 않음
	write(t, s, ref, first, repo(v2, "newer"), Changed)
	write(t, s, ref, second, repo(v2, "between"), Skipped)
	wantRepo(t, ref, "newer")
	// 출처가 응답하는 사이 다른 쓰기가 끝남. 읽은 시각은 부르기 전에 정해지므로 늦은 응답이 짐
	src := newFake("github", "Repo")
	src.set(ref.ID, func() (Snapshot, error) {
		write(t, s, ref, now(t, s), repo(v2, "during"), Changed)
		return repo(v2, "slow"), nil
	})
	if got, err := s.Sync(t.Context(), src, ref); err != nil || got != Skipped {
		t.Errorf("늦은 응답의 결과 %s, %v", got, err)
	}
	wantRepo(t, ref, "during")
}

func testIdempotent(t *testing.T, s *Store) {
	ref := Ref{"Repo", "repo:twice"}
	snap := repo(v1, "a")
	snap.Links = []LinkSet{{Link: "path_owned_by", Ends: []LinkEnd{{"team:1", map[string]any{"pattern": []string{"/api"}}}}}}
	write(t, s, ref, now(t, s), snap, Changed)
	const state = `SELECT (to_jsonb(r) - 'observed_at')::text || (to_jsonb(l) - 'observed_at')::text
		FROM obj_repo r JOIN link_path_owned_by l ON l.from_id = r.id WHERE r.id = $1`
	before := query(t, state, ref.ID)
	write(t, s, ref, now(t, s), snap, Same)
	if after := query(t, state, ref.ID); len(before) != 1 || !slices.Equal(before, after) {
		t.Errorf("한 번 쓴 뒤 %s\n두 번 쓴 뒤 %s", before, after)
	}
	if o, l := histories(t, "obj_repo", "id", ref.ID), histories(t, "link_path_owned_by", "from_id", ref.ID); o != "0" || l != "0" {
		t.Errorf("이력이 객체 %s개, 링크 %s개 생김", o, l)
	}
}

// 순서와 관계없이 가장 큰 버전과 그 링크가 남음.
func testConcurrent(t *testing.T, s *Store) {
	ref := Ref{"Repo", "repo:race"}
	at := now(t, s)
	var writes sync.WaitGroup
	for i := range 20 {
		writes.Go(func() {
			snap := repo(v1.Add(time.Duration(i)*time.Second), fmt.Sprint(i))
			snap.Links = []LinkSet{{Link: "repo_owned_by", Ends: []LinkEnd{{ID: fmt.Sprintf("team:%d", i)}}}}
			if _, err := s.Write(t.Context(), "github", ref, at, snap); err != nil {
				t.Error(err)
			}
		})
	}
	writes.Wait()
	wantRepo(t, ref, "19")
	if got := query(t, "SELECT to_id FROM link_repo_owned_by WHERE from_id = $1", ref.ID); !slices.Equal(got, []string{"team:19"}) {
		t.Errorf("링크 %v", got)
	}
}

func testDelete(t *testing.T, s *Store) {
	ref := Ref{"Repo", "repo:gone"}
	remove := func(observed time.Time, want Result) {
		t.Helper()
		if got, err := s.Delete(t.Context(), "github", ref, observed); err != nil || got != want {
			t.Errorf("지우기의 결과 %s, %v, 기대값 %s", got, err, want)
		}
	}
	remove(now(t, s), Skipped) // 없는 객체
	before := now(t, s)
	write(t, s, ref, now(t, s), repo(v1, "a"), Changed)
	remove(before, Skipped) // 살아 있는 것을 본 뒤에 도착한 옛 응답
	wantRepo(t, ref, "a")
	reading := now(t, s)
	remove(now(t, s), Changed)
	deleted := query(t, "SELECT deleted_at::text FROM obj_repo WHERE id = $1", ref.ID)
	remove(now(t, s), Same)
	if again := query(t, "SELECT deleted_at::text FROM obj_repo WHERE id = $1", ref.ID); !slices.Equal(deleted, again) {
		t.Errorf("지운 시각이 %s에서 %s로 바뀜", deleted, again)
	}
	write(t, s, ref, reading, repo(v2, "zombie"), Skipped) // 지우기 전에 시작한 읽기
	wantRepo(t, ref, "a deleted")
	write(t, s, ref, now(t, s), repo(v1, "a"), Changed) // 다시 보이게 된 객체
	wantRepo(t, ref, "a")
}

// 저장된 적 없는 객체가 지워졌으면 그 전에 읽은 응답은 버전과 상관없이 새 객체를 만들지 못함.
func testUnstored(t *testing.T, s *Store, typ string) {
	ref, source := Ref{typ, "unstored:" + typ}, owners[typ]
	src := newFake(source, typ)
	src.set(ref.ID, func() (Snapshot, error) {
		// 먼저 읽은 쪽이 응답을 기다리는 사이 다른 활동이 읽고 지움을 마침
		gone := newFake(source, typ)
		if got, err := s.Sync(t.Context(), gone, ref); err != nil || got != Skipped {
			t.Errorf("저장 전 삭제의 결과 %s, %v", got, err)
		}
		return object(v2, "zombie"), nil
	})
	if got, err := s.Sync(t.Context(), src, ref); err != nil || got != Skipped {
		t.Errorf("늦은 응답의 결과 %s, %v", got, err)
	}
	wantObject(t, ref, source+" deleted")

	if got, err := s.Write(t.Context(), source, ref, now(t, s), object(v1, "born")); err != nil || got != Changed { // 나중에 생기거나 보이게 된 객체
		t.Errorf("지운 뒤에 읽은 쓰기의 결과 %s, %v", got, err)
	}
	wantObject(t, ref, "born")
}

// 지운 뒤에도 없다고 다시 확인했으면 그 확인보다 먼저 읽은 응답으로 되살아나지 않음.
func testGoneAgain(t *testing.T, s *Store) {
	for _, stored := range []bool{true, false} {
		ref := Ref{"Repo", fmt.Sprintf("repo:gone-again-%t", stored)}
		if stored {
			write(t, s, ref, now(t, s), repo(v1, "a"), Changed)
		}
		remove := func() {
			t.Helper()
			if _, err := s.Delete(t.Context(), "github", ref, now(t, s)); err != nil {
				t.Fatal(err)
			}
		}
		remove()
		between := now(t, s)
		remove()
		write(t, s, ref, between, repo(v2, "zombie"), Skipped)
		write(t, s, ref, now(t, s), repo(v2, "back"), Changed)
		wantRepo(t, ref, "back")
	}
}

// 저장 전 삭제의 표시는 행이 없을 때처럼 API와 분석 역할에 보이지 않음.
func testTombstoneHidden(t *testing.T, s *Store) {
	ref, shown := Ref{"Deploy", "deploy:hidden"}, Ref{"Deploy", "deploy:shown"}
	if _, err := s.Delete(t.Context(), "deploy", ref, now(t, s)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Write(t.Context(), "deploy", shown, now(t, s), object(v1, "deploy")); err != nil {
		t.Fatal(err)
	}
	wantObject(t, ref, "deploy deleted")
	for _, role := range []string{"ontology_api", "ontology_analyst"} {
		err := pgx.BeginFunc(t.Context(), connect(t, role, pgtest.Database), func(tx pgx.Tx) error {
			// 역할에서 오는 표지를 모두 가진 주체
			if _, err := tx.Exec(t.Context(), "SELECT set_config('ontology.subject', 'svc:reconcile-ops', true), set_config('ontology.role_markings', 'security,data:customer,pii', true)"); err != nil {
				return err
			}
			rows, err := tx.Query(t.Context(), "SELECT id FROM obj_deploy WHERE id = ANY ($1)", []string{ref.ID, shown.ID})
			if err != nil {
				return err
			}
			got, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err == nil && !slices.Equal(got, []string{shown.ID}) {
				t.Errorf("%s에 보이는 객체 %v, 기대값 %s", role, got, shown.ID)
			}
			return err
		})
		if err != nil {
			t.Error(err)
		}
	}
}

// 저장 전 삭제와 첫 쓰기가 겹쳐도 먼저 커밋한 쪽과 비교해 나중에 읽은 쪽이 남음.
func testOverlapDelete(t *testing.T, s *Store, typ string) {
	admin, source := connect(t, "", pgtest.Database), owners[typ]
	for _, test := range []struct {
		name   string
		later  bool // 넣는 쪽보다 나중에 없음을 확인함
		result Result
		value  string
	}{
		{"gone-later", true, Changed, "theirs deleted"},
		{"gone-earlier", false, Skipped, "theirs"},
	} {
		ref := Ref{typ, test.name + ":" + typ}
		observed := now(t, s)
		at := observed.Add(time.Second)
		if test.later {
			at = observed.Add(-time.Second)
		}
		tx, err := admin.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		if _, err := tx.Exec(t.Context(), "INSERT INTO "+objectTable(ref)+" (id, source_system, source_version, observed_at, markings) VALUES ($1, 'theirs', $2, $3, '{}')",
			ref.ID, v1.UTC().Format(versionFormat), at); err != nil {
			t.Fatal(err)
		}
		done := make(chan outcome, 1)
		go func() {
			result, err := s.Delete(t.Context(), source, ref, observed)
			done <- outcome{result, err}
		}()
		waitLocked(t, done)
		if err := tx.Commit(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := <-done; got.err != nil || got.result != test.result {
			t.Errorf("%s: 결과 %s, %v, 기대값 %s", test.name, got.result, got.err, test.result)
		}
		wantObject(t, ref, test.value)
	}
}

// owners는 유형을 쓰는 수집기.
var owners = map[string]string{"Repo": "github", "BotRun": "botrun", "Commit": "github"}

// object는 어느 유형에나 쓸 수 있게 값을 source_system에 담음.
func object(version time.Time, value string) Snapshot {
	return Snapshot{System: value, Version: version, Markings: []string{}}
}

func wantObject(t *testing.T, ref Ref, want string) {
	t.Helper()
	got := query(t, "SELECT concat_ws(' ', source_system, CASE WHEN deleted_at IS NOT NULL THEN 'deleted' END) FROM "+objectTable(ref)+" WHERE id = $1", ref.ID)
	if !slices.Equal(got, []string{want}) {
		t.Errorf("저장된 객체 %q, 기대값 %q", got, want)
	}
}

// 월 파티션인 유형도 다른 유형과 같은 규칙으로 쓰고, 쓰기가 몰려도 행은 하나임.
func testOrder(t *testing.T, s *Store, typ string) {
	ref, source := Ref{typ, "order:" + typ}, owners[typ]
	put := func(observed time.Time, snap Snapshot, want Result) {
		t.Helper()
		if got, err := s.Write(t.Context(), source, ref, observed, snap); err != nil || got != want {
			t.Errorf("쓰기의 결과 %s, %v, 기대값 %s", got, err, want)
		}
	}
	first := now(t, s)
	put(now(t, s), object(v2, "new"), Changed)
	put(now(t, s), object(v2, "new"), Same)
	put(now(t, s), object(v1, "late"), Skipped)
	put(first, object(v2, "slow"), Skipped)
	wantObject(t, ref, "new")
	if n := histories(t, "obj_"+defs.TableName(typ), "id", ref.ID); n != "0" {
		t.Errorf("이력 %s개", n)
	}

	reading := now(t, s)
	if got, err := s.Delete(t.Context(), source, ref, now(t, s)); err != nil || got != Changed {
		t.Errorf("지우기의 결과 %s, %v", got, err)
	}
	put(reading, object(v2.Add(time.Hour), "zombie"), Skipped)
	wantObject(t, ref, "new deleted")
	put(now(t, s), object(v2, "again"), Changed)
	wantObject(t, ref, "again")

	race, at := Ref{typ, "race:" + typ}, now(t, s)
	var writes sync.WaitGroup
	for i := range 20 {
		writes.Go(func() {
			if _, err := s.Write(t.Context(), source, race, at, object(v1.Add(time.Duration(i)*time.Second), fmt.Sprint(i))); err != nil {
				t.Error(err)
			}
		})
	}
	writes.Wait()
	wantObject(t, race, "19")
}

type outcome struct {
	result Result
	err    error
}

// waitLocked는 수집기의 문장 하나가 앞 트랜잭션의 커밋을 기다릴 때까지 기다림. 기다리지 않고 끝나면 실패함.
func waitLocked(t *testing.T, done <-chan outcome) {
	t.Helper()
	eventually(t, "앞 쓰기의 커밋을 기다리기", func() bool {
		select {
		case got := <-done:
			t.Fatalf("앞 쓰기의 커밋을 기다리지 않고 끝남: %s, %v", got.result, got.err)
		default:
		}
		return len(query(t, "SELECT pid::text FROM pg_stat_activity WHERE usename = 'ontology_sync' AND wait_event_type = 'Lock'")) == 1
	})
}

// 다른 트랜잭션이 같은 객체를 넣거나 지우는 중이면 끝나기를 기다렸다가 그 결과와 비교함.
func testOverlap(t *testing.T, s *Store, typ string) {
	admin := connect(t, "", pgtest.Database)
	for _, test := range []struct {
		name    string
		version time.Time
		purge   bool // 넣는 대신 있던 행을 지움
		commit  bool
		result  Result
		value   string
	}{
		{"newer", v2, false, true, Changed, "mine"},
		{"older", v1.Add(-time.Second), false, true, Skipped, "theirs"},
		{"rollback", v1.Add(-time.Second), false, false, Changed, "mine"},
		{"purged", v1.Add(-time.Second), true, true, Changed, "mine"},
	} {
		ref := Ref{typ, test.name + ":" + typ}
		tx, err := admin.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		insert := "INSERT INTO " + objectTable(ref) + " (id, source_system, source_version, observed_at, markings) VALUES ($1, 'theirs', $2, now(), '{}')"
		if version := v1.UTC().Format(versionFormat); test.purge {
			must(t, admin, insert, ref.ID, version)
			_, err = tx.Exec(t.Context(), "DELETE FROM "+objectTable(ref)+" WHERE id = $1", ref.ID)
		} else {
			_, err = tx.Exec(t.Context(), insert, ref.ID, version)
		}
		if err != nil {
			t.Fatal(err)
		}
		done, at := make(chan outcome, 1), now(t, s)
		go func() {
			result, err := s.Write(t.Context(), owners[typ], ref, at, object(test.version, "mine"))
			done <- outcome{result, err}
		}()
		waitLocked(t, done)
		end := tx.Rollback
		if test.commit {
			end = tx.Commit
		}
		if err := end(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := <-done; got.err != nil || got.result != test.result {
			t.Errorf("%s: 결과 %s, %v, 기대값 %s", test.name, got.result, got.err, test.result)
		}
		wantObject(t, ref, test.value)
	}
}

// 처음 저장한 달이 지난 객체도 새로 넣지 않고 그 행을 고침.
func testOldMonth(t *testing.T, s *Store) {
	ref := Ref{"Commit", "commit:old"}
	must(t, connect(t, "", pgtest.Database), `INSERT INTO obj_commit (id, source_system, source_version, observed_at, markings, recorded_at)
		VALUES ($1, 'old', $2, now(), '{}', now() - interval '3 months')`, ref.ID, v1.UTC().Format(versionFormat))
	write(t, s, ref, now(t, s), object(v2, "new"), Changed)
	wantObject(t, ref, "new")
	if got := query(t, "SELECT (recorded_at < now() - interval '2 months')::text FROM obj_commit WHERE id = $1", ref.ID); !slices.Equal(got, []string{"true"}) {
		t.Errorf("처음 저장한 시각이 그대로인지: %v", got)
	}
}

func testLinks(t *testing.T, s *Store) {
	ref := Ref{"PullRequest", "pr:1"}
	pr := func(version time.Time, author string, links ...LinkEnd) Snapshot {
		return Snapshot{System: "github", Version: version, Markings: []string{"repo:1"}, Links: []LinkSet{
			{Link: "authored", Incoming: true, Ends: []LinkEnd{{ID: author}}},
			{Link: "pr_fixes", Ends: links},
		}}
	}
	links := func(want ...string) {
		t.Helper()
		got := query(t, `SELECT from_id || '>' || to_id FROM (SELECT from_id, to_id FROM link_authored UNION ALL SELECT from_id, to_id FROM link_pr_fixes) l
			WHERE 'pr:1' IN (from_id, to_id) ORDER BY 1`)
		if !slices.Equal(got, want) {
			t.Errorf("링크 %v, 기대값 %v", got, want)
		}
	}
	write(t, s, Ref{"PullRequest", "pr:2"}, now(t, s), pr(v1, "person:1"), Changed)
	write(t, s, ref, now(t, s), pr(v1, "person:1", LinkEnd{ID: "issue:1"}, LinkEnd{ID: "issue:2"}), Changed)
	links("person:1>pr:1", "pr:1>issue:1", "pr:1>issue:2")
	write(t, s, ref, now(t, s), pr(v2, "person:2", LinkEnd{ID: "issue:2"}, LinkEnd{ID: "issue:3"}), Changed)
	links("person:2>pr:1", "pr:1>issue:2", "pr:1>issue:3")
	if n := histories(t, "link_pr_fixes", "to_id", "issue:2"); n != "0" {
		t.Errorf("그대로인 링크의 이력 %s개", n)
	}
	write(t, s, ref, now(t, s), pr(v1, "person:3"), Skipped)
	links("person:2>pr:1", "pr:1>issue:2", "pr:1>issue:3")
	// 객체는 같고 링크만 바뀜
	write(t, s, ref, now(t, s), pr(v2, "person:2"), Changed)
	links("person:2>pr:1")
	if got := query(t, "SELECT to_id FROM link_authored WHERE from_id = 'person:1'"); !slices.Equal(got, []string{"pr:2"}) {
		t.Errorf("다른 PR의 링크 %v", got)
	}
}

func testRefused(t *testing.T, s *Store) {
	ref := Ref{"Repo", "repo:refused"}
	noMarkings := repo(v1, "a")
	noMarkings.Markings = nil
	badLink := repo(v1, "a")
	badLink.Links = []LinkSet{{Link: "path_owned_by", Ends: []LinkEnd{{ID: "team:\x00"}}}}
	// 압축되지 않아 인덱스 상한을 넘는 ID(SQLSTATE 54000)
	long := "team:비밀"
	for i := range 200 {
		long += fmt.Sprintf("%x", sha256.Sum256([]byte{byte(i)}))
	}
	longLink := repo(v1, "a")
	longLink.Links = []LinkSet{{Link: "path_owned_by", Ends: []LinkEnd{{ID: long}}}}
	for name, snap := range map[string]Snapshot{
		"표지 없음":      noMarkings,
		"버전 없음":      repo(time.Time{}, "a"),
		"저장할 수 없는 글": repo(v1, "비밀\x00값"),
		"링크의 값":      badLink,
		"인덱스에 긴 링크":  longLink,
	} {
		_, err := s.Write(t.Context(), "github", ref, now(t, s), snap)
		if !errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), "비밀") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := query(t, "SELECT id FROM obj_repo WHERE id = $1", ref.ID); len(got) > 0 {
		t.Error("링크를 쓰지 못했는데 객체가 남음")
	}
	// 다른 수집기의 표. 쓰는 쪽을 옮기는 배포 중에는 재시도로 풀리므로 ErrInvalid가 아님
	_, err := s.Write(t.Context(), "slack", ref, now(t, s), repo(v1, "a"))
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" || errors.Is(err, ErrInvalid) {
		t.Errorf("slack 수집기의 쓰기: %v", err)
	}
}

// 서버가 문구에 값을 적어도 Temporal 기록과 로그에 남는 오류에는 값이 없음.
func testRefusedValue(t *testing.T) {
	const secret = "비밀값"
	config := connect(t, "ontology_sync", pgtest.Database).Config()
	var server []*pgconn.PgError
	config.ConnConfig.OnPgError = func(_ *pgconn.PgConn, err *pgconn.PgError) bool {
		server = append(server, err)
		return true
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s := NewStore(pool)

	// NOT NULL이나 CHECK 위반의 Detail은 행 보안이 걸린 표에서 비어 있어 쓰지 못함
	for _, test := range []struct {
		name, source, typ, property string
		text                        func(*pgconn.PgError) string // 서버가 값을 적는 칸
	}{
		{"Message", "github", "Repo", "archived", func(e *pgconn.PgError) string { return e.Message }},
		{"Detail", "alert", "Alert", "reactions", func(e *pgconn.PgError) string { return e.Detail }},
	} {
		snap := object(v1, "a")
		snap.Properties = map[string]any{test.property: secret}
		server = nil
		_, err := s.Write(t.Context(), test.source, Ref{test.typ, "secret:" + test.typ}, now(t, s), snap)
		// 서버가 값을 적지 않으면 아래 단언은 아무것도 확인하지 못함
		if len(server) != 1 || server[0].Code != "22P02" || !strings.Contains(test.text(server[0]), secret) {
			t.Fatalf("%s: 서버의 오류에 값이 없음: %+v, %v", test.name, server, err)
		}
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "22P02") {
			t.Errorf("%s: SQLSTATE가 있는 ErrInvalid가 아님: %v", test.name, err)
		}
		for _, err := range []error{err, ActivityError(err)} {
			if strings.Contains(fmt.Sprint(err), secret) {
				t.Errorf("%s: 오류에 값이 있음: %v", test.name, err)
			}
		}
	}
}

func read(t *testing.T, inbox *Inbox, after int64, limit int, stopAt int64) (ids []int64, next int64) {
	t.Helper()
	next, err := inbox.Read(t.Context(), after, limit, func(e Event) bool {
		ids = append(ids, e.ID)
		return e.ID != stopAt
	})
	if err != nil {
		t.Fatal(err)
	}
	return ids, next
}

func testRead(t *testing.T, admin *pgxpool.Pool, inbox *Inbox) {
	a := receive(t, admin, "github", "push", `{"n": 1}`)
	rejected := receive(t, admin, "github", "push", "")
	b := receive(t, admin, "jira", "jira:issue_updated", `{}`)
	c := receive(t, admin, "slack", "message.im", `{}`)
	for _, test := range []struct {
		after  int64
		limit  int
		stopAt int64
		ids    []int64
		next   int64
	}{
		{0, 10, 0, []int64{a, b, c}, c},
		{0, 2, 0, []int64{a}, rejected},
		{a, 1, 0, nil, rejected},
		{0, 10, b, []int64{a, b}, b},
		{c, 10, 0, nil, c},
	} {
		if ids, next := read(t, inbox, test.after, test.limit, test.stopAt); !slices.Equal(ids, test.ids) || next != test.next {
			t.Errorf("%+v: %v, %d", test, ids, next)
		}
	}
	var got Event
	if _, err := inbox.Read(t.Context(), 0, 1, func(e Event) bool { got = e; return true }); err != nil {
		t.Fatal(err)
	}
	if want := (Event{a, "github", "acme", "push", json.RawMessage(`{"n": 1}`)}); !reflect.DeepEqual(got, want) {
		t.Errorf("이벤트 %+v, 기대값 %+v", got, want)
	}
}

// id를 먼저 받은 넣기가 커밋하기 전에는 뒤의 id로 넘어가지 않음.
func testLateCommit(t *testing.T, admin *pgxpool.Pool, inbox *Inbox) {
	_, last := read(t, inbox, 0, 1000, 0)
	tx, err := admin.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	late := receive(t, tx, "github", "push", `{}`)
	early := receive(t, admin, "github", "push", `{}`)
	next, err := inbox.Read(t.Context(), last, 10, func(Event) bool { t.Error("커밋을 기다리지 않고 읽음"); return true })
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55P03" || next != last {
		t.Errorf("자리 %d, 오류 %v", next, err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if ids, _ := read(t, inbox, last, 10, 0); !slices.Equal(ids, []int64{late, early}) {
		t.Errorf("읽은 이벤트 %v, 기대값 %v", ids, []int64{late, early})
	}
}

func testCursor(t *testing.T, admin *pgxpool.Pool, inbox *Inbox) {
	for _, step := range [][2]int64{{2, 2}, {1, 2}, {2, 2}, {3, 3}} {
		if err := inbox.Advance(t.Context(), step[0]); err != nil {
			t.Fatal(err)
		}
		if got, err := inbox.Cursor(t.Context()); err != nil || got != step[1] {
			t.Errorf("%d로 옮긴 뒤 커서 %d, %v, 기대값 %d", step[0], got, err, step[1])
		}
	}
	var others int64
	if err := admin.QueryRow(t.Context(), "SELECT sum(last_id)::bigint FROM inbox_cursor WHERE consumer <> 'ontology'").Scan(&others); err != nil || others != 0 {
		t.Errorf("다른 소비자의 커서 합 %d, %v", others, err)
	}
}

// fakeSource는 출처의 지금 상태를 들고 있는 수집기.
type fakeSource struct {
	name  string
	kind  string
	mu    sync.Mutex
	state map[string]func() (Snapshot, error)
	reads map[string]int
}

func newFake(name, kind string) *fakeSource {
	return &fakeSource{name: name, kind: kind, state: map[string]func() (Snapshot, error){}, reads: map[string]int{}}
}

func (f *fakeSource) Name() string { return f.name }

func (f *fakeSource) Refs(e Event) ([]Ref, error) {
	if e.Source != f.name {
		return nil, nil
	}
	var body struct{ IDs []string }
	if err := json.Unmarshal(e.Body, &body); err != nil {
		return nil, err
	}
	var refs []Ref
	for _, id := range body.IDs {
		refs = append(refs, Ref{f.kind, id})
	}
	return refs, nil
}

func (f *fakeSource) Fetch(_ context.Context, ref Ref) (Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads[ref.ID]++
	if get := f.state[ref.ID]; get != nil {
		return get()
	}
	return Snapshot{}, ErrGone
}

func (f *fakeSource) set(id string, get func() (Snapshot, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state[id] = get
}

func (f *fakeSource) count(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads[id]
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 1200 {
		if ok() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("120초 안에 되지 않음: %s", what)
}

// 실제 Temporal 서버에서 이벤트가 객체가 되기까지. 이벤트 본문의 값은 어디에도 쓰이지 않아야 함.
func testRun(t *testing.T, admin *pgxpool.Pool, inbox *Inbox, store *Store) {
	server, err := testsuite.StartDevServer(t.Context(), testsuite.DevServerOptions{
		CachedDownload: testsuite.CachedDownload{Version: temporalCLI},
		ClientOptions:  &client.Options{},
		LogLevel:       "error",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.Stop(); err != nil {
			t.Error(err)
		}
	})
	_, last := read(t, inbox, 0, 1000, 0)
	if err := inbox.Advance(t.Context(), last); err != nil {
		t.Fatal(err)
	}
	fixed := func(snap Snapshot) func() (Snapshot, error) { return func() (Snapshot, error) { return snap, nil } }
	github, jira := newFake("github", "Repo"), newFake("issue", "Issue")
	github.set("repo:run", fixed(repo(v2, "출처의 이름")))
	github.set("repo:invalid", fixed(repo(v1, "\x00")))
	limited := false
	github.set("repo:limited", func() (Snapshot, error) { // 한 번 거절된 뒤 성공
		if limited {
			return repo(v1, "limited"), nil
		}
		limited = true
		return Snapshot{}, &RetryAfterError{100 * time.Millisecond, errors.New("요청이 많음")}
	})
	down := func() (Snapshot, error) { return Snapshot{}, errors.New("503") }
	github.set("repo:down", down)

	run := func() (stop func()) {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- Run(ctx, server.Client(), inbox, store, []Source{github, jira}) }()
		return func() {
			t.Helper()
			cancel()
			if err := <-done; err != nil {
				t.Errorf("Run: %v", err)
			}
		}
	}
	names := func() string {
		return strings.Join(query(t, "SELECT full_name FROM obj_repo WHERE id LIKE 'repo:%' AND id = ANY ('{repo:run,repo:limited,repo:down}') ORDER BY id"), ",")
	}

	stop := run()
	receive(t, admin, "github", "repository.renamed", `{"ids": ["repo:run"], "full_name": "본문의 이름", "updated_at": "2099-01-01T00:00:00Z"}`)
	receive(t, admin, "github", "ping", `{"ids": 1}`) // 읽지 못하는 이벤트
	receive(t, admin, "github", "push", `{"ids": ["repo:invalid", "repo:limited"]}`)
	eventually(t, "출처의 값으로 쓰기", func() bool { return names() == "limited,출처의 이름" })
	const row = "SELECT (to_jsonb(r) - 'observed_at')::text FROM obj_repo r WHERE id = 'repo:run'"
	first, reads := query(t, row), github.count("repo:run")
	receive(t, admin, "github", "repository.renamed", `{"ids": ["repo:run"], "full_name": "본문의 이름", "updated_at": "2099-01-01T00:00:00Z"}`)
	eventually(t, "같은 이벤트의 두 번째 처리", func() bool { return github.count("repo:run") > reads })

	stuck := receive(t, admin, "github", "push", `{"ids": ["repo:down"]}`)
	receive(t, admin, "github", "repository.deleted", `{"ids": ["repo:limited"]}`)
	github.set("repo:limited", func() (Snapshot, error) { return Snapshot{}, ErrGone })
	eventually(t, "막힌 객체 뒤의 삭제", func() bool {
		return len(query(t, "SELECT id FROM obj_repo WHERE id = 'repo:limited' AND deleted_at IS NOT NULL")) == 1
	})
	cursor := func() int64 {
		at, err := inbox.Cursor(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	eventually(t, "막힌 이벤트 바로 앞까지 커서 옮기기", func() bool { return cursor() == stuck-1 })
	stop()

	// 멈춘 동안 온 이벤트와 막혔던 객체를 다시 띄운 프로세스가 처리함
	end := receive(t, admin, "slack", "message.im", `{"text": "관계없음"}`)
	github.set("repo:down", fixed(repo(v1, "up")))
	defer run()()
	eventually(t, "다시 띄운 뒤 막혔던 객체 쓰기", func() bool { return names() == "up,limited,출처의 이름" })
	eventually(t, "마지막 이벤트까지 커서 옮기기", func() bool { return cursor() == end })
	if again := query(t, row); !slices.Equal(first, again) {
		t.Errorf("같은 이벤트를 두 번 처리한 뒤 %s\n앞의 상태 %s", again, first)
	}
	if got := query(t, "SELECT id FROM obj_repo WHERE id = 'repo:invalid'"); len(got) > 0 {
		t.Error("거부된 객체가 있음")
	}
	if n := github.count("repo:invalid"); n != 1 {
		t.Errorf("다시 읽어도 같은 객체를 %d번 읽음", n)
	}
}
