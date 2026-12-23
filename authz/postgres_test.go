//go:build integration

package authz

import (
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"ontology/internal/pgtest"
)

func TestPostgres(t *testing.T) {
	pgtest.Deploy(t)
	e := env{t, connect(t, "ontology_api"), connect(t, "")}
	for name, test := range map[string]func(env){
		"표지_없는_비공개_객체": testBare,
		"모르면_비공개":      testUnknown,
		"Jira_이슈":      testJira,
		"팀":            testTeams,
		"모르는_사람":       testStrangers,
	} {
		t.Run(name, func(t *testing.T) {
			e := env{t, e.api, e.admin}
			e.exec(`TRUNCATE repo_access, obj_repo, obj_pull_request, obj_commit, obj_check_run, obj_finding, obj_issue, obj_person, obj_team,
				link_check_for, link_finding_on, link_issue_in, link_member_of`)
			test(e)
		})
	}
}

// env는 판정하는 역할과 superuser의 접속.
type env struct {
	*testing.T
	api, admin *pgxpool.Pool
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
