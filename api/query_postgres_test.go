//go:build integration

package api

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bot-loop/bot-approval/reqauth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"ontology/authz"
	"ontology/cond"
	"ontology/internal/pgtest"
)

func TestQueryPostgres(t *testing.T) {
	pgtest.Deploy(t)
	api, admin := connect(t, "ontology_api"), connect(t, "")
	f, err := os.Open("../authz/testdata/roles.json")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	config, err := authz.ReadConfig(f)
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]func(env){
		"조건":        testConditions,
		"시각_조건":     testTimeConditions,
		"링크":        testLinks,
		"세기":        testCounts,
		"볼_수_없는_객체": testHidden,
		"결과_상한":     testObjectLimit,
		"시간_상한":     testTimeLimit,
		"문장의_상한":    testStatementLimit,
		"쪽":         testPages,
		"가림_속성":     testMasked,
		"작성자_로그인":   testAuthorLogin,
		"작성자_찾기":    testAuthorsByRepo,
		"신선도":       testStale,
		"이슈_조회":     testIssueOwner,
	} {
		t.Run(name, func(t *testing.T) {
			e := env{t, api, admin, authz.NewDecider(api, config)}
			e.exec(`DO $$ DECLARE t regclass; BEGIN
				FOR t IN SELECT oid FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p') AND NOT relispartition
					AND (relname ~ '^(obj|link)_' AND relname !~ '_(proposal|approval|execution|outcome)' OR relname = 'repo_access')
				LOOP EXECUTE format('TRUNCATE %s', t); END LOOP; END $$`)
			e.person("person:1")
			test(e)
		})
	}
}

