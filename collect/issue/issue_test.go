package issue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ontology/collect/core"
	"ontology/defs"
)

// secretBody는 어디에도 남으면 안 되는 이슈 본문.
const (
	secretBody = "본문의 비밀"
	secretHash = "9c3ddb4c0736f18b5a53f9b4c052bd3c8434da0905eeb2aa3bedc17f4f7e17b1"
)

type object = map[string]any

// fakeGitHub는 GraphQL 서버. 이슈를 한 쪽에 하나씩 돌려줌.
type fakeGitHub struct {
	nodes  []object
	hidden map[string]bool           // 목록에서 빠지는 이슈
	moved  map[string]string         // 이름이 바뀐 저장소의 옛 이름 → 새 이름
	reply  func(http.ResponseWriter) // 있으면 이 응답만 함
}

func gitHubNodeJSON(id string, number int, repo, visibility string) object {
	return object{
		"id": id, "number": number, "title": "제목", "state": "OPEN", "updatedAt": "2026-12-23T01:02:03Z",
		"url": "https://github.com/" + repo + "/issues/" + strconv.Itoa(number), "body": secretBody,
		"author": object{"login": "Alice"}, "assignees": object{"nodes": []object{{"login": "Bob"}}},
		"labels":     object{"nodes": []object{{"name": "ops"}, {"name": "bug"}}},
		"repository": object{"id": "R_" + strings.ToLower(repo), "nameWithOwner": repo, "visibility": visibility},
	}
}

