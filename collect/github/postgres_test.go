//go:build integration

package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	temporal "go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"

	"ontology/collect/core"
	"ontology/internal/pgtest"
)

const (
	botRuntime  = "github.com/bot-loop/bot-runtime@a54a706a0e689c3e58c905ac29c8482e11c0556f" // inbox의 마이그레이션. collect/core와 같은 커밋
	temporalCLI = "v1.11.0"
	inboxDB     = "ontology_inbox_test"
)

func TestPostgres(t *testing.T) {
	pgtest.Deploy(t)
	admin := connect(t, "", pgtest.Database)
	sync := connect(t, "ontology_sync", pgtest.Database)
	t.Run("사람_찾기", func(t *testing.T) { testPerson(t, admin, sync) })
	t.Run("놓친_이벤트", func(t *testing.T) { testMissed(t, admin, sync) })
	t.Run("반영_지연", func(t *testing.T) { testFreshness(t, admin, sync) })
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

func query[T any](t *testing.T, pool *pgxpool.Pool, sql string, args ...any) []T {
	t.Helper()
	rows, err := pool.Query(t.Context(), sql, args...)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[T])
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return got
}

func testPerson(t *testing.T, admin, sync *pgxpool.Pool) {
	must(t, admin, `INSERT INTO obj_person (id, source_system, source_version, observed_at, markings, github_login, deleted_at) VALUES
		('person:1', 'idp', '1', now(), '{}', 'Octocat', NULL), ('person:2', 'idp', '1', now(), '{}', 'twin', NULL),
		('person:3', 'idp', '1', now(), '{}', 'twin', NULL), ('person:4', 'idp', '1', now(), '{}', 'left', now())`)
	find := PersonByLogin(sync)
	for login, want := range map[string]string{"octocat": "person:1", "twin": "", "left": "", "nobody": ""} {
		if got, err := find(t.Context(), login); err != nil || got != want {
			t.Errorf("%s: %q, %v. 기대값 %q", login, got, err, want)
		}
	}
	pgtest.Denied(t, "ontology_sync", "BEGIN; SET LOCAL ROLE ontology_sync_github; SELECT github_login FROM obj_person")
	pgtest.Denied(t, "ontology_sync", "BEGIN; SET LOCAL ROLE ontology_sync_issue; SELECT person_by_github_login('octocat')")
}

// 웹훅이 하나도 오지 않은 객체를 목록에서 찾아 씀.
func testMissed(t *testing.T, admin, sync *pgxpool.Pool) {
	fake := &fakeGitHub{answer: answer}
	s := newSource(t, fake)
	store := core.NewStore(sync)
	for typ, table := range map[string]string{"Repo": "obj_repo", "PullRequest": "obj_pull_request", "Commit": "obj_commit", "CheckRun": "obj_check_run"} {
		var ids []string
		err := s.List(t.Context(), typ, time.Now().Add(-time.Hour), func(ref core.Ref) error {
			ids = append(ids, ref.ID)
			_, err := store.Sync(t.Context(), s, ref)
			return err
		})
		if err != nil || len(ids) == 0 {
			t.Fatalf("%s: %v, %v", typ, ids, err)
		}
		slices.Sort(ids)
		if got := query[string](t, admin, "SELECT id FROM "+table+` ORDER BY id COLLATE "C"`); !slices.Equal(got, ids) {
			t.Errorf("%s: 저장된 객체 %v, 목록 %v", typ, got, ids)
		}
	}
}

// answer는 요청의 종류에 맞는 녹화 응답.
func answer(c call) string {
	for _, a := range []struct{ part, file string }{
		{"...on CheckRun", "check"}, {"object(oid", "commit"}, {"pullRequest(", "pull"}, {"...on Repository", "repo"},
		{"/check-runs?", "list-checks"}, {"/commits?", "list-commits"}, {"/pulls?", "list-pulls"}, {"/installation/repositories", "list-repos"},
	} {
		if strings.Contains(c.Query+c.URL, a.part) {
			return recorded(a.file)
		}
	}
	return reply(404, "", `{}`)
}

// slowGitHub은 응답마다 200ms가 걸리고 100번째마다 속도 제한으로 거절함.
type slowGitHub struct {
	fakeGitHub
	seen, limited atomic.Int64
}

func (f *slowGitHub) RoundTrip(req *http.Request) (*http.Response, error) {
	time.Sleep(200 * time.Millisecond)
	if f.seen.Add(1)%100 == 0 {
		f.limited.Add(1)
		return response(req, reply(403, "Retry-After: 3\n", `{"message":"You have exceeded a secondary rate limit"}`))
	}
	return f.fakeGitHub.RoundTrip(req)
}