// env는 API의 접속과 superuser의 접속.
type env struct {
	*testing.T
	api, admin *pgxpool.Pool
	decider    *authz.Decider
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

// object는 표지가 markings인 객체 하나. properties는 속성의 JSON이고 observed_at과 deleted_at도 적을 수 있음.
func (e env) object(table, id, markings, properties string) {
	e.Helper()
	e.exec(fmt.Sprintf(`INSERT INTO obj_%[1]s SELECT (jsonb_populate_record(NULL::obj_%[1]s, jsonb_build_object('id', $1::text, 'source_system', 'test',
		'source_version', '1', 'observed_at', '2026-12-20T00:00:00Z', 'markings', $2::text::text[], 'valid_from', now(), 'recorded_at', now()) || $3::text::jsonb)).*`, table), id, markings, properties)
}

func (e env) link(name, from, to string) {
	e.Helper()
	e.exec("INSERT INTO "+pgx.Identifier{"link_" + name}.Sanitize()+" (from_id, to_id, source_version, observed_at) VALUES ($1, $2, '1', now())", from, to)
}

func (e env) person(id string, teams ...string) {
	e.Helper()
	e.object("person", id, "{}", `{"active": true, "display_name": "이름", "github_login": "login"}`)
	for _, team := range teams {
		e.link("member_of", id, team)
	}
}

// repo는 저장소와 방금 읽은 접근 목록. 비공개면 readers만 읽음.
func (e env) repo(id, visibility string, readers ...string) {
	e.Helper()
	markings := "{}"
	if visibility != "public" {
		markings = "{" + id + "}"
	}
	e.object("repo", id, markings, fmt.Sprintf(`{"visibility": %q, "full_name": "acme/%s"}`, visibility, strings.TrimPrefix(id, "repo:")))
	e.exec("INSERT INTO repo_access VALUES ($1, $2, coalesce($3::text[], '{}'), now())", id, visibility, readers)
}

// post는 subject의 질의 하나를 처리기에 보낸 결과.
func (e env) post(subject, body string) (int, string) {
	e.Helper()
	return e.within(queryTimeout, e.decider, subject, body)
}

func (e env) within(limit time.Duration, subjects Subjects, subject, body string) (int, string) {
	e.Helper()
	var log bytes.Buffer
	w := httptest.NewRecorder()
	queryWithin(limit, subjects, definitions(e.T), queryKeys(e.T), slog.New(slog.NewTextHandler(&log, nil))).
		ServeHTTP(w, signedQuery(e.T, fmt.Sprintf(`{"subject": %q, %s}`, subject, body)))
	if log.Len() > 0 {
		e.Log(log.String())
	}
	return w.Code, w.Body.String()
}

type page struct {
	Objects []struct {
		Type       string         `json:"type"`
		ID         string         `json:"id"`
		ObservedAt string         `json:"observed_at"`
		Stale      *bool          `json:"stale"`
		Properties map[string]any `json:"properties"`
	} `json:"objects"`
	Next string `json:"next"`
}

func (p page) ids() string {
	var ids []string
	for _, o := range p.Objects {
		_, id, _ := strings.Cut(o.ID, ":")
		ids = append(ids, id)
	}
	return strings.Join(ids, " ")
}

func (e env) page(subject, body string) page {
	e.Helper()
	status, got := e.post(subject, body)
	var p page
	if err := json.Unmarshal([]byte(got), &p); status != 200 || err != nil {
		e.Fatalf("%s: 응답 %d %s", body, status, got)
	}
	return p
}

// finds는 person:1의 질의 결과가 접두사를 뺀 ID want인지 봄.
func (e env) finds(body, want string) {
	e.Helper()
	if got := e.page("person:1", body).ids(); got != want {
		e.Errorf("%s: %q, 기대값 %q", body, got, want)
	}
}

func (e env) answers(subject, body, want string) {
	e.Helper()
	if status, got := e.post(subject, body); status != 200 || got != want {
		e.Errorf("%s: 응답 %d %s, 기대값 %s", body, status, got, want)
	}
}

func testConditions(e env) {
	// 1은 값이 있고 2는 비었고 3은 NULL
	e.object("issue", "issue:1", "{}", `{"tracker": "jira", "title": "a.b=c", "labels": ["bug", "p1"], "due": "2026-12-01"}`)
	e.object("issue", "issue:2", "{}", `{"tracker": "jira", "title": "", "labels": [], "due": "2026-12-02"}`)
	e.object("issue", "issue:3", "{}", `{"tracker": "jira"}`)
	e.object("issue", "issue:4", "{}", `{"tracker": "jira", "title": "a.b=c", "deleted_at": "2026-12-01T00:00:00Z"}`)
	e.object("endpoint", "endpoint:1", "{}", `{"slow_hours_14d": 3, "error_rate": 0.5}`)
	e.object("endpoint", "endpoint:2", "{}", `{"slow_hours_14d": 10, "error_rate": 1.5}`)
	e.object("endpoint", "endpoint:3", "{}", `{}`)
	e.object("doc", "doc:1", "{}", `{"kind": "wiki", "canonical": true}`)
	e.object("doc", "doc:2", "{}", `{"kind": "spec", "canonical": false}`)
	e.object("doc", "doc:3", "{}", `{}`)
	for c, want := range map[string]string{
		"Issue title=a.b=c": "1", "Issue title!=a.b=c": "2 3", "Issue title=": "2 3", "Issue title!=": "1", "Issue title=' OR true --": "",
		"Issue labels=bug": "1", "Issue labels!=bug": "2 3", "Issue labels=": "2 3", "Issue labels!=": "1",
		"Issue tracker=jira": "1 2 3", "Issue tracker!=jira": "", "Issue id=issue:2": "2", "Issue source_system=test": "1 2 3",
		"Issue due=2026-12-01": "1", "Issue due!=2026-12-01": "2 3", "Issue due>=2026-12-02": "2", "Issue due>2026-12-01": "2",
		"Issue due<=2026-12-01": "1", "Issue due<2026-12-02": "1", "Issue due=": "3", "Issue due!=": "1 2",
		"Issue observed_at=2026-12-20": "1 2 3", "Issue observed_at>2026-12-20": "",
		"Endpoint slow_hours_14d=3": "1", "Endpoint slow_hours_14d!=3": "2 3", "Endpoint slow_hours_14d>3": "2", "Endpoint slow_hours_14d>=3": "1 2",
		"Endpoint slow_hours_14d<10": "1", "Endpoint slow_hours_14d<=10": "1 2", "Endpoint slow_hours_14d=": "3", "Endpoint slow_hours_14d!=": "1 2",
		"Endpoint error_rate=0.5": "1", "Endpoint error_rate!=0.5": "2 3", "Endpoint error_rate>1": "2", "Endpoint error_rate<=0.5": "1",
		"Doc canonical=true": "1", "Doc canonical!=true": "2 3", "Doc canonical=": "3", "Doc canonical!=": "1 2", "Doc kind=wiki": "1", "Doc kind=": "3",
	} {
		typ, condition, _ := strings.Cut(c, " ")
		e.finds(fmt.Sprintf(`"type": %q, "where": [%q]`, typ, condition), want)
	}
	e.finds(`"type": "Issue", "where": ["due!=", "title="]`, "2")
	e.finds(`"type": "Issue", "where": null, "follow": null, "count": null, "order": null, "limit": null, "cursor": null, "time_zone": null`, "1 2 3")
	// DB가 거부한 값
	if status, got := e.post("person:1", `"type": "Issue", "where": ["title=\u0000"]`); status != 400 || got != `{"code":"bad_request"}` {
		e.Errorf("NUL 글자: 응답 %d %s", status, got)
	}
	e.answers("person:1", `"type": "Doc", "where": ["kind=wiki"]`,
		`{"objects":[{"type":"Doc","id":"doc:1","observed_at":"2026-12-20T00:00:00Z","stale":true,"properties":{"canonical":true,"kind":"wiki","source_hash":null,"stale":null,"title":null,"url":null}}],"next":""}`)
	if status, got := e.post("person:nobody", `"type": "Doc"`); status != 403 || got != `{"code":"unknown_subject"}` {
		e.Errorf("모르는 사람: 응답 %d %s", status, got)
	}
}

func testTimeConditions(e env) {
	at := func(id string, value any) {
		e.object("alert", id, "{}", "{}")
		e.exec("UPDATE obj_alert SET fired_at = $2 WHERE id = $1", id, value)
	}
	at("alert:1", "2026-12-01T14:59:59.999Z") // 서울의 12월 1일 끝
	at("alert:2", "2026-12-01T15:00:00Z")     // 서울의 12월 2일 0시
	at("alert:3", "2026-12-02T00:00:30Z")
	at("alert:4", nil)
	for c, want := range map[string][2]string{ // UTC, 서울
		"fired_at=2026-12-01":           {"1 2", "1"},
		"fired_at!=2026-12-01":          {"3 4", "2 3 4"},
		"fired_at>2026-12-01":           {"3", "2 3"},
		"fired_at>=2026-12-02":          {"3", "2 3"},
		"fired_at<=2026-12-01":          {"1 2", "1"},
		"fired_at<2026-12-02":           {"1 2", "1"},
		"fired_at=2026-12-02T00:00":     {"3", "2"},
		"fired_at=2026-12-02T00:00:30":  {"3", ""},
		"fired_at=2026-12-02T00:00:30Z": {"3", "3"},
		"fired_at=":                     {"4", "4"},
		"fired_at!=":                    {"1 2 3", "1 2 3"},
	} {
		e.finds(fmt.Sprintf(`"type": "Alert", "where": [%q]`, c), want[0])
		e.finds(fmt.Sprintf(`"type": "Alert", "where": [%q], "time_zone": "Asia/Seoul"`, c), want[1])
	}
	seoul, err := time.LoadLocation("Asia/Seoul")
	if err != nil {
		e.Fatal(err)
	}
	now := time.Now().In(seoul)
	monday, _, err := cond.TimeRange("4w", now, seoul)
	if err != nil {
		e.Fatal(err)
	}
	e.exec("TRUNCATE obj_alert")
	at("alert:1", monday.Add(-time.Second))
	at("alert:2", monday)
	at("alert:3", now.AddDate(0, 0, -7).Add(-time.Minute))
	at("alert:4", now.AddDate(0, 0, -7).Add(time.Minute))
	e.finds(`"type": "Alert", "where": ["fired_at>=4w"], "time_zone": "Asia/Seoul"`, "2 3 4")
	e.finds(`"type": "Alert", "where": ["fired_at>=7d"], "time_zone": "Asia/Seoul"`, "4")
	e.finds(`"type": "Alert", "where": ["fired_at<7d"], "time_zone": "Asia/Seoul"`, "1 2 3")
}

func testLinks(e env) {
	for i := 1; i <= 6; i++ {
		e.object("endpoint", fmt.Sprintf("endpoint:%d", i), "{}", fmt.Sprintf(`{"slow_hours_14d": %d}`, i))
		if i > 1 {
			e.link("calls", fmt.Sprintf("endpoint:%d", i-1), fmt.Sprintf("endpoint:%d", i))
		}
	}
	e.object("endpoint", "endpoint:a", "{}", `{}`)
	e.object("endpoint", "endpoint:b", "{}", `{}`)
	e.link("calls", "endpoint:a", "endpoint:b")
	e.link("calls", "endpoint:b", "endpoint:a")
	from := func(id, follow string) string {
		return fmt.Sprintf(`"type": "Endpoint", "where": ["id=endpoint:%s"], "follow": [%s]`, id, follow)
	}
	e.finds(from("1", `{"link": "calls"}`), "2")
	e.finds(from("1", `{"link": "calls", "depth": 0}`), "2")
	e.finds(from("1", `{"link": "calls", "depth": 4}`), "2 3 4 5")
	e.finds(from("1", `{"link": "calls"}, {"link": "calls"}`), "3")
	e.finds(from("6", `{"link": "calls", "reverse": true, "depth": 2}`), "4 5")
	e.finds(from("1", `{"link": "calls", "depth": 4, "where": ["slow_hours_14d>=4"]}`), "4 5") // 지나가는 2와 3에는 걸지 않음
	e.finds(from("a", `{"link": "calls", "depth": 4}`), "a b")
	e.finds(`"type": "Endpoint", "where": ["Endpoint.id=endpoint:3"]`, "2") // 부르는 쪽에서 불리는 쪽으로
	e.exec("UPDATE obj_endpoint SET deleted_at = now() WHERE id = 'endpoint:3'")
	e.finds(from("1", `{"link": "calls", "depth": 4}`), "2")
	e.finds(`"type": "Endpoint", "where": ["Endpoint.id=endpoint:3"]`, "")

	e.object("alert", "alert:1", "{}", `{"rule": "x", "severity": "low"}`)
	e.object("alert", "alert:2", "{}", `{"rule": "y", "severity": "high"}`)
	e.object("incident", "incident:1", "{}", `{}`)
	e.object("incident", "incident:2", "{}", `{}`)
	e.link("incident_from", "incident:1", "alert:1")
	e.link("incident_from", "incident:1", "alert:2")
	e.finds(`"type": "Incident", "where": ["Alert.rule=x"]`, "1")
	e.finds(`"type": "Incident", "where": ["Alert.rule=x", "Alert.severity=low"]`, "1")
	e.finds(`"type": "Incident", "where": ["Alert.rule=x", "Alert.severity=high"]`, "") // 알림 하나가 둘 다 맞아야 함
	e.finds(`"type": "Alert", "where": ["Incident.id=incident:1"]`, "1 2")
	e.finds(`"type": "Alert", "follow": [{"link": "incident_from", "reverse": true}]`, "1") // 두 알림에서 닿아도 한 번
}

func testCounts(e env) {
	for i, properties := range []string{
		`{"fired_at": "2026-12-20T14:00:00Z", "severity": "high"}`, // 서울은 일요일, 앞 주
		`{"fired_at": "2026-12-20T16:00:00Z", "severity": "high"}`, // 서울은 월요일
		`{"fired_at": "2026-12-22T00:00:00Z", "severity": "high", "observed_at": "2026-12-10T01:02:03Z", "resolved_at": "2026-12-23T00:00:00Z"}`,
		`{"fired_at": "2026-12-22T00:00:00Z", "severity": "Low", "resolved_at": "2026-12-23T00:00:00Z"}`,
		`{}`,
	} {
		e.object("alert", fmt.Sprintf("alert:%d", i), "{}", properties)
	}
	e.answers("person:1", `"type": "Alert", "count": ["fired_at:week", "severity"], "time_zone": "Asia/Seoul"`,
		`{"counts":[{"values":["2026-12-14","high"],"count":1,"observed_at":"2026-12-20T00:00:00Z","stale":true},`+
			`{"values":["2026-12-21","Low"],"count":1,"observed_at":"2026-12-20T00:00:00Z","stale":null},`+
			`{"values":["2026-12-21","high"],"count":2,"observed_at":"2026-12-10T01:02:03Z","stale":true},`+
			`{"values":[null,null],"count":1,"observed_at":"2026-12-20T00:00:00Z","stale":true}]}`)
	for unit, want := range map[string]string{"day": "2026-12-20 2026-12-22", "week": "2026-12-14 2026-12-21", "month": "2026-12-01"} {
		_, got := e.post("person:1", fmt.Sprintf(`"type": "Alert", "where": ["fired_at!="], "count": ["fired_at:%s"], "limit": 1`, unit))
		var answer struct {
			Counts []struct {
				Values []string `json:"values"`
			} `json:"counts"`
		}
		if err := json.Unmarshal([]byte(got), &answer); err != nil {
			e.Fatalf("%s: %v", got, err)
		}
		var values []string
		for _, c := range answer.Counts {
			values = append(values, c.Values...)
		}
		if strings.Join(values, " ") != want {
			e.Errorf("%s: %q, 기대값 %s", unit, values, want)
		}
	}
	e.answers("person:1", `"type": "Alert", "where": ["severity=none"], "count": []`, `{"counts":[{"values":[],"count":0,"observed_at":null,"stale":null}]}`)
	e.answers("person:1", `"type": "Alert", "where": ["severity=none"], "count": ["severity"]`, `{"counts":[]}`)
	e.object("endpoint", "endpoint:1", "{}", `{"slow_hours_14d": 3, "req_per_h": 1.5, "observed_at": "2020-01-01T00:00:00Z"}`)
	e.answers("person:1", `"type": "Endpoint", "count": ["slow_hours_14d", "req_per_h", "observed_at"]`,
		`{"counts":[{"values":[3,1.5,"2020-01-01T00:00:00+00:00"],"count":1,"observed_at":"2020-01-01T00:00:00Z","stale":true}]}`)
}

func testHidden(e env) {
	e.person("person:member")
	e.repo("repo:open", "public")
	e.object("pull_request", "pr:open#1", "{}", `{"state": "open"}`)
	e.link("pr_in", "pr:open#1", "repo:open")
	for _, id := range []string{"1", "3"} {
		e.object("endpoint", "endpoint:"+id, "{}", "{}")
	}
	queries := []string{
		`"type": "Repo"`,
		`"type": "PullRequest"`,
		`"type": "PullRequest", "limit": 1`,
		`"type": "PullRequest", "follow": [{"link": "pr_in"}]`,
		`"type": "Repo", "follow": [{"link": "pr_in", "reverse": true}]`,
		`"type": "PullRequest", "where": ["Repo.visibility=private"]`,
		`"type": "PullRequest", "where": ["Finding.line=7"]`, // 보이는 PR에 붙은 보이지 않는 지적
		`"type": "Endpoint", "where": ["id=endpoint:1"], "follow": [{"link": "calls", "depth": 2}]`,
		`"type": "Endpoint", "where": ["id=endpoint:1"], "follow": [{"link": "calls"}, {"link": "calls"}]`,
		`"type": "PullRequest", "count": []`,
		`"type": "PullRequest", "count": ["state"]`,
		`"type": "Repo", "count": ["visibility"]`,
	}
	answers := func(subject string) (out []string) {
		for _, q := range queries {
			status, got := e.post(subject, q)
			if status != 200 {
				e.Fatalf("%s: 응답 %d %s", q, status, got)
			}
			out = append(out, got)
		}
		return out
	}
	before := answers("person:1")
	e.repo("repo:closed", "private", "person:member")
	e.object("pull_request", "pr:closed#1", "{repo:closed}", `{"state": "open"}`)
	e.object("pull_request", "pr:closed#2", "{}", `{"state": "draft"}`) // 표지가 빠짐
	e.link("pr_in", "pr:closed#1", "repo:closed")
	e.link("pr_in", "pr:closed#2", "repo:closed")
	e.object("finding", "finding:1", "{repo:closed}", `{"line": 7}`)
	e.link("finding_on", "finding:1", "pr:open#1")
	e.object("endpoint", "endpoint:2", "{repo:closed}", "{}") // 1과 3 사이
	e.link("calls", "endpoint:1", "endpoint:2")
	e.link("calls", "endpoint:2", "endpoint:3")
	outsider, member := answers("person:1"), answers("person:member")
	for i, q := range queries {
		if outsider[i] != before[i] {
			e.Errorf("%s: 숨은 객체를 넣기 전 %s, 뒤 %s", q, before[i], outsider[i])
		}
		// 1쪽만 읽는 질의도 구성원에게는 next가 생김. 구성원에게 달라지지 않으면 위의 비교가 보는 것이 없음
		if member[i] == before[i] {
			e.Errorf("%s: 구성원에게도 같은 답 %s", q, member[i])
		}
	}
}

func testObjectLimit(e env) {
	const over = `{"code":"too_many_objects"}`
	alerts := func(from, to int, markings string) {
		e.exec(`INSERT INTO obj_alert (id, source_system, source_version, observed_at, markings, rule)
			SELECT 'alert:' || n, 'test', '1', now(), $3::text::text[], 'rule' || n FROM generate_series($1::int, $2::int) n`, from, to, markings)
	}
	refused := func(body string) {
		e.Helper()
		if status, got := e.post("person:1", body); status != 422 || got != over {
			e.Errorf("%s: 응답 %d, %d바이트", body, status, len(got))
		}
	}
	all := func(name string) {
		e.Helper()
		if got := e.page("person:1", `"type": "Alert", "limit": 10000`); len(got.Objects) != 10000 || got.Next != "" {
			e.Errorf("%s: 객체 %d개, next %q", name, len(got.Objects), got.Next)
		}
		if got := e.page("person:1", `"type": "Alert", "limit": 1`); len(got.Objects) != 1 || got.Next == "" {
			e.Errorf("%s: limit 1에서 객체 %d개, next %q", name, len(got.Objects), got.Next)
		}
		status, got := e.post("person:1", `"type": "Alert", "count": ["rule"]`)
		if rows := strings.Count(got, `"values"`); status != 200 || rows != 10000 {
			e.Errorf("%s: 세기의 응답 %d, %d줄", name, status, rows)
		}
	}
	alerts(1, 10000, "{}")
	all("1만 개")
	next := e.page("person:1", `"type": "Alert", "limit": 1`).Next
	alerts(20001, 25000, "{security}")
	all("숨은 객체를 더한 1만 개")
	alerts(10001, 10001, "{}")
	refused(`"type": "Alert"`)
	refused(`"type": "Alert", "limit": 1`)
	refused(`"type": "Alert", "limit": 1, "cursor": "` + next + `"`)
	refused(`"type": "Alert", "count": ["rule"]`)
	if status, got := e.post("person:1", `"type": "Alert", "count": []`); status != 200 || !strings.HasPrefix(got, `{"counts":[{"values":[],"count":10001,`) {
		e.Errorf("전체 수: 응답 %d %s", status, got)
	}
}

func testTimeLimit(e env) {
	tx, err := e.admin.Begin(e.Context())
	if err != nil {
		e.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(e.Context())) }()
	if _, err := tx.Exec(e.Context(), "LOCK TABLE obj_alert IN ACCESS EXCLUSIVE MODE"); err != nil {
		e.Fatal(err)
	}
	started := time.Now()
	status, got := e.within(500*time.Millisecond, e.decider, "person:1", `"type": "Alert"`)
	if took := time.Since(started); status != 504 || got != `{"code":"query_timeout"}` || took > 3*time.Second {
		e.Errorf("%s 만에 응답 %d %s", took, status, got)
	}
	// 응답은 취소보다 조금 먼저 나갈 수 있음. 표는 아직 잠겨 있어 멈추지 않은 질의는 계속 남음
	// pg_stat_activity는 한 트랜잭션 안에서 처음 읽은 값을 되풀이하므로 tx로 읽지 않음
	var running int
	for range 40 {
		if err := e.admin.QueryRow(e.Context(), "SELECT count(*) FROM pg_stat_activity WHERE usename = 'ontology_api' AND state = 'active'").Scan(&running); err != nil {
			e.Fatal(err)
		}
		if running == 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if running > 0 {
		e.Errorf("DB에 실행 중인 질의 %d개", running)
	}
}

// observer는 처리기가 연 트랜잭션의 설정을 질의가 끝난 뒤에 읽음.
type observer struct {
	Subjects
	left    time.Duration // 트랜잭션을 연 때 남은 시간
	settled map[string]string
}

func (o *observer) As(ctx context.Context, id string, f func(pgx.Tx, authz.Subject) error) error {
	return o.Subjects.As(ctx, id, func(tx pgx.Tx, s authz.Subject) error {
		deadline, _ := ctx.Deadline()
		o.left = time.Until(deadline)
		if err := f(tx, s); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "SELECT name, setting FROM pg_settings WHERE name IN ('statement_timeout', 'TimeZone', 'jit')")
		if err != nil {
			return err
		}
		o.settled = map[string]string{}
		var name, setting string
		_, err = pgx.ForEachRow(rows, []any{&name, &setting}, func() error { o.settled[name] = setting; return nil })
		return err
	})
}