func notFound(path string) object {
	return object{"data": object{path: nil}, "errors": []object{{"type": "NOT_FOUND", "path": []any{path}, "message": "Could not resolve"}}}
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if f.reply != nil {
		f.reply(w)
		return
	}
	if got := r.Header.Get("Authorization"); got != "Bearer gh-token" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var body struct {
		Query     string
		Variables struct{ ID, Owner, Name, After string }
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	v := body.Variables
	if v.ID != "" {
		for _, n := range f.nodes {
			if n["id"] == v.ID {
				writeJSON(w, object{"data": object{"node": n}})
				return
			}
		}
		writeJSON(w, notFound("node"))
		return
	}
	var listed []object
	known := false
	name := v.Owner + "/" + v.Name
	// GitHub은 따라가지 말라고 적지 않으면 옛 이름을 새 저장소로 읽음
	if to := f.moved[name]; to != "" && !strings.Contains(body.Query, "followRenames: false") {
		name = to
	}
	for _, n := range f.nodes {
		if strings.EqualFold(n["repository"].(object)["nameWithOwner"].(string), name) {
			known = true
			if !f.hidden[n["id"].(string)] {
				listed = append(listed, n)
			}
		}
	}
	if !known {
		writeJSON(w, notFound("repository"))
		return
	}
	at, _ := strconv.Atoi(v.After)
	end := min(at+1, len(listed))
	writeJSON(w, object{"data": object{"repository": object{"issues": object{
		"nodes": listed[at:end], "pageInfo": object{"hasNextPage": end < len(listed), "endCursor": strconv.Itoa(end)},
	}}}})
}

// fakeJira는 Cloud와 Data Center의 REST v2. 검색은 한 쪽에 하나씩 돌려줌.
type fakeJira struct {
	issues  []object
	revoked map[string]bool // 읽을 권한이 거둬진 프로젝트
	expired bool            // 토큰이 만료돼 익명으로 취급됨
	paths   []string        // 받은 경로
	reply   func(w http.ResponseWriter, path string) bool
}

func jiraIssueJSON(id, key string) object {
	project, _, _ := strings.Cut(key, "-")
	return object{"id": id, "key": key, "fields": object{
		"project": object{"key": project}, "summary": "제목", "description": secretBody, "labels": []string{"ops"},
		"status":   object{"name": "진행 중", "statusCategory": object{"key": "indeterminate"}},
		"assignee": object{"accountId": "557058:bob"}, "reporter": object{"accountId": "557058:alice"},
		"duedate": "2026-12-31", "updated": "2026-12-24T10:00:00.123+0900", "security": nil,
	}}
}

func (f *fakeJira) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/jira/rest/api/2/")
	f.paths = append(f.paths, path)
	if f.reply != nil && f.reply(w, path) {
		return
	}
	user, password, basic := r.BasicAuth()
	allowed := !f.expired && (r.Header.Get("Authorization") == "Bearer jira-token" || basic && user == "bot@example.com" && password == "jira-token")
	visible := slices.DeleteFunc(slices.Clone(f.issues), func(i object) bool {
		return !allowed || f.revoked[i["fields"].(object)["project"].(object)["key"].(string)]
	})
	kind, name, _ := strings.Cut(path, "/")
	switch {
	case kind == "myself" && !allowed:
		w.WriteHeader(http.StatusUnauthorized)
	case kind == "myself":
		writeJSON(w, object{"accountId": "bot"})
	case kind == "project" && allowed && !f.revoked[name]:
		writeJSON(w, object{"key": name})
	case kind == "issue":
		for _, i := range visible {
			if i["id"] == name {
				writeJSON(w, i)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	case path == "search" && !basic || path == "search/jql" && basic:
		q := r.URL.Query()
		var listed []object
		for _, i := range visible {
			if q.Get("jql") == fmt.Sprintf(`project = "%s" ORDER BY key ASC`, i["fields"].(object)["project"].(object)["key"]) {
				listed = append(listed, i)
			}
		}
		at, _ := strconv.Atoi(q.Get("startAt") + q.Get("nextPageToken"))
		end := min(at+1, len(listed))
		reply := object{"issues": listed[at:end]}
		if !basic {
			reply["total"] = len(listed)
		} else if end < len(listed) {
			reply["nextPageToken"] = strconv.Itoa(end)
		}
		writeJSON(w, reply)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func writeJSON(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }

func tokenFile(t *testing.T, token string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// config는 두 가짜 서버를 가리키는 설정. Jira는 Data Center처럼 주소에 경로가 있음.
func config(t *testing.T, jiraServer http.Handler) Config {
	t.Helper()
	server := httptest.NewServer(jiraServer)
	t.Cleanup(server.Close)
	return Config{
		GitHubTokenFile: tokenFile(t, "gh-token"), GitHubRepos: "Acme/api, acme/web",
		JiraURL: server.URL + "/jira/", JiraTokenFile: tokenFile(t, "jira-token"), JiraProjects: "PAY=team:payments,OPS=public",
	}
}

func pointGitHub(t *testing.T, s *Source, handler http.Handler) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	s.trackers[github].(*gitHub).url = server.URL
}

// newSource의 사람 대응표는 bob만 앎.
func newSource(t *testing.T, gh http.Handler, j http.Handler, edit ...func(*Config)) *Source {
	t.Helper()
	c := config(t, j)
	for _, f := range edit {
		f(&c)
	}
	s, err := New(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	pointGitHub(t, s, gh)
	s.people = func(_ context.Context, tracker string, accounts []string) (map[string]string, error) {
		bob := map[string]string{github: "bob", jira: "557058:bob"}[tracker]
		if !slices.Contains(accounts, bob) {
			return nil, nil
		}
		return map[string]string{bob: "person:7"}, nil
	}
	return s
}

func cloud(c *Config) { c.JiraUser = "bot@example.com" }

func TestFetch(t *testing.T) {
	gh := &fakeGitHub{nodes: []object{
		gitHubNodeJSON("I_private", 12, "Acme/api", "PRIVATE"),
		gitHubNodeJSON("I_closed", 13, "acme/web", "PUBLIC"),
		gitHubNodeJSON("I_internal", 14, "acme/web", "INTERNAL"),
	}}
	gh.nodes[1]["state"] = "CLOSED"
	gh.nodes[1]["author"] = nil
	gh.nodes[1]["assignees"] = object{"nodes": []object{{"login": "Bob"}, {"login": "Alice"}}}
	gh.nodes[1]["labels"] = object{"nodes": []object{}}
	gh.nodes[1]["body"] = ""
	j := &fakeJira{issues: []object{jiraIssueJSON("10001", "PAY-1"), jiraIssueJSON("10002", "OPS-2")}}
	fields := j.issues[1]["fields"].(object)
	fields["status"] = object{"name": "접수", "statusCategory": object{"key": "undefined"}}
	fields["duedate"], fields["description"], fields["labels"] = nil, nil, []string{}

	want := func(system string, version time.Time, markings []string, repo string, edit object) core.Snapshot {
		s := core.Snapshot{System: system, Version: version, Markings: markings, Properties: object{
			"tracker": system, "title": "제목", "assignee": "person:7", "reporter": nil,
			"labels": []string{}, "due": nil, "updated_at": version, "body_hash": nil, "status_category": nil,
		}, Links: []core.LinkSet{{Link: "assigned_to", Ends: []core.LinkEnd{{ID: "person:7"}}}}}
		if repo != "" {
			s.Links = append(s.Links, core.LinkSet{Link: "issue_in", Ends: []core.LinkEnd{{ID: repo}}})
		}
		maps.Copy(s.Properties, edit)
		return s
	}
	ghTime := time.Date(2026, 12, 23, 1, 2, 3, 0, time.UTC)
	jiraTime := time.Date(2026, 12, 24, 1, 0, 0, 123e6, time.UTC)
	for _, mode := range []func(*Config){func(*Config) {}, cloud} {
		s := newSource(t, gh, j, mode)
		base := s.trackers[jira].(*jiraAPI).base
		for id, expected := range map[string]core.Snapshot{
			"I_private": want(github, ghTime, []string{"repo:R_acme/api"}, "repo:R_acme/api", object{
				"key": "Acme/api#12", "status": "open", "status_category": "todo", "labels": []string{"bug", "ops"},
				"url": "https://github.com/Acme/api/issues/12", "body_hash": secretHash,
			}),
			"I_closed": want(github, ghTime, []string{}, "repo:R_acme/web", object{
				"key": "acme/web#13", "status": "closed", "status_category": "done", "url": "https://github.com/acme/web/issues/13",
			}),
			"I_internal": want(github, ghTime, []string{"repo:R_acme/web"}, "repo:R_acme/web", object{
				"key": "acme/web#14", "status": "open", "status_category": "todo", "labels": []string{"bug", "ops"},
				"url": "https://github.com/acme/web/issues/14", "body_hash": secretHash,
			}),
			"10001": want(jira, jiraTime, []string{"team:payments"}, "", object{
				"key": "PAY-1", "status": "진행 중", "status_category": "in_progress", "labels": []string{"ops"},
				"due": "2026-12-31", "url": base + "/browse/PAY-1", "body_hash": secretHash,
			}),
			"10002": want(jira, jiraTime, []string{}, "", object{"key": "OPS-2", "status": "접수", "url": base + "/browse/OPS-2"}),
		} {
			got, err := s.Fetch(t.Context(), refOf(id))
			if err != nil {
				t.Errorf("%s: %v", id, err)
				continue
			}
			got.Version = got.Version.UTC()
			got.Properties["updated_at"] = got.Properties["updated_at"].(time.Time).UTC()
			if !reflect.DeepEqual(got, expected) {
				t.Errorf("%s: %+v\n기대값 %+v", id, got, expected)
			}
		}
	}
}

// 본문이 든 응답을 읽어도 본문은 객체와 오류에 없음. 속성은 정의가 이 수집기에 맡긴 것과 같음.
func TestFetch_KeepsNoBody(t *testing.T) {
	schema, err := os.ReadFile("../../schema/ontology.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	validator, err := defs.NewValidator(schema)
	if err != nil {
		t.Fatal(err)
	}
	set, err := validator.LoadSet(os.DirFS("../.."))
	if err != nil {
		t.Fatal(err)
	}
	common := []string{"id", "source_system", "source_version", "observed_at", "deleted_at", "markings"}
	want := slices.DeleteFunc(slices.Sorted(maps.Keys(set.Objects["Issue"].Properties)), func(name string) bool { return slices.Contains(common, name) })

	gh := &fakeGitHub{nodes: []object{gitHubNodeJSON("I_1", 1, "acme/api", "PUBLIC")}}
	j := &fakeJira{issues: []object{jiraIssueJSON("1", "PAY-1")}}
	s := newSource(t, gh, j)
	for _, id := range []string{"I_1", "1"} {
		got, err := s.Fetch(t.Context(), refOf(id))
		if err != nil {
			t.Fatal(err)
		}
		if names := slices.Sorted(maps.Keys(got.Properties)); !slices.Equal(names, want) {
			t.Errorf("%s: 속성 %q, 정의 %q", id, names, want)
		}
		if text := fmt.Sprintf("%+v", got); strings.Contains(text, secretBody) || !strings.Contains(text, secretHash) {
			t.Errorf("%s: 본문이 있거나 해시가 없음: %s", id, text)
		}
	}
	gh.nodes[0]["body"] = object{"text": secretBody}
	j.issues[0]["fields"].(object)["description"] = object{"text": secretBody}
	for _, id := range []string{"I_1", "1"} {
		if _, err := s.Fetch(t.Context(), refOf(id)); err == nil || strings.Contains(err.Error(), secretBody) {
			t.Errorf("%s: 글이 아닌 본문의 오류 %v", id, err)
		}
	}
	j.reply = func(w http.ResponseWriter, _ string) bool {
		http.Error(w, secretBody, http.StatusBadRequest)
		return true
	}
	if _, err := s.Fetch(t.Context(), refOf("1")); err == nil || strings.Contains(err.Error(), secretBody) {
		t.Errorf("실패한 응답의 오류 %v", err)
	}
	gh.reply = func(w http.ResponseWriter) {
		writeJSON(w, object{"errors": []object{{"type": "FORBIDDEN", "path": []any{"node"}, "message": secretBody}}})
	}
	if _, err := s.Fetch(t.Context(), refOf("I_1")); err == nil || strings.Contains(err.Error(), secretBody) || !strings.Contains(err.Error(), "FORBIDDEN") {
		t.Errorf("GraphQL 오류 %v", err)
	}
}

type outcome string

const (
	gone    outcome = "지운 객체"
	invalid outcome = "건너뜀"
	retry   outcome = "재시도"
)

func outcomeOf(err error) (outcome, time.Duration) {
	var later *core.RetryAfterError
	switch {
	case errors.Is(err, core.ErrGone):
		return gone, 0
	case errors.Is(err, core.ErrInvalid):
		return invalid, 0
	case errors.As(err, &later):
		return retry, later.Wait
	case err != nil:
		return retry, 0
	}
	return "읽음", 0
}

// near는 헤더의 시각에서 계산한 대기가 실행 시간만큼 짧아지는 것을 허용함.
func near(got, want time.Duration) bool { return got <= want && got > want-10*time.Second }

func TestFetch_GitHubFailures(t *testing.T) {
	status := func(code int, header ...string) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) {
			for i := 0; i < len(header); i += 2 {
				w.Header().Set(header[i], header[i+1])
			}
			w.WriteHeader(code)
		}
	}
	failed := func(typ string, path []any, header ...string) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) {
			for i := 0; i < len(header); i += 2 {
				w.Header().Set(header[i], header[i+1])
			}
			writeJSON(w, object{"data": object{"node": gitHubNodeJSON("I_1", 1, "acme/api", "PUBLIC")}, "errors": []object{{"type": typ, "path": path}}})
		}
	}
	reset := strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)
	for name, c := range map[string]struct {
		id    string
		reply func(http.ResponseWriter)
		want  outcome
		wait  time.Duration
	}{
		"지운 이슈": {"I_deleted", nil, gone, 0},
		"다른 저장소로 옮긴 이슈": {"I_old", func(w http.ResponseWriter) {
			writeJSON(w, object{"data": object{"node": gitHubNodeJSON("I_1", 1, "acme/api", "PUBLIC")}})
		}, gone, 0},
		"수집하지 않는 저장소":   {"I_other", nil, gone, 0},
		"이슈가 아닌 ID":     {"PR_1", func(w http.ResponseWriter) { writeJSON(w, object{"data": object{"node": object{}}}) }, invalid, 0},
		"설정하지 않은 출처":    {"I_1", nil, invalid, 0},
		"토큰이 틀림":        {"I_1", status(401), retry, 0},
		"권한이 없음":        {"I_1", status(403), retry, 0},
		"권한이 없는 이슈":     {"I_1", failed("FORBIDDEN", []any{"node"}), retry, 0},
		"필드 하나를 못 찾음":   {"I_1", failed("NOT_FOUND", []any{"node", "author"}), retry, 0},
		"빈 응답":          {"I_1", func(w http.ResponseWriter) { writeJSON(w, object{"data": object{"node": nil}}) }, retry, 0},
		"로그인 화면으로 보냄":   {"I_1", status(302, "Location", "/login"), retry, 0},
		"서버 오류":         {"I_1", status(502), retry, 0},
		"시간당 한도, 200":   {"I_1", failed("RATE_LIMITED", nil, "X-RateLimit-Remaining", "0", "X-RateLimit-Reset", reset), retry, time.Hour},
		"시간당 한도, 헤더 없음": {"I_1", failed("RATE_LIMITED", nil), retry, time.Minute},
		"시간당 한도, 403":   {"I_1", status(403, "X-RateLimit-Remaining", "0", "X-RateLimit-Reset", reset), retry, time.Hour},
		"보조 한도, 403":    {"I_1", status(403, "Retry-After", "90", "X-RateLimit-Remaining", "4999", "X-RateLimit-Reset", reset), retry, 90 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			gh := &fakeGitHub{reply: c.reply, nodes: []object{gitHubNodeJSON("I_other", 1, "other/repo", "PUBLIC")}}
			s := newSource(t, gh, &fakeJira{})
			if name == "설정하지 않은 출처" {
				delete(s.trackers, github)
			}
			_, err := s.Fetch(t.Context(), refOf(c.id))
			if got, wait := outcomeOf(err); got != c.want || !near(wait, c.wait) {
				t.Errorf("%v: %s, %s 뒤. 기대값 %s, %s", err, got, wait, c.want, c.wait)
			}
		})
	}
}