// 한꺼번에 받은 웹훅 320개가 inbox, Temporal, GitHub을 거쳐 객체로 저장되기까지의 시간. 목표는 p95 2분.
func testFreshness(t *testing.T, admin, sync *pgxpool.Pool) {
	inboxAdmin := deployInbox(t)
	server, err := testsuite.StartDevServer(t.Context(), testsuite.DevServerOptions{
		CachedDownload: testsuite.CachedDownload{Version: temporalCLI},
		ClientOptions:  &temporal.Options{},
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
	fake := &slowGitHub{fakeGitHub: fakeGitHub{answer: answer}}
	s := newSource(t, &fake.fakeGitHub)
	s.client.http.Transport = fake
	s.Person = PersonByLogin(sync)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- core.Run(ctx, server.Client(), core.NewInbox(inboxAdmin), core.NewStore(sync), []core.Source{s})
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run: %v", err)
		}
	}()

	const rounds = 80
	received := map[string]time.Time{} // 이벤트가 하나뿐인 객체의 ID → 받은 시각
	for i := 1; i <= rounds; i++ {
		change := strings.NewReplacer(`"number":74`, fmt.Sprintf(`"number":%d`, 1000+i), `"number": 74`, fmt.Sprintf(`"number": %d`, 1000+i),
			"aa1a6ac4fc166ef904f112e64784566df6a932fe", fmt.Sprintf("%040x", i), "CR_kwDOWcgrvs8AAAAk9P7__Q", fmt.Sprintf("CR_%d", i))
		for _, e := range recordedEvents(t) {
			event := core.Event{Source: "github", Type: e.Type, Body: json.RawMessage(change.Replace(string(e.Body)))}
			at := query[time.Time](t, inboxAdmin, `WITH gate AS MATERIALIZED (SELECT pg_advisory_xact_lock_shared(1768841839, 1))
				INSERT INTO inbox (received_at, state, source, dedupe_key, tenant, type, body_role, body_origin, body)
				SELECT clock_timestamp(), 'stored', 'github', gen_random_uuid(), 'bot-loop', $1, 'data', 'github_webhook', $2 FROM gate RETURNING received_at`, event.Type, event.Body)[0]
			refs, err := s.Refs(event)
			if err != nil {
				t.Fatal(err)
			}
			for _, ref := range refs {
				if ref.Type != "Repo" {
					received[ref.ID] = at
				}
			}
		}
	}
	if len(received) != 3*rounds {
		t.Fatalf("이벤트가 가리키는 객체 %d개", len(received))
	}

	const stored = `SELECT id, valid_from, title FROM (
		SELECT id, valid_from, title FROM obj_pull_request UNION ALL SELECT id, valid_from, message_title FROM obj_commit
		UNION ALL SELECT id, valid_from, name FROM obj_check_run) o WHERE id = ANY ($1)`
	var ids []string
	for id := range received {
		ids = append(ids, id)
	}
	deadline := time.Now().Add(4 * time.Minute) // 2분을 넘긴 값도 재려고 더 기다림
	for len(query[string](t, admin, "SELECT id FROM ("+stored+") o", ids)) < len(ids) {
		if time.Now().After(deadline) {
			t.Fatalf("4분 안에 %d개를 다 쓰지 못함", len(ids))
		}
		time.Sleep(200 * time.Millisecond)
	}
	rows, err := admin.Query(t.Context(), stored, ids)
	if err != nil {
		t.Fatal(err)
	}
	var delays []time.Duration
	var id, title string
	var at time.Time
	if _, err := pgx.ForEachRow(rows, []any{&id, &at, &title}, func() error {
		delays = append(delays, at.Sub(received[id]))
		if strings.Contains(title, "이벤트 본문의 값") {
			t.Errorf("%s에 이벤트 본문의 값이 쓰임: %q", id, title)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(delays)
	p95 := delays[len(delays)*95/100]
	t.Logf("객체 %d개, 거절 %d번, p50 %s, p95 %s, 최대 %s", len(delays), fake.limited.Load(), delays[len(delays)/2], p95, delays[len(delays)-1])
	if p95 > 2*time.Minute {
		t.Errorf("반영 지연 p95 %s", p95)
	}
	if fake.limited.Load() == 0 {
		t.Error("속도 제한을 한 번도 받지 않음")
	}
	if n := query[int64](t, admin, "SELECT count(*) FROM link_authored WHERE from_id = 'person:1' AND to_id = ANY ($1)", ids)[0]; n != 2*rounds {
		t.Errorf("쓴 사람의 링크 %d개, 기대값 %d", n, 2*rounds)
	}
}

// deployInbox는 bot-runtime의 마이그레이션을 적용한 DB. 소비자 역할의 권한은 collect/core의 테스트가 봄.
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
	pool := connect(t, "", inboxDB)
	for _, file := range files {
		sql, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		must(t, pool, string(sql))
	}
	must(t, pool, "SELECT inbox_add_partition((now() AT TIME ZONE 'UTC')::date + d) FROM generate_series(0, 1) d")
	return pool
}