func testStatementLimit(e env) {
	seen := &observer{Subjects: e.decider}
	if status, got := e.within(7*time.Second, seen, "person:1", `"type": "Alert"`); status != 200 {
		e.Fatalf("응답 %d %s", status, got)
	}
	limit, err := time.ParseDuration(seen.settled["statement_timeout"] + "ms")
	if err != nil || limit <= 0 || limit > seen.left || seen.left-limit > time.Second {
		e.Errorf("statement_timeout %s, 남은 시간 %s, 오류 %v", limit, seen.left, err)
	}
	if seen.settled["TimeZone"] != "UTC" || seen.settled["jit"] != "off" {
		e.Errorf("설정 %v", seen.settled)
	}
	// 연결을 다시 쓰는 다음 요청에 남지 않음
	var left string
	if err := e.api.QueryRow(e.Context(), "SELECT current_setting('statement_timeout')").Scan(&left); err != nil || left != "0" {
		e.Errorf("트랜잭션 뒤의 statement_timeout %q, 오류 %v", left, err)
	}
}

func testPages(e env) {
	for i := range 23 {
		id, properties := fmt.Sprintf("%c%02d", "aBc"[i%3], i), "{}"
		if i%5 != 0 { // 다섯에 하나는 빈 값
			properties = fmt.Sprintf(`{"slow_hours_14d": %d, "req_per_h": %d.1e-3, "route": %q}`, i%4-1, i%7, []string{"", "B", "a", "가", "Z"}[i%5])
		}
		e.object("endpoint", "endpoint:"+id, "{}", properties)
		if i%5 != 0 {
			properties = fmt.Sprintf(`{"tracker": "jira", "updated_at": "2026-12-01T00:00:00.00000%dZ", "due": "2026-12-%02d"}`, i%6, i%3+1)
		}
		e.object("issue", "issue:"+id, "{}", strings.Replace(properties, "{}", `{"tracker": "jira"}`, 1))
		e.object("doc", "doc:"+id, "{}", []string{`{"canonical": true}`, `{"canonical": false}`, `{}`}[i%3])
	}
	for _, c := range [][3]string{
		{"Endpoint", "slow_hours_14d", ""}, {"Endpoint", "req_per_h", ""}, {"Endpoint", "route", ` COLLATE "C"`}, {"Endpoint", "id", ` COLLATE "C"`},
		{"Issue", "updated_at", ""}, {"Issue", "due", ""}, {"Issue", "observed_at", ""}, {"Doc", "canonical", ""},
	} {
		for prefix, direction := range map[string]string{"": "ASC", "-": "DESC"} {
			rows, err := e.admin.Query(e.Context(), fmt.Sprintf(`SELECT split_part(id, ':', 2) FROM obj_%s ORDER BY %s%s %s NULLS LAST, id COLLATE "C"`,
				strings.ToLower(c[0]), c[1], c[2], direction))
			if err != nil {
				e.Fatal(err)
			}
			want, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				e.Fatal(err)
			}
			body := fmt.Sprintf(`"type": %q, "order": "%s%s"`, c[0], prefix, c[1])
			e.finds(body, strings.Join(want, " "))
			var got []string
			next, limit := "", 1
			for range len(want) + 1 {
				p := e.page("person:1", fmt.Sprintf(`%s, "limit": %d, "cursor": %q`, body, limit, next))
				got = append(got, strings.Fields(p.ids())...)
				next, limit = p.Next, limit%3+1 // 쪽의 크기는 바꿔도 됨
				if next == "" {
					break
				}
			}
			if !slices.Equal(got, want) {
				e.Errorf("%s: 이어 붙인 쪽 %q, 기대값 %q", body, got, want)
			}
		}
	}
	// 마지막 쪽이 꽉 차도 next가 없음
	if p := e.page("person:1", `"type": "Doc", "limit": 23`); len(p.Objects) != 23 || p.Next != "" {
		e.Errorf("객체 %d개, next %q", len(p.Objects), p.Next)
	}
	next := e.page("person:1", `"type": "Doc", "limit": 1`).Next
	e.person("person:2")
	if status, got := e.post("person:2", `"type": "Doc", "cursor": "`+next+`"`); status != 400 {
		e.Errorf("다른 주체의 커서: 응답 %d %s", status, got)
	}
}

