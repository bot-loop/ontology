//go:build integration

package authz

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"ontology/internal/pgtest"
)

func TestPostgres(t *testing.T) {
	pgtest.Deploy(t)
	e := env{t, connect(t, "ontology_api"), connect(t, ""), readConfig(t)}
	for name, test := range map[string]func(env){
		"표지_없는_비공개_객체": testBare,
		"모르면_비공개":      testUnknown,
		"Jira_이슈":      testJira,
		"팀":            testTeams,
		"모르는_사람":       testStrangers,
		"표지별_보임":       testVisible,
		"거름과_정책이_같음":   testFilter,
		"주체가_남지_않음":    testNoLeftover,
		"모르는_주체":       testUnknownSubjects,
		"설정_위조":        testForgedMarkings,
		"행_보안_없는_접속":   testUnprotected,
		"가림_속성":        testMaskedProperties,
		"이력":           testHistory,
		"분석가":          testAnalyst,
		"정책_재적용":       testReapply,
		"보이지_않는_쓰기":    testHiddenWrite,
		"역할":           testRoles,
		"봇_교집합":        testBotScope,
		"봇_예약_실행":      testBotSchedule,
		"봇_요청자":        testBotRequester,
		"봇_거부":         testBotRefused,
		"방":            testRoom,
		"방의_Slack_ID":  testRoomPeople,
	} {
		t.Run(name, func(t *testing.T) {
			e := env{t, e.api, e.admin, e.config}
			e.exec(`TRUNCATE repo_access, obj_repo, obj_pull_request, obj_commit, obj_check_run, obj_finding, obj_issue, obj_person, obj_team,
				obj_alert, obj_doc, obj_incident, obj_ip_block, obj_proposal, proposal_event, action_ref, obj_person_history, obj_pull_request_history,
				link_check_for, link_finding_on, link_issue_in, link_member_of, link_pr_in, link_repo_owned_by, link_doc_mentions, link_incident_from`)
			test(e)
		})
	}
}

// env는 판정하는 역할과 superuser의 접속.
type env struct {
	*testing.T
	api, admin *pgxpool.Pool
	config     Config
}