func TestFetch_JiraFailures(t *testing.T) {
	status := func(on string, code int, header ...string) func(http.ResponseWriter, string) bool {
		return func(w http.ResponseWriter, path string) bool {
			if !strings.HasPrefix(path, on) {
				return false
			}
			for i := 0; i < len(header); i += 2 {
				w.Header().Set(header[i], header[i+1])
			}
			w.WriteHeader(code)
			return true
		}
	}
	login := func(w http.ResponseWriter, path string) bool { // 로그인으로 보내고, 거기서는 200을 돌려줌
		switch path {
		case "myself":
			w.Header().Set("Location", "login")
			w.WriteHeader(http.StatusFound)
		case "login":
			writeJSON(w, object{})
		}
		return path == "myself" || path == "login"
	}
	at := time.Now().Add(5 * time.Minute).UTC().Format(http.TimeFormat)
	for name, c := range map[string]struct {
		id   string
		jira fakeJira
		want outcome
		wait time.Duration
	}{
		"지운 이슈":          {"404", fakeJira{}, gone, 0},
		"읽을 권한을 거둔 프로젝트": {"1", fakeJira{revoked: map[string]bool{"PAY": true}}, gone, 0},
		"수집하지 않는 프로젝트":   {"2", fakeJira{}, gone, 0},
		"보안 등급이 걸린 이슈":   {"3", fakeJira{}, gone, 0},
		"만료된 토큰의 404":    {"1", fakeJira{expired: true}, retry, 0},
		"404 뒤 확인의 한도":   {"404", fakeJira{reply: status("myself", 429, "Retry-After", "30")}, retry, 30 * time.Second},
		"404 뒤 확인의 권한":   {"404", fakeJira{reply: status("myself", 403)}, retry, 0},
		"404 뒤 확인이 로그인":  {"404", fakeJira{reply: login}, retry, 0},
		"토큰이 틀림":         {"1", fakeJira{reply: status("issue/", 401)}, retry, 0},
		"권한이 없음":         {"1", fakeJira{reply: status("issue/", 403)}, retry, 0},
		"한도, 시각으로 준 대기":  {"1", fakeJira{reply: status("issue/", 429, "Retry-After", at)}, retry, 5 * time.Minute},
		"한도, 대기가 없음":     {"1", fakeJira{reply: status("issue/", 429)}, retry, time.Minute},
		"서버 오류":          {"1", fakeJira{reply: status("issue/", 503)}, retry, 0},
	} {
		t.Run(name, func(t *testing.T) {
			secured := jiraIssueJSON("3", "PAY-3")
			secured["fields"].(object)["security"] = object{"id": "10100", "name": "임원"}
			c.jira.issues = []object{jiraIssueJSON("1", "PAY-1"), jiraIssueJSON("2", "HR-2"), secured}
			_, err := newSource(t, &fakeGitHub{}, &c.jira).Fetch(t.Context(), refOf(c.id))
			if got, wait := outcomeOf(err); got != c.want || !near(wait, c.wait) {
				t.Errorf("%v: %s, %s 뒤. 기대값 %s, %s", err, got, wait, c.want, c.wait)
			}
		})
	}
}