func testMasked(e env) {
	e.object("team", "team:platform-admins", "{}", "{}")
	e.person("person:admin", "team:platform-admins")
	for subject, want := range map[string]any{"person:1": nil, "person:admin": "login"} {
		p := e.page(subject, `"type": "Person", "where": ["id=person:1"]`)
		if len(p.Objects) != 1 {
			e.Fatalf("%s: 객체 %d개", subject, len(p.Objects))
		}
		got := p.Objects[0].Properties
		login, listed := got["github_login"]
		if !listed || login != want || got["display_name"] != "이름" || len(got) != 5 {
			e.Errorf("%s: 속성 %v", subject, got)
		}
	}
}

// authored로 이어진 객체의 작성자 로그인은 그 사람의 github_login과 같은 값임.
func testAuthorLogin(e env) {
	const login = "octocat"
	e.object("team", "team:platform-admins", "{}", "{}")
	e.person("person:admin", "team:platform-admins")
	e.person("person:author")
	e.exec("UPDATE obj_person SET github_login = $1 WHERE id = 'person:author'", login)
	e.repo("repo:open", "public")
	e.object("pull_request", "pr:open#1", "{}", fmt.Sprintf(`{"title": "제목", "author": %q}`, login))
	e.object("commit", "commit:open@a", "{}", fmt.Sprintf(`{"message_title": "제목", "author_login": %q}`, login))
	e.link("authored", "person:author", "pr:open#1")
	e.link("authored", "person:author", "commit:open@a")
	for _, c := range []struct{ typ, id, property, title string }{
		{"PullRequest", "pr:open#1", "author", "title"},
		{"Commit", "commit:open@a", "author_login", "message_title"},
	} {
		walk := func(where, rest string) string {
			return fmt.Sprintf(`"type": "Person", "where": ["id=person:author"], "follow": [{"link": "authored", "to": %q, "where": [%s]}]%s`, c.typ, where, rest)
		}
		// 값을 돌려주는 DB 함수가 없어 pii를 통과한 사람에게도 비어 있음
		for _, subject := range []string{"person:1", "person:admin"} {
			status, got := e.post(subject, walk("", ""))
			var p page
			if err := json.Unmarshal([]byte(got), &p); status != 200 || err != nil || len(p.Objects) != 1 || p.Objects[0].ID != c.id {
				e.Errorf("%s %s: 응답 %d %s", subject, c.typ, status, got)
				continue
			}
			properties := p.Objects[0].Properties
			if value, listed := properties[c.property]; !listed || value != nil || properties[c.title] != "제목" || strings.Contains(got, login) {
				e.Errorf("%s %s: 속성 %v", subject, c.typ, properties)
			}
			// 맞는 로그인과 틀린 로그인의 답이 다르면 하나씩 넣어 알아낼 수 있음
			for name, body := range map[string]string{
				"맞는 조건": walk(fmt.Sprintf(`"%s=%s"`, c.property, login), ""),
				"틀린 조건": walk(fmt.Sprintf(`"%s=nobody"`, c.property), ""),
				"링크 조건": fmt.Sprintf(`"type": "Person", "where": ["%s.%s=%s"]`, c.typ, c.property, login),
				"정렬":    walk("", fmt.Sprintf(`, "order": %q`, c.property)),
				"세기":    walk("", fmt.Sprintf(`, "count": [%q]`, c.property)),
			} {
				want := fmt.Sprintf(`{"code":"bad_request","reason":"%s에 없는 속성 \"%s\""}`, c.typ, c.property)
				if status, got := e.post(subject, body); status != 400 || got != want {
					e.Errorf("%s %s의 %s: 응답 %d %s, 기대값 %s", subject, c.typ, name, status, got, want)
				}
			}
		}
		// 로그인이 필요한 쪽은 authored를 거꾸로 따라가 Person에서 읽음
		for subject, want := range map[string]any{"person:1": nil, "person:admin": login} {
			p := e.page(subject, fmt.Sprintf(`"type": %q, "follow": [{"link": "authored", "reverse": true}]`, c.typ))
			if p.ids() != "author" || p.Objects[0].Properties["github_login"] != want {
				e.Errorf("%s %s의 작성자: %+v", subject, c.typ, p.Objects)
			}
		}
	}
}