func connect(t *testing.T, user string) *pgxpool.Pool {
	t.Helper()
	config, err := pgxpool.ParseConfig("")
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.Database = pgtest.Database
	if user != "" {
		config.ConnConfig.User, config.ConnConfig.Password = user, pgtest.Password
	}
	config.MaxConns = 1 // 앞 요청이 쓴 연결을 다음 요청이 다시 씀
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func (e env) exec(sql string, args ...any) {
	e.Helper()
	if _, err := e.admin.Exec(e.Context(), sql, args...); err != nil {
		e.Fatalf("%s: %v", sql, err)
	}
}

// repo는 저장소와 방금 읽은 접근 목록을 만듦.
func (e env) repo(id, visibility, listed string) {
	e.Helper()
	e.exec("INSERT INTO obj_repo (id, source_system, source_version, observed_at, markings, visibility) VALUES ($1, 'github', '1', now(), '{}', $2)", id, visibility)
	e.exec("INSERT INTO repo_access VALUES ($1, $2, '{}', now())", id, listed)
}

func (e env) link(name, from, to string) {
	e.Helper()
	e.exec("INSERT INTO "+pgx.Identifier{"link_" + name}.Sanitize()+" (from_id, to_id, source_version, observed_at) VALUES ($1, $2, '1', now())", from, to)
}

// complete는 API의 역할로 부른 markings_complete의 결과를 견줌.
func (e env) complete(object string, markings []string, want bool) {
	e.Helper()
	var got *bool
	if err := e.api.QueryRow(e.Context(), "SELECT markings_complete($1, $2)", object, markings).Scan(&got); err != nil {
		e.Fatal(err)
	}
	if got == nil || *got != want {
		e.Errorf("markings_complete(%s, %q) = %v, 기대값 %t", object, markings, got, want)
	}
}

// family는 저장소 하나에 딸린 여섯 유형의 객체. 저장소를 링크로 찾는 유형은 링크까지 만듦.
func (e env) family(node string) []string {
	e.Helper()
	e.link("check_for", "check_run:"+node, "commit:"+node+"@a")
	e.link("finding_on", "finding:"+node, "pr:"+node+"#1")
	e.link("issue_in", "issue:"+node, "repo:"+node)
	return []string{"repo:" + node, "pr:" + node + "#1", "commit:" + node + "@a", "check_run:" + node, "finding:" + node, "issue:" + node}
}

func testBare(e env) {
	e.repo("repo:closed", "private", "private")
	e.repo("repo:open", "public", "public")
	for _, object := range e.family("closed") {
		e.complete(object, []string{}, false)
		e.complete(object, []string{"team:a"}, false) // 다른 표지가 저장소의 표지를 대신하지 못함
		e.complete(object, []string{"repo:closed"}, true)
	}
	for _, object := range e.family("open") {
		e.complete(object, []string{}, true)
		e.complete(object, nil, false)
	}
	e.complete("doc:1", []string{}, true) // 저장소에 딸리지 않는 유형
	e.complete("doc:1", nil, false)
}

func testUnknown(e env) {
	e.exec("INSERT INTO obj_repo (id, source_system, source_version, observed_at, markings, visibility) VALUES ('repo:unlisted', 'github', '1', now(), '{}', 'public')")
	e.exec("INSERT INTO repo_access VALUES ('repo:unseen', 'public', '{}', now())")
	e.repo("repo:deleted", "public", "public")
	e.exec("UPDATE obj_repo SET deleted_at = now() WHERE id = 'repo:deleted'")
	e.repo("repo:closing", "private", "public") // 웹훅이 먼저 앎
	e.repo("repo:missed", "public", "private")  // 웹훅을 놓침
	e.repo("repo:internal", "internal", "internal")
	e.repo("repo:old", "public", "public")
	e.exec("UPDATE repo_access SET read_at = now() - interval '24 hours 1 second' WHERE repo = 'repo:old'")
	for _, node := range []string{"unlisted", "unseen", "deleted", "closing", "missed", "internal", "old", "nowhere"} {
		for _, object := range e.family(node) {
			e.complete(object, []string{}, false)
		}
	}
	e.repo("repo:open", "public", "public")
	e.complete("check_run:unlinked", []string{}, false)
	e.link("check_for", "check_run:two", "commit:open@a")
	e.complete("check_run:two", []string{}, true)
	e.link("check_for", "check_run:two", "commit:open@b")
	e.complete("check_run:two", []string{}, false)
}

func testJira(e env) {
	e.exec(`INSERT INTO obj_issue (id, source_system, source_version, observed_at, markings, tracker) VALUES
		('issue:10001', 'jira', '1', now(), '{}', 'jira'), ('issue:I_1', 'github', '1', now(), '{}', 'github')`)
	e.complete("issue:10001", []string{}, true)
	e.complete("issue:I_1", []string{}, false)
	e.complete("issue:unknown", []string{}, false)
}

// markings는 API의 역할로 부른 person_markings의 결과. NULL이면 nil.
func (e env) markings(person string) []string {
	e.Helper()
	var got []string
	if err := e.api.QueryRow(e.Context(), "SELECT person_markings($1)", person).Scan(&got); err != nil {
		e.Fatal(err)
	}
	return got
}

func (e env) person(id string, active any) {
	e.Helper()
	e.exec("INSERT INTO obj_person (id, source_system, source_version, observed_at, markings, github_login, active) VALUES ($1, 'idp', '1', now(), '{}', $1, $2)", id, active)
}

func (e env) team(id string, parent any) {
	e.Helper()
	e.exec("INSERT INTO obj_team (id, source_system, source_version, observed_at, markings, parent) VALUES ($1, 'idp', '1', now(), '{}', $2)", id, parent)
}

func testTeams(e env) {
	e.team("team:company", nil)
	e.team("team:platform", "team:company")
	e.team("team:payments", "team:platform")
	e.team("team:left", "team:right")
	e.team("team:right", "team:left")
	e.team("team:closed", "team:company")
	e.exec("UPDATE obj_team SET deleted_at = now() WHERE id = 'team:closed'")
	for person, team := range map[string]string{"child": "team:payments", "parent": "team:platform", "loop": "team:left", "closed": "team:closed"} {
		e.person("person:"+person, true)
		e.link("member_of", "person:"+person, team)
	}
	e.person("person:alone", true)
	for person, want := range map[string]string{
		"child": "team:company,team:payments,team:platform", "parent": "team:company,team:platform",
		"loop": "team:left,team:right", "closed": "", "alone": "",
	} {
		if got := e.markings("person:" + person); got == nil || strings.Join(got, ",") != want {
			e.Errorf("%s의 표지 %q, 기대값 %q", person, got, want)
		}
	}
}

func testStrangers(e env) {
	e.person("person:active", true)
	e.person("person:inactive", false)
	e.person("person:unknown", nil)
	e.person("person:left", true)
	people := []string{"person:active", "person:inactive", "person:unknown", "person:left", "person:nobody"}
	e.exec("INSERT INTO repo_access VALUES ('repo:1', 'private', $1, now())", people)
	if got := e.markings("person:left"); !slices.Equal(got, []string{"repo:1"}) {
		e.Errorf("퇴사하기 전의 표지 %q", got)
	}
	e.exec("SELECT pseudonymize_person('person:left', now())")
	for _, person := range people[1:] {
		if got := e.markings(person); got != nil {
			e.Errorf("%s의 표지 %q", person, got)
		}
	}
	if got := e.markings("person:active"); !slices.Equal(got, []string{"repo:1"}) {
		e.Errorf("구성원의 표지 %q", got)
	}
}

// readConfig는 고정 그룹의 설정. data:customer를 통과하는 그룹만 더함.
func readConfig(t *testing.T) Config {
	t.Helper()
	f, err := os.Open("testdata/roles.json")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	config, err := ReadConfig(f)
	if err != nil {
		t.Fatal(err)
	}
	config.Markings["data:customer"] = []string{"team:support"}
	return config
}

func (e env) object(table, id, markings string) {
	e.Helper()
	e.exec("INSERT INTO obj_"+table+" (id, source_system, source_version, observed_at, markings) VALUES ($1, 'test', '1', now(), $2::text::text[])", id, markings)
}

// member는 활성인 사람과 그 소속.
func (e env) member(person string, teams ...string) {
	e.Helper()
	e.person(person, true)
	for _, team := range teams {
		e.link("member_of", person, team)
	}
}

// people은 표지별_보임의 주체. 보이는 것은 world의 표에 있음.
var people = []string{"person:outsider", "person:member", "person:guard", "person:both", "person:all"}

// world는 표지마다 하나 이상의 객체와 링크를 만들고 사람마다 보여야 하는 것을 돌려줌.
func (e env) world() map[string][]string {
	e.Helper()
	e.team("team:security", nil)
	e.team("team:support", nil)
	e.member("person:outsider")
	e.member("person:member")
	e.member("person:guard", "team:security")
	e.member("person:both", "team:security")
	e.member("person:all", "team:security", "team:support")
	e.repo("repo:open", "public", "public")
	e.repo("repo:closed", "private", "private")
	e.exec("UPDATE obj_repo SET markings = '{repo:closed}' WHERE id = 'repo:closed'")
	e.exec("UPDATE repo_access SET readers = '{person:member,person:both,person:all}' WHERE repo = 'repo:closed'")
	for _, o := range [][3]string{
		{"pull_request", "pr:open#1", "{}"},
		{"pull_request", "pr:closed#1", "{repo:closed}"},
		{"pull_request", "pr:closed#2", "{repo:closed,security}"},
		{"pull_request", "pr:closed#3", "{}"}, // 표지가 빠짐
		{"doc", "doc:1", "{}"},
		{"doc", "doc:2", "{team:support}"},
		{"alert", "alert:1", "{security}"},
		{"incident", "incident:1", "{security,data:customer}"},
	} {
		e.object(o[0], o[1], o[2])
	}
	e.exec(`WITH p AS (INSERT INTO obj_proposal (id, source_system, source_version, observed_at, markings, action_type, status)
			VALUES ('proposal:1', 'ontology', '1', now(), '{security}', 'block_ip', 'pending'))
		INSERT INTO proposal_event (id, proposal, status, actor, occurred_at) VALUES ('proposal_event:1', 'proposal:1', 'pending', 'person:guard', now())`)
	for _, pr := range []string{"pr:open#1", "pr:closed#1", "pr:closed#2", "pr:closed#3"} {
		repo, _, _ := strings.Cut(strings.TrimPrefix(pr, "pr:"), "#")
		e.link("pr_in", pr, "repo:"+repo)
	}
	e.link("doc_mentions", "doc:1", "repo:closed") // 보이는 객체에서 비공개 저장소로
	e.link("incident_from", "incident:1", "alert:1")

	outsider := []string{"doc:1", "pr:open#1", "pr:open#1>repo:open", "repo:open"}
	member := []string{"doc:1>repo:closed", "pr:closed#1", "pr:closed#1>repo:closed", "repo:closed"}
	guard := []string{"alert:1", "proposal:1", "proposal_event:1"}
	both := []string{"pr:closed#2", "pr:closed#2>repo:closed"}
	all := []string{"doc:2", "incident:1", "incident:1>alert:1"}
	return map[string][]string{
		"person:outsider": outsider,
		"person:member":   slices.Concat(outsider, member),
		"person:guard":    slices.Concat(outsider, guard),
		"person:both":     slices.Concat(outsider, member, guard, both),
		"person:all":      slices.Concat(outsider, member, guard, both, all),
	}
}

var worldTables = []string{"repo", "pull_request", "doc", "alert", "incident", "proposal"}

const (
	worldLinks = `SELECT from_id || '>' || to_id FROM link_pr_in UNION ALL SELECT from_id || '>' || to_id FROM link_doc_mentions
		UNION ALL SELECT from_id || '>' || to_id FROM link_incident_from`
	worldEvents = "SELECT id FROM proposal_event"
)

func worldObjects(where string) string {
	var queries []string
	for _, table := range worldTables {
		queries = append(queries, "SELECT o.id FROM obj_"+table+" o WHERE "+where)
	}
	return strings.Join(queries, " UNION ALL ")
}

// everything은 거름 없이 표를 직접 읽는 질의.
var everything = worldObjects("true") + " UNION ALL " + worldLinks + " UNION ALL " + worldEvents

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func (e env) rows(db querier, sql string, args ...any) []string {
	e.Helper()
	rows, err := db.Query(e.Context(), sql, args...)
	if err != nil {
		e.Fatalf("%s: %v", sql, err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		e.Fatalf("%s: %v", sql, err)
	}
	slices.Sort(got)
	return got
}

func (e env) same(what string, got, want []string) {
	e.Helper()
	if want = slices.Sorted(slices.Values(want)); !slices.Equal(got, want) {
		e.Errorf("%s\n얻음 %q\n원함 %q", what, got, want)
	}
}

func (e env) as(person string, f func(pgx.Tx, Subject)) {
	e.Helper()
	called := false
	err := NewDecider(e.api, e.config).As(e.Context(), person, func(tx pgx.Tx, s Subject) error {
		called = true
		f(tx, s)
		return nil
	})
	if err != nil || !called {
		e.Fatalf("%s: 오류 %v, 실행 %t", person, err, called)
	}
}

// pretend는 API를 거치지 않고 설정 값을 직접 넣은 접속으로 읽음.
func (e env) pretend(subject, markings, sql string) []string {
	e.Helper()
	tx, err := e.api.Begin(e.Context())
	if err != nil {
		e.Fatal(err)
	}
	defer func() { _ = tx.Rollback(e.Context()) }()
	if _, err := tx.Exec(e.Context(), "SELECT set_config('ontology.subject', $1, true), set_config('ontology.role_markings', $2, true)", subject, markings); err != nil {
		e.Fatal(err)
	}
	return e.rows(tx, sql)
}

func testVisible(e env) {
	want := e.world()
	for _, person := range people {
		e.as(person, func(tx pgx.Tx, _ Subject) { e.same(person, e.rows(tx, everything), want[person]) })
	}
}

func testFilter(e env) {
	want := e.world()
	for _, person := range people {
		var s Subject
		e.as(person, func(_ pgx.Tx, got Subject) { s = got })
		objects := slices.DeleteFunc(want[person], func(id string) bool {
			return strings.Contains(id, ">") || strings.HasPrefix(id, "proposal_event:")
		})
		e.same(person, e.rows(e.admin, worldObjects(s.Filter("o", 1)), s.Markings()), objects)
	}
	if got := e.rows(e.admin, worldObjects(Subject{}.Filter("o", 1)), Subject{}.Markings()); len(got) > 0 {
		e.Errorf("주체를 정하지 않은 거름이 %q를 보여 줌", got)
	}
}

func testNoLeftover(e env) {
	e.world()
	const (
		connection = "SELECT pg_backend_pid()::text"
		settings   = "SELECT concat(current_setting('ontology.subject', true), current_setting('ontology.role_markings', true))"
	)
	first := e.rows(e.api, connection)
	fails := errors.New("요청이 실패함")
	for _, person := range people {
		for _, result := range []error{nil, fails} {
			err := NewDecider(e.api, e.config).As(e.Context(), person, func(tx pgx.Tx, _ Subject) error {
				if len(e.rows(tx, everything)) == 0 {
					e.Errorf("%s에게 아무것도 보이지 않음", person)
				}
				return result
			})
			if !errors.Is(err, result) {
				e.Errorf("%s: 오류 %v, 기대값 %v", person, err, result)
			}
			e.same(person+" 다음의 질의", e.rows(e.api, everything), nil)
			e.same(person+" 다음의 설정 값", e.rows(e.api, settings), []string{""})
		}
	}
	e.same("연결", e.rows(e.api, connection), first)
}

func testUnknownSubjects(e env) {
	e.world()
	e.person("person:inactive", false)
	e.person("person:left", true)
	e.exec("SELECT pseudonymize_person('person:left', now())")
	e.team("team:closed", nil)
	e.exec("UPDATE obj_team SET deleted_at = now() WHERE id = 'team:closed'")
	unknown := []string{"", "person:", "person:nobody", "person:inactive", "person:left", "team:", "team:nobody", "team:closed", "bot:1", "svc:other"}
	for _, id := range append(unknown, "svc:reconcile-ops", "team:security") { // 정책만 아는 서비스와 팀
		err := NewDecider(e.api, e.config).As(e.Context(), id, func(pgx.Tx, Subject) error {
			e.Errorf("%q의 요청을 실행함", id)
			return nil
		})
		if !errors.Is(err, ErrUnknownSubject) {
			e.Errorf("%q: 오류 %v", id, err)
		}
	}
	for _, id := range unknown {
		e.same(fmt.Sprintf("직접 넣은 %q", id), e.pretend(id, "security,data:customer,pii", everything), nil)
	}
	e.same("서비스에게 보이는 것", e.pretend("svc:reconcile-ops", "", everything),
		[]string{"alert:1", "doc:1", "pr:open#1", "pr:open#1>repo:open", "proposal:1", "proposal_event:1", "repo:open"})
}

func testForgedMarkings(e env) {
	e.world()
	const passed = "SELECT unnest(passed_markings())"
	e.same("위조한 표지", e.pretend("person:member", "repo:other,team:support,unknown,,security ", passed), []string{"repo:closed"})
	e.same("역할의 표지", e.pretend("person:member", "pii,security,data:customer", passed), []string{"data:customer", "pii", "repo:closed", "security"})
}

func testUnprotected(e env) {
	e.world()
	for name, db := range map[string]*pgxpool.Pool{"superuser": e.admin, "표 소유자": connect(e.T, pgtest.Owner)} {
		d := NewDecider(db, e.config)
		err := d.As(e.Context(), "person:member", func(pgx.Tx, Subject) error {
			e.Errorf("%s의 접속으로 요청을 실행함", name)
			return nil
		})
		if !errors.Is(err, ErrUnprotected) {
			e.Errorf("%s: 오류 %v", name, err)
		}
		if role, err := d.Role(e.Context(), "person:guard", []string{"security-approver"}, ""); role != "" || !errors.Is(err, ErrUnprotected) {
			e.Errorf("%s: 역할 %q, 오류 %v", name, role, err)
		}
	}
}

func testMaskedProperties(e env) {
	e.team("team:platform-admins", nil)
	e.member("person:admin", "team:platform-admins")
	e.member("person:outsider")
	e.member("person:hidden")
	e.exec("UPDATE obj_person SET slack_user_id = 'U1', jira_account_id = 'J1', display_name = 'a' WHERE id = 'person:outsider'")
	e.exec("UPDATE obj_person SET markings = '{data:customer}' WHERE id = 'person:hidden'")
	const accounts = "SELECT concat_ws(' ', github_login, slack_user_id, jira_account_id) FROM person_accounts($1)"
	const keys = "SELECT DISTINCT k FROM object_history('obj_person', 'person:outsider'), jsonb_object_keys(state) k"
	open := []string{"active", "deleted_at", "display_name", "id", "markings", "observed_at", "source_system", "source_version", "valid_from"}
	for person, want := range map[string][]string{"person:admin": {"person:outsider U1 J1"}, "person:outsider": nil} {
		e.as(person, func(tx pgx.Tx, _ Subject) {
			e.same(person+"에게 보이는 도구 ID", e.rows(tx, accounts, "person:outsider"), want)
			e.same(person+"에게 보이지 않는 사람의 도구 ID", e.rows(tx, accounts, "person:hidden"), nil)
			e.same(person+"에게 보이는 이력의 속성", e.rows(tx, keys), open)
		})
	}
	e.same("주체 없는 질의", e.rows(e.api, accounts, "person:outsider"), nil)
	for _, user := range []string{"ontology_api", "ontology_analyst"} {
		for _, column := range []string{"github_login", "slack_user_id", "jira_account_id", "*"} {
			pgtest.Denied(e.T, user, "SELECT "+column+" FROM obj_person")
		}
	}
	pgtest.Denied(e.T, "ontology_analyst", "SELECT person_accounts('person:outsider')")

	// 작성자 로그인은 github_login과 같은 값이라 표와 이력 어디에서도 읽지 못함
	e.repo("repo:open", "public", "public")
	for _, c := range [][3]string{{"pull_request", "pr:open#1", "author"}, {"commit", "commit:open@a", "author_login"}} {
		table, id, column := "obj_"+c[0], c[1], c[2]
		e.object(c[0], id, "{}")
		e.exec(fmt.Sprintf("UPDATE %s SET %s = 'octocat' WHERE id = $1", table, column), id)
		e.as("person:admin", func(tx pgx.Tx, _ Subject) {
			e.same(table+"의 이력에 남은 작성자", e.rows(tx, "SELECT DISTINCT (state ? 'id' AND NOT state ? '"+column+"' AND state::text !~ 'octocat')::text FROM object_history($1, $2)", table, id), []string{"true"})
		})
		for _, user := range []string{"ontology_api", "ontology_analyst", "ontology_derive"} {
			for _, columns := range []string{column, "*"} {
				pgtest.Denied(e.T, user, "SELECT "+columns+" FROM "+table)
			}
		}
	}
}

func testHistory(e env) {
	e.world()
	e.object("pull_request", "pr:closed#4", "{}") // 공개일 때의 상태가 이력에 빈 표지로 남음
	e.exec("UPDATE obj_pull_request SET markings = '{repo:closed}' WHERE id = 'pr:closed#4'")
	e.exec("UPDATE obj_pull_request SET source_version = '2' WHERE id IN ('pr:open#1', 'pr:closed#1', 'pr:closed#2', 'pr:closed#3')")
	e.object("pull_request", "pr:open#2", "{}")
	e.exec("DELETE FROM obj_pull_request WHERE id = 'pr:open#2'")
	const past = `SELECT o || ' ' || (h.state->>'source_version') FROM unnest('{pr:open#1,pr:open#2,pr:closed#1,pr:closed#2,pr:closed#3,pr:closed#4}'::text[]) o,
		object_history('obj_pull_request', o) h WHERE h.valid_from < h.valid_to`
	for person, want := range map[string][]string{
		"person:outsider": {"pr:open#1 1"},
		"person:member":   {"pr:open#1 1", "pr:closed#1 1", "pr:closed#4 1"},
		"person:both":     {"pr:open#1 1", "pr:closed#1 1", "pr:closed#2 1", "pr:closed#4 1"},
	} {
		e.as(person, func(tx pgx.Tx, _ Subject) { e.same(person+"에게 보이는 이력", e.rows(tx, past), want) })
	}
	e.same("주체 없는 질의", e.rows(e.api, past), nil)
	for _, user := range []string{"ontology_api", "ontology_analyst"} {
		pgtest.Denied(e.T, user, "SELECT state FROM obj_pull_request_history")
		pgtest.Denied(e.T, user, "SELECT state FROM link_pr_in_history")
	}
	pgtest.Denied(e.T, "ontology_analyst", "SELECT object_history('obj_pull_request', 'pr:open#1')")
	for _, kind := range []string{"obj_nothing", "obj_pull_request_history", "link_pr_in", "repo_access", "proposal_event", "", "obj_repo r"} {
		var failed *pgconn.PgError
		if _, err := e.api.Exec(e.Context(), "SELECT object_history($1, 'pr:open#1')", kind); !errors.As(err, &failed) || failed.Code != "42P01" {
			e.Errorf("object_history(%q): 오류 %v", kind, err)
		}
	}
}

func testAnalyst(e env) {
	want := e.world()["person:outsider"]
	analyst := connect(e.T, "ontology_analyst")
	direct := worldObjects("true") + " UNION ALL " + worldLinks
	e.same("분석가", e.rows(analyst, direct), want)
	if _, err := analyst.Exec(e.Context(), "SELECT set_config('ontology.subject', 'person:all', false), set_config('ontology.role_markings', 'security,data:customer', false)"); err != nil {
		e.Fatal(err)
	}
	e.same("주체를 적은 분석가", e.rows(analyst, direct), want)
}

func testReapply(e env) {
	apply := func() {
		e.Helper()
		pgtest.Run(e.T, pgtest.As(pgtest.Owner, "-f", "../sql/grants.sql"))
	}
	const (
		policies = `SELECT concat_ws(' ', tablename, policyname, permissive, roles, cmd, qual, with_check) FROM pg_policies WHERE schemaname = 'public'`
		oids     = "SELECT concat_ws(' ', polrelid::regclass, polname, oid) FROM pg_policy"
		off      = `SELECT relname::text FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p')
			AND (relname ~ '^(obj|link)_' OR relname = 'proposal_event') AND NOT relrowsecurity`
	)
	first, kept := e.rows(e.admin, policies), e.rows(e.admin, oids)
	e.same("행 보안이 꺼진 표", e.rows(e.admin, off), nil)
	apply()
	e.same("다시 적용한 정책의 OID", e.rows(e.admin, oids), kept)
	e.exec(`CREATE POLICY open ON obj_doc USING (true);
		ALTER POLICY api ON obj_repo USING (true);
		DROP POLICY read ON link_pr_in;
		ALTER TABLE obj_incident DISABLE ROW LEVEL SECURITY`)
	if slices.Equal(e.rows(e.admin, policies), first) {
		e.Error("정책을 고치지 못함")
	}
	apply()
	e.same("되돌린 정책", e.rows(e.admin, policies), first)
	e.same("다시 적용한 뒤 행 보안이 꺼진 표", e.rows(e.admin, off), nil)
}

func testHiddenWrite(e env) {
	e.object("ip_block", "ip_block:1", "{security}")
	for subject, want := range map[string]int64{"": 0, "person:nobody": 0, "svc:reconcile-ops": 1} {
		tx, err := e.api.Begin(e.Context())
		if err != nil {
			e.Fatal(err)
		}
		if _, err := tx.Exec(e.Context(), "SELECT set_config('ontology.subject', $1, true)", subject); err != nil {
			e.Fatal(err)
		}
		tag, err := tx.Exec(e.Context(), "UPDATE obj_ip_block SET readback_ok = true")
		if err != nil || tag.RowsAffected() != want {
			e.Errorf("%q가 고친 행 %d, 기대값 %d, 오류 %v", subject, tag.RowsAffected(), want, err)
		}
		if err := tx.Rollback(e.Context()); err != nil {
			e.Fatal(err)
		}
	}
}

func testRoles(e env) {
	e.team("team:security", nil)
	e.team("team:response", "team:security")
	e.team("team:oncall", nil)
	e.member("person:1", "team:response", "team:oncall")
	role := func(subject string, roles []string, team, want string) {
		e.Helper()
		if got, err := NewDecider(e.api, e.config).Role(e.Context(), subject, roles, team); err != nil || got != want {
			e.Errorf("%s의 %q(%s): %q, 기대값 %q, 오류 %v", subject, roles, team, got, want, err)
		}
	}
	role("person:1", []string{"admin", "security-approver", "oncall"}, "", "security-approver")
	role("person:1", []string{"oncall", "security-approver"}, "", "oncall")
	role("person:1", []string{"security-approver", "member"}, "team:oncall", "security-approver")
	role("person:1", []string{"security-approver"}, "team:payments", "")
	role("person:1", []string{"member"}, "team:security", "member")
	role("person:1", []string{"admin"}, "", "")
	role("person:nobody", []string{"oncall"}, "", "")
	e.exec("DELETE FROM link_member_of WHERE from_id = 'person:1' AND to_id = 'team:response'")
	role("person:1", []string{"security-approver"}, "", "")
	role("person:1", []string{"oncall"}, "", "oncall")
}

// testRoom은 구성원마다 As로 읽은 결과와 방의 판정을 견줌.
func testRoom(e env) {
	want := e.world()
	member := func(person string) string { return "slack:T1/U" + strings.TrimPrefix(person, "person:") }
	e.exec("UPDATE obj_person SET slack_user_id = 'U' || substr(id, 8)")
	room := NewRoom(NewDecider(e.api, e.config), "T1")
	check := func(members, evidence []string, shared bool) {
		e.Helper()
		if got, err := room.AllCanRead(e.Context(), members, evidence); err != nil || got != shared {
			e.Errorf("%q의 %q: %t, 기대값 %t, 오류 %v", members, evidence, got, shared, err)
		}
	}
	objects := []string{"repo:open", "repo:closed", "pr:open#1", "pr:closed#1", "pr:closed#2", "pr:closed#3", "doc:1", "doc:2", "alert:1", "incident:1", "proposal:1", "doc:nothing", "unknown:1"}
	for _, a := range people {
		for _, b := range people {
			var both []string
			for _, object := range objects {
				shared := slices.Contains(want[a], object) && slices.Contains(want[b], object)
				check([]string{member(a), member(b)}, []string{object}, shared)
				if shared {
					both = append(both, object)
				}
			}
			check([]string{member(a), member(b)}, both, true)
			check([]string{member(a), member(b)}, append(both, "pr:closed#3"), false)
		}
	}
	check([]string{member("person:all"), "slack:T1/UGUEST"}, []string{"doc:1"}, false)
	check([]string{member("person:all"), "slack:T2/Uall"}, []string{"doc:1"}, false)
	e.exec("UPDATE obj_person SET active = false WHERE id = 'person:member'")
	check([]string{member("person:all"), member("person:member")}, []string{"doc:1"}, false)
	e.exec("UPDATE repo_access SET read_at = now() - interval '25 hours'")
	check([]string{member("person:all")}, []string{"repo:closed"}, false)
	check([]string{member("person:all")}, []string{"repo:open"}, false)

	for name, db := range map[string]*pgxpool.Pool{"superuser": e.admin, "표 소유자": connect(e.T, pgtest.Owner)} {
		shared, err := NewRoom(NewDecider(db, e.config), "T1").AllCanRead(e.Context(), []string{member("person:all")}, []string{"doc:1"})
		if shared || !errors.Is(err, ErrUnprotected) {
			e.Errorf("%s: %t, 오류 %v", name, shared, err)
		}
	}
}

func testRoomPeople(e env) {
	for _, p := range []string{"1", "twin1", "twin2", "left", "deleted", "none"} {
		e.person("person:"+p, true)
	}
	e.exec(`UPDATE obj_person SET slack_user_id = CASE id WHEN 'person:1' THEN 'U1' WHEN 'person:left' THEN 'ULEFT' WHEN 'person:deleted' THEN 'UDELETED' ELSE 'UTWIN' END
		WHERE id <> 'person:none'`)
	e.exec("UPDATE obj_person SET deleted_at = now() WHERE id = 'person:deleted'")
	e.exec("SELECT pseudonymize_person('person:left', now())")
	const query = "SELECT people_by_slack('{U1,u1,UTWIN,ULEFT,UDELETED,UNOBODY,NULL}')"
	e.same("이어진 사람", e.rows(e.api, query), []string{"person:1"})
	for _, user := range []string{"ontology_analyst", "ontology_derive", "ontology_sync"} {
		pgtest.Denied(e.T, user, query)
	}
}