// 교체한 토큰을 재시작 없이 씀.
func TestFetch_RereadsToken(t *testing.T) {
	c := config(t, &fakeJira{issues: []object{jiraIssueJSON("1", "PAY-1")}})
	s, err := New(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.people = func(context.Context, string, []string) (map[string]string, error) { return nil, nil }
	for token, ok := range map[string]bool{"old": false, "": false, "jira-token": true} {
		if err := os.WriteFile(c.JiraTokenFile, []byte(token), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Fetch(t.Context(), refOf("1")); (err == nil) != ok {
			t.Errorf("토큰 %q: %v", token, err)
		}
	}
}

func TestRefs(t *testing.T) {
	for _, c := range []struct {
		source, typ, body string
		want              []string
		fails             bool
	}{
		{github, "issues.edited", `{"issue": {"node_id": "I_1", "title": "본문의 제목"}}`, []string{"issue:I_1"}, false},
		{github, "issues.transferred", `{"issue": {"node_id": "I_1"}, "changes": {"new_issue": {"node_id": "I_2"}}}`, []string{"issue:I_1", "issue:I_2"}, false},
		{github, "issue_comment.created", `{"issue": {"node_id": "I_1"}}`, []string{"issue:I_1"}, false},
		{github, "issue_comment.created", `{"issue": {"node_id": "PR_1", "pull_request": {"url": "u"}}}`, nil, false},
		{github, "pull_request.opened", `{"pull_request": {"node_id": "PR_1"}}`, nil, false},
		{github, "issues.opened", `{"issue": {}}`, nil, true},
		{github, "issues.opened", `{"issue": 1}`, nil, true},
		{jira, "jira:issue_deleted", `{"issue": {"id": "10001", "key": "PAY-1"}}`, []string{"issue:10001"}, false},
		{jira, "comment_created", `{"issue": {"id": "10001"}}`, []string{"issue:10001"}, false},
		{jira, "sprint_started", `{"sprint": {"id": 1}}`, nil, false},
		{jira, "jira:issue_updated", `{"issue": {"id": "../myself"}}`, nil, true},
		{"slack", "message", `{"issue": {"id": "10001"}}`, nil, false},
	} {
		s := newSource(t, &fakeGitHub{}, &fakeJira{})
		refs, err := s.Refs(core.Event{Source: c.source, Type: c.typ, Body: json.RawMessage(c.body)})
		var got []string
		for _, ref := range refs {
			if ref.Type != "Issue" {
				t.Errorf("%s: 유형 %s", c.typ, ref.Type)
			}
			got = append(got, ref.ID)
		}
		if !slices.Equal(got, c.want) || (err != nil) != c.fails {
			t.Errorf("%s %s: %q, %v", c.typ, c.body, got, err)
		}
		// 설정하지 않은 출처의 이벤트는 읽지 않음. 읽으면 쓰지 못할 객체가 재시도 자리를 채움
		s.trackers = nil
		if refs, err := s.Refs(core.Event{Source: c.source, Type: c.typ, Body: json.RawMessage(c.body)}); refs != nil || err != nil {
			t.Errorf("설정하지 않은 %s: %v, %v", c.source, refs, err)
		}
	}
}

func TestList(t *testing.T) {
	gh := &fakeGitHub{}
	j := &fakeJira{}
	for n := range 3 {
		gh.nodes = append(gh.nodes, gitHubNodeJSON(fmt.Sprintf("I_%d", n), n, "acme/api", "PUBLIC"))
		j.issues = append(j.issues, jiraIssueJSON(strconv.Itoa(n), fmt.Sprintf("PAY-%d", n)))
	}
	secured := jiraIssueJSON("9", "PAY-9")
	secured["fields"].(object)["security"] = object{"id": "10100"}
	j.issues = append(j.issues, secured, jiraIssueJSON("8", "OPS-8"))
	for _, mode := range []func(*Config){func(*Config) {}, cloud} {
		s := newSource(t, gh, j, mode)
		for container, want := range map[string]string{"acme/api": "I_0 I_1 I_2", "PAY": "0 1 2", "OPS": "8"} {
			name := jira
			if strings.Contains(container, "/") {
				name = github
			}
			var got []string
			for next, first := "", true; first || next != ""; first = false {
				page, after, err := s.trackers[name].list(t.Context(), container, next)
				if err != nil {
					t.Fatal(err)
				}
				for _, i := range page {
					got = append(got, i.id)
				}
				next = after
			}
			if strings.Join(got, " ") != want {
				t.Errorf("%s: %q, 기대값 %s", container, got, want)
			}
		}
		j.revoked = map[string]bool{"PAY": true}
		if _, _, err := s.trackers[jira].list(t.Context(), "PAY", ""); !errors.Is(err, errMissing) {
			t.Errorf("권한을 거둔 프로젝트: %v", err)
		}
		if _, _, err := s.trackers[github].list(t.Context(), "acme/web", ""); !errors.Is(err, errMissing) {
			t.Errorf("없는 저장소: %v", err)
		}
		j.revoked, j.expired = nil, true
		if _, _, err := s.trackers[jira].list(t.Context(), "PAY", ""); err == nil || errors.Is(err, errMissing) {
			t.Errorf("만료된 토큰: %v", err)
		}
		j.expired = false
	}
}

func TestNew_RejectsBadConfig(t *testing.T) {
	for name, edit := range map[string]func(*Config){
		"설정 없음":          func(c *Config) { *c = Config{} },
		"저장소 없음":         func(c *Config) { c.GitHubRepos = " , " },
		"저장소 와일드카드":      func(c *Config) { c.GitHubRepos = "acme/*" },
		"GitHub 토큰 없음":   func(c *Config) { c.GitHubTokenFile = "" },
		"빈 토큰":           func(c *Config) { c.JiraTokenFile = tokenFile(t, "") },
		"평문 주소":          func(c *Config) { c.JiraURL = "http://jira.example.com" },
		"주소 없음":          func(c *Config) { c.JiraURL = "" },
		"프로젝트 없음":        func(c *Config) { c.JiraProjects = "" },
		"공개 범위가 없는 프로젝트": func(c *Config) { c.JiraProjects = "PAY" },
		"모르는 공개 범위":      func(c *Config) { c.JiraProjects = "PAY=security" },
		"두 번 적은 프로젝트":    func(c *Config) { c.JiraProjects = "PAY=public,PAY=team:pay" },
	} {
		c := config(t, &fakeJira{})
		edit(&c)
		if _, err := New(c, nil); err == nil {
			t.Errorf("%s: 오류가 없음", name)
		}
	}
	for name, edit := range map[string]func(*Config){
		"GitHub만": func(c *Config) { c.JiraURL, c.JiraTokenFile, c.JiraProjects = "", "", "" },
		"Jira만":   func(c *Config) { c.GitHubRepos, c.GitHubTokenFile = "", "" },
	} {
		c := config(t, &fakeJira{})
		edit(&c)
		if s, err := New(c, nil); err != nil || len(s.trackers) != 1 {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// 이름이 바뀐 저장소는 없는 것으로 봄. 따라가면 수집하지 않는 저장소의 이슈가 들어옴.
func TestList_DoesNotFollowRenames(t *testing.T) {
	gh := &fakeGitHub{nodes: []object{gitHubNodeJSON("I_1", 1, "acme/renamed", "PRIVATE")}, moved: map[string]string{"acme/api": "acme/renamed"}}
	s := newSource(t, gh, &fakeJira{})
	if page, _, err := s.trackers[github].list(t.Context(), "acme/api", ""); !errors.Is(err, errMissing) {
		t.Errorf("이슈 %d개, %v", len(page), err)
	}
}

// 다음 쪽의 자리가 비었거나 그대로면 같은 쪽을 끝없이 읽지 않고 멈춤.
func TestList_RejectsRepeatedPage(t *testing.T) {
	for _, cursor := range []string{"", "1"} {
		gh := &fakeGitHub{reply: func(w http.ResponseWriter) {
			writeJSON(w, object{"data": object{"repository": object{"issues": object{
				"nodes": []object{}, "pageInfo": object{"hasNextPage": true, "endCursor": cursor},
			}}}})
		}}
		if _, next, err := newSource(t, gh, &fakeJira{}).trackers[github].list(t.Context(), "acme/api", "1"); err == nil {
			t.Errorf("GitHub의 다음 자리 %q: %q", cursor, next)
		}
	}
	j := &fakeJira{reply: func(w http.ResponseWriter, _ string) bool {
		writeJSON(w, object{"issues": []object{}, "nextPageToken": "1"})
		return true
	}}
	if _, next, err := newSource(t, &fakeGitHub{}, j, cloud).trackers[jira].list(t.Context(), "PAY", "1"); err == nil {
		t.Errorf("Jira의 다음 자리 %q", next)
	}
}

// 요청한 ID와 다른 이슈의 응답은 저장하지도 지우지도 않음.
func TestFetch_JiraRejectsOtherIssue(t *testing.T) {
	j := &fakeJira{reply: func(w http.ResponseWriter, _ string) bool {
		writeJSON(w, jiraIssueJSON("2", "PAY-2"))
		return true
	}}
	_, err := newSource(t, &fakeGitHub{}, j).Fetch(t.Context(), refOf("1"))
	if got, _ := outcomeOf(err); got != retry {
		t.Errorf("%v: %s", err, got)
	}
}