// 담당 추천이 쓰는 길. pii를 통과하지 못한 사람도 저장소의 최근 작성자를 Person의 ID로 찾음.
func testAuthorsByRepo(e env) {
	e.repo("repo:open", "public")
	for person, active := range map[string]bool{"recent": true, "old": true, "left": false} {
		e.object("person", "person:"+person, "{}", fmt.Sprintf(`{"active": %t, "github_login": %q}`, active, person))
	}
	for n, pr := range []struct {
		author string
		age    int
	}{{"recent", 1}, {"recent", 2}, {"old", 200}, {"left", 1}} {
		id := fmt.Sprintf("pr:open#%d", n)
		e.object("pull_request", id, "{}", fmt.Sprintf(`{"author": %q, "merged_at": %q}`, pr.author, time.Now().AddDate(0, 0, -pr.age).Format(time.RFC3339)))
		e.link("pr_in", id, "repo:open")
		e.link("authored", "person:"+pr.author, id)
	}
	const pulls = `{"link": "pr_in", "reverse": true, "where": ["merged_at>=90d"%s]}`
	e.finds(`"type": "Repo", "where": ["id=repo:open"], "follow": [`+fmt.Sprintf(pulls, "")+`, {"link": "authored", "reverse": true, "where": ["active=true"]}]`, "recent")
	// 사람마다의 수도 로그인 대신 ID로 셈
	e.answers("person:1", `"type": "Repo", "where": ["id=repo:open"], "follow": [`+fmt.Sprintf(pulls, `, "Person.id=person:recent"`)+`], "count": ["state"]`,
		`{"counts":[{"values":[null],"count":2,"observed_at":"2026-12-20T00:00:00Z","stale":true}]}`)
}

