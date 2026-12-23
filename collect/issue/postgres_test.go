//go:build integration

package issue

import (
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"ontology/collect/core"
	"ontology/internal/pgtest"
)

// connect는 그 역할로 접속한 풀. user가 비면 PG* 환경 변수의 superuser임.
func connect(t *testing.T, user string) *pgxpool.Pool {
	t.Helper()
	c, err := pgxpool.ParseConfig("")
	if err != nil {
		t.Fatal(err)
	}
	c.ConnConfig.Database = pgtest.Database
	if user != "" {
		c.ConnConfig.User, c.ConnConfig.Password = user, pgtest.Password
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// world는 배포한 DB와 두 가짜 출처를 함께 둠.
type world struct {
	admin  *pgxpool.Pool
	gh     *fakeGitHub
	jira   *fakeJira
	source *Source
}

func (w *world) rows(t *testing.T, sql string, args ...any) []string {
	t.Helper()
	result, err := w.admin.Query(t.Context(), sql, args...)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(result, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func (w *world) reconcile(t *testing.T, want Report) {
	t.Helper()
	got, err := w.source.Reconcile(t.Context(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil || got != want {
		t.Errorf("재대조 %+v, %v, 기대값 %+v", got, err, want)
	}
}

func (w *world) fails(t *testing.T) {
	t.Helper()
	if _, err := w.source.Reconcile(t.Context(), slog.New(slog.NewTextHandler(io.Discard, nil))); err == nil {
		t.Error("출처가 실패했는데 재대조가 성공함")
	}
}

// live는 지우지 않은 이슈.
func (w *world) live(t *testing.T, want ...string) {
	t.Helper()
	if got := w.rows(t, "SELECT id FROM obj_issue WHERE deleted_at IS NULL ORDER BY id"); !slices.Equal(got, want) {
		t.Errorf("남은 이슈 %q, 기대값 %q", got, want)
	}
}

func (w *world) sync(t *testing.T, id string, want core.Result) {
	t.Helper()
	if got, err := core.NewStore(w.source.pool).Sync(t.Context(), w.source, refOf(id)); err != nil || got != want {
		t.Errorf("%s: %s, %v, 기대값 %s", id, got, err, want)
	}
}

func TestPostgres(t *testing.T) {
	pgtest.Deploy(t)
	w := &world{admin: connect(t, ""), jira: &fakeJira{}}
	w.gh = &fakeGitHub{hidden: map[string]bool{}, nodes: []object{
		gitHubNodeJSON("I_1", 1, "acme/api", "PRIVATE"), gitHubNodeJSON("I_2", 2, "acme/api", "PRIVATE"), gitHubNodeJSON("I_3", 3, "acme/web", "PUBLIC"),
	}}
	w.jira.issues = []object{jiraIssueJSON("1", "PAY-1"), jiraIssueJSON("2", "PAY-2"), jiraIssueJSON("3", "OPS-3")}
	source, err := New(config(t, w.jira), connect(t, "ontology_sync"))
	if err != nil {
		t.Fatal(err)
	}
	pointGitHub(t, source, w.gh)
	w.source = source
	person := func(id, login, account string) {
		t.Helper()
		if _, err := w.admin.Exec(t.Context(), `INSERT INTO obj_person (id, source_system, source_version, observed_at, markings, github_login, jira_account_id)
			VALUES ($1, 'idp', '1', now(), '{}', nullif($2, ''), nullif($3, ''))`, id, login, account); err != nil {
			t.Fatal(err)
		}
	}
	person("person:bob", "BOB", "557058:bob")
	all := []string{"issue:1", "issue:2", "issue:3", "issue:I_1", "issue:I_2", "issue:I_3"}

	t.Run("처음_채우기", func(t *testing.T) {
		w.reconcile(t, Report{Listed: 6, Drift: 6})
		w.live(t, all...)
		got := w.rows(t, `SELECT concat_ws(' ', id, key, status_category, assignee, reporter, due, url IS NOT NULL, body_hash = $1, markings) FROM obj_issue WHERE id IN ('issue:1', 'issue:I_1') ORDER BY id`, secretHash)
		if want := []string{"issue:1 PAY-1 in_progress person:bob 2026-12-31 t t {team:payments}", "issue:I_1 acme/api#1 todo person:bob t t {repo:R_acme/api}"}; !slices.Equal(got, want) {
			t.Errorf("객체 %q\n기대값 %q", got, want)
		}
		links := w.rows(t, `SELECT from_id || '>' || to_id FROM (TABLE link_assigned_to UNION ALL TABLE link_issue_in) l WHERE from_id IN ('issue:1', 'issue:I_1') ORDER BY 1`)
		if want := []string{"issue:1>person:bob", "issue:I_1>person:bob", "issue:I_1>repo:R_acme/api"}; !slices.Equal(links, want) {
			t.Errorf("링크 %q, 기대값 %q", links, want)
		}
	})
	t.Run("같은_상태", func(t *testing.T) {
		w.reconcile(t, Report{Listed: 6})
		if n := w.rows(t, "SELECT count(*)::text FROM obj_issue_history"); n[0] != "0" {
			t.Errorf("이력 %s개", n[0])
		}
	})
	t.Run("사람_대응의_변경", func(t *testing.T) {
		person("person:alice", "alice", "")
		w.reconcile(t, Report{Listed: 6, Drift: 3}) // GitHub 이슈의 작성자
		person("person:bob2", "Bob", "")            // 같은 계정이 둘이면 정하지 않음
		w.reconcile(t, Report{Listed: 6, Drift: 3})
		if got := w.rows(t, "SELECT DISTINCT concat_ws(' ', source_system, assignee, reporter) FROM obj_issue ORDER BY 1"); !slices.Equal(got, []string{"github person:alice", "jira person:bob"}) {
			t.Errorf("사람 %q", got)
		}
		if got := w.rows(t, "SELECT from_id FROM link_assigned_to WHERE from_id LIKE 'issue:I%'"); len(got) > 0 {
			t.Errorf("남은 담당 링크 %q", got)
		}
	})
	t.Run("사람_찾기의_권한", func(t *testing.T) {
		pgtest.Denied(t, "ontology_sync", "BEGIN; SET LOCAL ROLE ontology_sync_issue; SELECT id FROM obj_person")
		pgtest.Denied(t, "ontology_sync", "BEGIN; SET LOCAL ROLE ontology_sync_slack; SELECT people_by_account('github', '{bob}')")
	})
	t.Run("놓친_이벤트", func(t *testing.T) {
		w.gh.nodes[0]["title"], w.gh.nodes[0]["updatedAt"] = "바뀐 제목", "2026-12-23T02:00:00Z"
		w.jira.issues[2]["fields"].(object)["summary"] = "\x00" // DB가 받지 않는 글
		w.jira.issues[2]["fields"].(object)["updated"] = "2026-12-24T11:00:00.000+0900"
		w.reconcile(t, Report{Listed: 6, Drift: 1, Invalid: 2}) // 목록에서 한 번, 다시 읽어서 한 번
		w.jira.issues[2] = jiraIssueJSON("3", "OPS-3")
		if got := w.rows(t, "SELECT title FROM obj_issue WHERE id = 'issue:I_1'"); !slices.Equal(got, []string{"바뀐 제목"}) {
			t.Errorf("제목 %q", got)
		}
	})
	t.Run("목록에서만_빠진_이슈", func(t *testing.T) {
		w.gh.hidden["I_2"] = true
		w.reconcile(t, Report{Listed: 5})
		w.live(t, all...)
	})
	t.Run("이벤트로_온_삭제", func(t *testing.T) {
		kept := w.jira.issues
		w.jira.issues = kept[1:]
		w.sync(t, "1", core.Changed)
		w.live(t, all[1:]...)
		w.jira.issues = kept
		w.sync(t, "1", core.Changed)
		w.live(t, all...)
	})
	t.Run("놓친_삭제", func(t *testing.T) {
		w.gh.nodes = w.gh.nodes[1:]
		w.reconcile(t, Report{Listed: 4, Drift: 1})
		w.live(t, "issue:1", "issue:2", "issue:3", "issue:I_2", "issue:I_3")
		if got := w.rows(t, "SELECT to_id FROM link_issue_in WHERE from_id = 'issue:I_1'"); len(got) != 1 {
			t.Errorf("지운 이슈의 마지막 링크 %q", got)
		}
		w.reconcile(t, Report{Listed: 4})
	})
	t.Run("자격_실패", func(t *testing.T) {
		live := []string{"issue:1", "issue:2", "issue:3", "issue:I_2", "issue:I_3"}
		w.jira.expired = true
		w.fails(t)
		w.live(t, live...)
		w.jira.expired = false
		w.gh.reply = func(r http.ResponseWriter) { r.WriteHeader(http.StatusForbidden) }
		w.fails(t)
		w.live(t, live...)
		w.gh.reply = nil
	})
	t.Run("목록을_읽다가_실패", func(t *testing.T) {
		searches := 0
		w.jira.reply = func(r http.ResponseWriter, path string) bool {
			if searches += strings.Count(path, "search"); searches != 3 { // OPS 다음 PAY의 둘째 쪽
				return false
			}
			r.WriteHeader(http.StatusBadGateway)
			return true
		}
		deleted := w.jira.issues
		w.jira.issues = []object{deleted[0], deleted[1], jiraIssueJSON("4", "OPS-4")}
		w.fails(t)
		w.live(t, "issue:1", "issue:2", "issue:3", "issue:4", "issue:I_2", "issue:I_3")
		w.jira.reply = nil
		w.reconcile(t, Report{Listed: 4, Drift: 1})
		w.live(t, "issue:1", "issue:2", "issue:4", "issue:I_2", "issue:I_3")
	})
	t.Run("권한_회수", func(t *testing.T) {
		w.jira.revoked = map[string]bool{"PAY": true}
		w.reconcile(t, Report{Listed: 2, Drift: 2})
		w.live(t, "issue:4", "issue:I_2", "issue:I_3")
		w.jira.revoked = nil
		w.reconcile(t, Report{Listed: 4, Drift: 2})
		w.jira.issues[0]["fields"].(object)["security"] = object{"id": "10100"}
		w.gh.nodes = w.gh.nodes[:1] // acme/web을 읽을 수 없음
		w.reconcile(t, Report{Listed: 2, Drift: 2})
		w.live(t, "issue:2", "issue:4", "issue:I_2")
	})
	t.Run("한도에서_기다리기", func(t *testing.T) {
		limited := 0
		w.jira.reply = func(r http.ResponseWriter, _ string) bool {
			if limited++; limited > 1 {
				return false
			}
			r.Header().Set("Retry-After", "0")
			r.WriteHeader(http.StatusTooManyRequests)
			return true
		}
		w.reconcile(t, Report{Listed: 2})
	})
	t.Run("쓰지_않는_출처", func(t *testing.T) {
		delete(w.source.trackers, jira)
		w.reconcile(t, Report{Listed: 0})
		w.live(t, "issue:2", "issue:4", "issue:I_2")
	})
	t.Run("본문_없음", func(t *testing.T) {
		got := w.rows(t, `SELECT id FROM obj_issue i WHERE i::text LIKE '%' || $1 || '%'
			UNION ALL SELECT state->>'id' FROM obj_issue_history WHERE state::text LIKE '%' || $1 || '%'`, secretBody)
		if len(got) > 0 {
			t.Errorf("본문이 있는 이슈 %q", got)
		}
	})
}