func testStale(e env) {
	e.repo("repo:open", "public")
	add := func(table, id, properties, age string) {
		e.Helper()
		e.object(table, id, "{}", properties)
		e.exec("UPDATE obj_"+table+" SET observed_at = now() - $2::text::interval WHERE id = $1", id, age)
	}
	const fresh, late = "1 hour 59 minutes", "2 hours 1 minute" // PullRequest, CheckRun, Deploy, Incident의 재대조는 1시간마다
	add("pull_request", "pr:open#1", `{"state": "open"}`, fresh)
	add("pull_request", "pr:open#2", `{"state": "open"}`, late)
	add("pull_request", "pr:open#3", `{}`, late)
	add("pull_request", "pr:open#4", `{"state": "closed"}`, late)
	add("commit", "commit:open@a", `{}`, "30 days")
	add("check_run", "check_run:1", `{"status": "queued"}`, late)
	add("check_run", "check_run:2", `{"status": "completed"}`, late)
	for _, id := range []string{"check_run:1", "check_run:2"} {
		e.link("check_for", id, "commit:open@a")
	}
	add("deploy", "deploy:1", `{}`, late)
	add("deploy", "deploy:2", `{"finished_at": "2026-12-01T00:00:00Z"}`, late)
	add("incident", "incident:1", `{}`, fresh)
	add("incident", "incident:2", `{"resolved_at": "2026-12-01T00:00:00Z"}`, late)
	add("alert", "alert:1", `{}`, "31 minutes") // 15분마다
	add("ip_block", "ip_block:1", `{}`, "29 minutes")
	add("ip_block", "ip_block:2", `{"removed_at": "2026-12-01T00:00:00Z"}`, late)
	add("mute", "mute:1", `{"until": "2999-01-01T00:00:00Z"}`, late)
	add("mute", "mute:2", `{"until": "2026-12-01T00:00:00Z"}`, late)
	add("team", "team:1", `{}`, "47 hours") // 하루마다
	add("team", "team:2", `{}`, "49 hours")
	for typ, want := range map[string]string{
		"PullRequest": "false true true null", "Commit": "null", "CheckRun": "true null", "Deploy": "true null", "Incident": "false null",
		"Alert": "true", "IpBlock": "false null", "Mute": "true null", "Team": "false true",
	} {
		var got []string
		for _, o := range e.page("person:1", fmt.Sprintf(`"type": %q`, typ)).Objects {
			if o.Stale == nil {
				got = append(got, "null")
			} else {
				got = append(got, fmt.Sprint(*o.Stale))
			}
		}
		if strings.Join(got, " ") != want {
			e.Errorf("%s: %q, 기대값 %s", typ, got, want)
		}
	}
}

func testIssueOwner(e env) {
	mux := http.NewServeMux()
	var log bytes.Buffer
	mux.Handle("GET /v1/issues/{id}", IssueOwner(e.api, definitions(e.T), queryKeys(e.T), slog.New(slog.NewTextHandler(&log, nil))))
	e.repo("repo:open", "public")
	e.repo("repo:closed", "private")
	e.repo("repo:gone", "public")
	e.exec("UPDATE obj_repo SET deleted_at = now() WHERE id = 'repo:gone'")
	add := func(id, tracker, key, age string, repos ...string) {
		e.object("issue", id, "{}", fmt.Sprintf(`{"tracker": %q, "key": %q, "title": "비밀 제목"}`, tracker, key))
		e.exec("UPDATE obj_issue SET observed_at = now() - $2::text::interval WHERE id = $1", id, age)
		for _, repo := range repos {
			e.link("issue_in", id, repo)
		}
	}
	add("issue:I_open", "github", "acme/open#1", "1 hour", "repo:open")
	add("issue:I_closed-1=", "github", "acme/closed#1", "3 hours", "repo:closed")
	add("issue:10001", "jira", "PAY-1", "1 hour")
	add("issue:I_gone", "github", "acme/gone#1", "1 hour", "repo:gone")
	add("issue:I_two", "github", "acme/open#2", "1 hour", "repo:open", "repo:closed")
	add("issue:I_deleted", "github", "acme/open#3", "1 hour", "repo:open")
	e.exec("UPDATE obj_issue SET deleted_at = now() WHERE id = 'issue:I_deleted'")
	for id, want := range map[string]string{
		"issue:I_open":      `200 {"id":"issue:I_open","tracker":"github","key":"acme/open#1","repo":"acme/open","stale":false}`,
		"issue:I_closed-1=": `200 {"id":"issue:I_closed-1=","tracker":"github","key":"acme/closed#1","repo":"acme/closed","stale":true}`,
		"issue:10001":       `200 {"id":"issue:10001","tracker":"jira","key":"PAY-1","repo":"","stale":false}`,
		"issue:I_gone":      `200 {"id":"issue:I_gone","tracker":"github","key":"acme/gone#1","repo":"","stale":false}`,
		"issue:I_two":       `503 {"code":"issue_unavailable"}`,
		"issue:I_deleted":   `404 {"code":"unknown_issue"}`,
		"issue:I_nothing":   `404 {"code":"unknown_issue"}`,
	} {
		r := httptest.NewRequest(http.MethodGet, "/v1/issues/"+id, nil)
		reqauth.Sign(r, nil, issueCaller, testKey(e.T, "0d"), time.Now())
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if got := fmt.Sprintf("%d %s", w.Code, w.Body); got != want {
			e.Errorf("%s: %s, 기대값 %s", id, got, want)
		}
	}
	if n := strings.Count(log.String(), "이슈를 읽지 못함"); n != 1 {
		e.Errorf("로그 %d줄: %s", n, &log)
	}
	for _, role := range []string{"ontology_analyst", "ontology_derive", "ontology_sync"} {
		pgtest.Denied(e.T, role, "SELECT * FROM issue_owner('issue:I_open')")
	}
}
