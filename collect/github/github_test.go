package github

import (
	"bufio"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"ontology/collect/core"
	"ontology/defs"
)

const (
	ontologyRepo = "R_kgDOWcgrvg"
	cliRepo      = "MDEwOlJlcG9zaXRvcnkyMTI2MTMwNDk=" // 새 형식이 나오기 전에 만든 저장소의 ID
)

var signer = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

// fakeGitHub은 녹화 응답을 돌려주는 전송. 토큰 발급은 스스로 답하고 나머지는 answer에 맡김.
type fakeGitHub struct {
	token  func() string // 비면 token.http
	answer func(call) string

	mu    sync.Mutex
	mints []string // 토큰을 요청한 JWT
	calls []call
}

type call struct {
	Method, URL, Bearer, Query string
	Variables                  map[string]any
}

func (f *fakeGitHub) RoundTrip(req *http.Request) (*http.Response, error) {
	c := call{Method: req.Method, URL: req.URL.String(), Bearer: strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")}
	if req.Body != nil {
		var body struct {
			Query     string
			Variables map[string]any
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		c.Query, c.Variables = body.Query, body.Variables
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.HasSuffix(c.URL, "/access_tokens") {
		f.mints = append(f.mints, c.Bearer)
		if f.token != nil {
			return response(req, f.token())
		}
		return response(req, mint(len(f.mints)))
	}
	f.calls = append(f.calls, c)
	return response(req, f.answer(c))
}

func response(req *http.Request, text string) (*http.Response, error) {
	return http.ReadResponse(bufio.NewReader(strings.NewReader(text)), req)
}

// recorded는 testdata의 응답. pairs는 strings.NewReplacer의 인자임.
func recorded(name string, pairs ...string) string {
	data, err := os.ReadFile(filepath.Join("testdata", name+".http"))
	if err != nil {
		panic(err)
	}
	return strings.NewReplacer(pairs...).Replace(string(data))
}

// mint는 지금부터 한 시간 쓰는 n번째 토큰.
func mint(n int, pairs ...string) string {
	return recorded("token", append([]string{"ghs_test", fmt.Sprintf("ghs_test%d", n), "2026-12-23T17:56:30Z", time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}, pairs...)...)
}

func reply(status int, headers, body string) string {
	return fmt.Sprintf("HTTP/1.1 %d %s\nDate: %s\n%s\n%s", status, http.StatusText(status), time.Now().UTC().Format(http.TimeFormat), headers, body)
}

func newSource(t *testing.T, fake *fakeGitHub) *Source {
	t.Helper()
	s, err := New(Config{
		AppID: "12345", InstallationID: "678", HTTP: fake,
		PrivateKey: pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(signer())}),
	})
	if err != nil {
		t.Fatal(err)
	}
	s.Person = func(_ context.Context, login string) (string, error) {
		return map[string]string{"octocat": "person:1"}[login], nil
	}
	return s
}

func answers(texts ...string) func(call) string {
	return func(call) string {
		text := texts[0]
		if len(texts) > 1 {
			texts = texts[1:]
		}
		return text
	}
}

func at(value string) time.Time {
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		panic(err)
	}
	return parsed
}

func ptr[T any](v T) *T { return &v }

type recordedEvent struct {
	Type string
	Body json.RawMessage
}

func recordedEvents(t *testing.T) []recordedEvent {
	t.Helper()
	data, err := os.ReadFile("testdata/events.json")
	if err != nil {
		t.Fatal(err)
	}
	var events []recordedEvent
	if err := json.Unmarshal(data, &events); err != nil {
		t.Fatal(err)
	}
	return events
}

func TestRefs(t *testing.T) {
	s := newSource(t, nil)
	want := map[string][]core.Ref{
		"repository.edited":   {{Type: "Repo", ID: "repo:" + ontologyRepo}},
		"push":                {{Type: "Repo", ID: "repo:" + ontologyRepo}, {Type: "Commit", ID: "commit:" + ontologyRepo + "@aa1a6ac4fc166ef904f112e64784566df6a932fe"}},
		"pull_request.closed": {{Type: "PullRequest", ID: "pr:" + ontologyRepo + "#74"}},
		"check_run.completed": {{Type: "CheckRun", ID: "check_run:CR_kwDOWcgrvs8AAAAk9P7__Q"}},
	}
	for _, e := range recordedEvents(t) {
		got, err := s.Refs(core.Event{Source: "github", Type: e.Type, Body: e.Body})
		if err != nil || !slices.Equal(got, want[e.Type]) {
			t.Errorf("%s: %v, %v. 기대값 %v", e.Type, got, err, want[e.Type])
		}
		delete(want, e.Type)
		if got, err := s.Refs(core.Event{Source: "jira", Type: e.Type, Body: e.Body}); err != nil || got != nil {
			t.Errorf("다른 출처의 %s: %v, %v", e.Type, got, err)
		}
	}
	if len(want) > 0 {
		t.Errorf("녹화에 없는 이벤트 %v", want)
	}
	repo := `"repository":{"node_id":"R_1","default_branch":"main"}`
	for name, c := range map[string]struct {
		typ, body string
		refs      []core.Ref
		fails     bool
	}{
		"다른 브랜치의 푸시": {"push", `{"ref":"refs/heads/main2","commits":[],` + repo + `}`, nil, false},
		"관계없는 이벤트":   {"issues.opened", `{` + repo + `}`, nil, false},
		"체크가 없는 이벤트": {"workflow_run.completed", `{` + repo + `}`, nil, false},
		"PR 번호가 없음":  {"pull_request.opened", `{` + repo + `}`, nil, true},
		"저장소 ID가 없음": {"repository.edited", `{"repository":{}}`, nil, true},
		"커밋 ID가 이상함": {"push", `{"commits":[{"id":"main","distinct":true}],` + repo + `}`, nil, true},
		"모양이 다른 본문":  {"push", `{"commits":1}`, nil, true},
	} {
		got, err := s.Refs(core.Event{Source: "github", Type: c.typ, Body: json.RawMessage(c.body)})
		if !slices.Equal(got, c.refs) || (err != nil) != c.fails {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}

func TestFetch(t *testing.T) {
	const head = "6511e82e41550706ca2ec89448304448cbd2a9d7"
	pull := func(change func(*core.Snapshot)) core.Snapshot {
		snap := core.Snapshot{
			System: "github", Version: at("2026-12-23T16:32:33Z"), Markings: []string{},
			Properties: map[string]any{
				"number": 74, "title": "inbox의 이벤트를 따라 출처를 다시 읽어 쓰는 수집기 골격을 추가합니다", "state": "merged", "draft": false,
				"author": "octocat", "base": "main", "head_sha": head, "merge_sha": "aa1a6ac4fc166ef904f112e64784566df6a932fe",
				"merged_at": ptr(at("2026-12-23T16:32:31Z")), "closed_at": ptr(at("2026-12-23T16:32:31Z")), "labels": []string{},
				"changed_paths_ref": "https://api.github.com/repos/bot-loop/ontology/pulls/74/files",
			},
			Links: []core.LinkSet{
				{Link: "authored", Incoming: true, Ends: ends("person:1")},
				{Link: "pr_in", Ends: ends("repo:" + ontologyRepo)},
				{Link: "pr_contains", Ends: ends("commit:" + ontologyRepo + "@" + head)},
				{Link: "pr_fixes", Ends: ends("issue:I_kwDOWcgrvs8AAAABq6rW-g")},
			},
		}
		change(&snap)
		return snap
	}
	check := func(change func(map[string]any)) core.Snapshot {
		snap := core.Snapshot{
			System: "github", Version: at("2026-12-23T15:55:52Z"), Markings: []string{},
			Properties: map[string]any{
				"name": "verify", "head_sha": head, "status": "completed", "conclusion": "success",
				"started_at": ptr(at("2026-12-23T15:57:03Z")), "completed_at": ptr(at("2026-12-23T15:58:29Z")),
				"attempt": 1, "workflow_ref": ".github/workflows/ci.yml",
			},
			Links: []core.LinkSet{{Link: "check_for", Ends: ends("commit:" + ontologyRepo + "@" + head)}},
		}
		change(snap.Properties)
		return snap
	}
	repo := func(change func(*core.Snapshot)) core.Snapshot {
		reviewers := []string{
			"pkg/cmd/codespace/", "internal/codespaces/", "pkg/cmd/attestation/", "pkg/cmd/release/verify/", "pkg/cmd/release/verify-asset/",
			"pkg/cmd/release/shared/", "test/integration/attestation-cmd", "pkg/cmd/attestation/verification/embed/tuf-repo.github.com/",
			"pkg/cmd/skills/", "internal/skills/",
		}
		pattern := func(team string, list []string) core.LinkEnd {
			return core.LinkEnd{ID: team, Props: map[string]any{"pattern": list}}
		}
		snap := core.Snapshot{
			System: "github", Version: at("2026-12-23T16:44:18Z"), Markings: []string{},
			Properties: map[string]any{
				"full_name": "cli/cli", "default_branch": "trunk", "visibility": "public", "archived": false,
				"topics": []string{"cli", "git", "github-api-v4", "golang"}, "codeowners_sha": "193195340ff57b4cb5cd92cc05ba9e33d7cfcd02",
			},
			Links: []core.LinkSet{{Link: "repo_owned_by", Ends: ends("team:code-reviewers")}, {Link: "path_owned_by", Ends: []core.LinkEnd{
				pattern("team:code-reviewers", reviewers), pattern("team:codespaces", reviewers[:2]), pattern("team:package-security", reviewers[2:7]),
				pattern("team:skills", reviewers[8:]), pattern("team:tuf-root-reviewers", reviewers[7:8]),
			}}},
		}
		change(&snap)
		return snap
	}
	same := func(*core.Snapshot) {}
	const (
		prRef     = "PullRequest pr:" + ontologyRepo + "#74"
		commitRef = "Commit commit:" + ontologyRepo + "@aa1a6ac4fc166ef904f112e64784566df6a932fe"
		checkRef  = "CheckRun check_run:CR_kwDOWcgrvs8AAAAk9P7__Q"
		repoRef   = "Repo repo:" + cliRepo
	)
	commit := core.Snapshot{
		System: "github", Version: at("2026-12-23T16:32:31Z"), Markings: []string{},
		Properties: map[string]any{
			"sha": "aa1a6ac4fc166ef904f112e64784566df6a932fe", "author_login": "octocat", "committed_at": at("2026-12-23T16:32:31Z"),
			"message_title": "inbox의 이벤트를 따라 출처를 다시 읽어 쓰는 수집기 골격을 추가합니다 (#74)",
			"paths_ref":     "https://api.github.com/repos/bot-loop/ontology/commits/aa1a6ac4fc166ef904f112e64784566df6a932fe",
		},
		Links: []core.LinkSet{{Link: "authored", Incoming: true, Ends: ends("person:1")}},
	}
	for name, c := range map[string]struct {
		ref     string
		replies []string
		want    core.Snapshot
	}{
		"저장소": {repoRef, []string{recorded("repo")}, repo(same)},
		"비공개 저장소": {repoRef, []string{recorded("repo", `"PUBLIC"`, `"PRIVATE"`)}, repo(func(s *core.Snapshot) {
			s.Markings, s.Properties["visibility"] = []string{"repo:" + cliRepo}, "private"
		})},
		"빈 저장소": {repoRef, []string{recorded("repo", `"defaultBranchRef":{"name":"trunk"}`, `"defaultBranchRef":null`, `"dotgithub":{`, `"dotgithub":null,"other":{`)}, repo(func(s *core.Snapshot) {
			s.Properties["default_branch"], s.Properties["codeowners_sha"] = nil, nil
			s.Links = []core.LinkSet{{Link: "repo_owned_by"}, {Link: "path_owned_by"}}
		})},
		"병합된 PR": {prRef, []string{recorded("pull")}, pull(same)},
		"사내 저장소의 PR": {prRef, []string{recorded("pull", `"PUBLIC"`, `"INTERNAL"`)}, pull(func(s *core.Snapshot) {
			s.Markings = []string{"repo:" + ontologyRepo}
		})},
		"커밋이 두 쪽인 PR": {prRef, []string{
			recorded("pull", `"hasNextPage":false`, `"hasNextPage":true`),
			recorded("pull", head+`"}}],`, strings.Repeat("a", 40)+`"}}],`, `"title":"`, `"title":"두 번째 쪽 `),
		}, pull(func(s *core.Snapshot) {
			s.Links[2].Ends = ends("commit:"+ontologyRepo+"@"+head, "commit:"+ontologyRepo+"@"+strings.Repeat("a", 40))
		})},
		"열린 PR": {prRef, []string{recorded("pull", "MERGED", "OPEN", `"2026-12-23T16:32:31Z"`, "null", `{"oid":"aa1a6ac4fc166ef904f112e64784566df6a932fe"}`, "null", `{"__typename":"User","login":"octocat"}`, "null")},
			pull(func(s *core.Snapshot) {
				maps.Copy(s.Properties, map[string]any{"state": "open", "merged_at": (*time.Time)(nil), "closed_at": (*time.Time)(nil), "merge_sha": nil, "author": nil})
				s.Links = s.Links[1:] // 지워진 계정
			})},
		"모르는 사람의 PR": {prRef, []string{recorded("pull", "octocat", "stranger")}, pull(func(s *core.Snapshot) {
			s.Properties["author"], s.Links = "stranger", s.Links[1:]
		})},
		"커밋": {commitRef, []string{recorded("commit", `(#74)"`, `(#74)\n\n본문"`)}, commit},
		"체크": {checkRef, []string{recorded("check")}, check(func(map[string]any) {})},
		"도는 체크": {checkRef, []string{recorded("check", "COMPLETED", "IN_PROGRESS", `"SUCCESS"`, "null", `"2026-12-23T15:58:29Z"`, "null")}, check(func(p map[string]any) {
			p["status"], p["conclusion"], p["completed_at"] = "in_progress", nil, (*time.Time)(nil)
		})},
		"다른 앱의 체크": {checkRef, []string{recorded("check", `"workflowRun":{`, `"workflowRun":null,"other":{`)}, check(func(p map[string]any) {
			p["attempt"], p["workflow_ref"] = nil, nil
		})},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := fetch(t, c.ref, c.replies...)
			for _, set := range got.Links {
				slices.SortFunc(set.Ends, func(a, b core.LinkEnd) int { return strings.Compare(a.ID, b.ID) })
			}
			for _, set := range c.want.Links {
				slices.SortFunc(set.Ends, func(a, b core.LinkEnd) int { return strings.Compare(a.ID, b.ID) })
			}
			if err != nil || !reflect.DeepEqual(got, c.want) {
				t.Errorf("%v\n받은 값 %s\n기대값 %s", err, show(t, got), show(t, c.want))
			}
		})
	}
}

func fetch(t *testing.T, ref string, replies ...string) (core.Snapshot, error) {
	t.Helper()
	typ, id, _ := strings.Cut(ref, " ")
	return newSource(t, &fakeGitHub{answer: answers(replies...)}).Fetch(t.Context(), core.Ref{Type: typ, ID: id})
}

func show(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestFetch_BotAuthor(t *testing.T) {
	got, err := fetch(t, "PullRequest pr:"+cliRepo+"#15420", recorded("pull-bot"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Properties["author"] != "dependabot[bot]" || !reflect.DeepEqual(got.Properties["labels"], []string{"dependencies", "github_actions"}) || got.Links[0].Link != "pr_in" {
		t.Errorf("봇의 PR %s", show(t, got))
	}
}

// 재실행한 워크플로의 첫 시도에서 돈 체크. GraphQL의 runAttempt는 마지막 시도인 2임.
func TestFetch_Attempt(t *testing.T) {
	const ref = "CheckRun check_run:CR_kwDOWczNvM8AAAAk9PokGQ"
	got, err := fetch(t, ref, recorded("check-rerun"), recorded("job"))
	if err != nil || got.Properties["attempt"] != 1 {
		t.Errorf("시도 %v, %v", got.Properties["attempt"], err)
	}
	got, err = fetch(t, ref, recorded("check-rerun"), reply(404, "", `{"message":"Not Found"}`))
	if err != nil || got.Properties["attempt"] != nil {
		t.Errorf("지워진 실행의 시도 %v, %v", got.Properties["attempt"], err)
	}
}

func TestFetch_Errors(t *testing.T) {
	const (
		prRef     = "PullRequest pr:" + ontologyRepo + "#99999"
		commitRef = "Commit commit:" + ontologyRepo + "@0000000000000000000000000000000000000001"
	)
	for name, c := range map[string]struct {
		ref, reply    string
		gone, invalid bool
	}{
		"없는 저장소":        {"Repo repo:R_kgDOAAAAAA", recorded("repo-missing"), true, false},
		"없는 PR":         {prRef, recorded("pull-missing"), true, false},
		"없는 커밋":         {commitRef, recorded("commit-missing"), true, false},
		"다른 유형의 ID":     {"Repo repo:I_kwDOWcgrvs8AAAABq6rW-g", reply(200, "", `{"data":{"node":{}}}`), false, true},
		"모양이 다른 ID":     {"PullRequest pr:acme/api#1", "", false, true},
		"다른 수집기의 유형":    {"Issue issue:1", "", false, true},
		"잘린 CODEOWNERS": {"Repo repo:" + cliRepo, recorded("repo", `"isTruncated":false`, `"isTruncated":true`), false, true},
		"권한 없음":         {prRef, reply(200, "", `{"data":{"node":null},"errors":[{"type":"FORBIDDEN","path":["node"],"message":"Resource not accessible by integration"}]}`), false, false},
		"안쪽의 없는 값":      {prRef, recorded("pull-missing", `"path":["node","pullRequest"]`, `"path":["node","pullRequest","author"]`), false, false},
		"인증 실패":         {prRef, reply(401, "", `{"message":"Bad credentials"}`), false, false},
		"REST의 404":     {prRef, reply(404, "", `{"message":"Not Found"}`), false, false},
		"서버 오류":         {prRef, reply(502, "", `<html>`), false, false},
	} {
		_, err := fetch(t, c.ref, c.reply)
		if err == nil || errors.Is(err, core.ErrGone) != c.gone || errors.Is(err, core.ErrInvalid) != c.invalid {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// 빠뜨린 속성에는 옛 값이 남으므로 정의에서 이 수집기가 쓰는 속성과 링크를 모두 채우는지 봄.
func TestFetch_FillsDefinition(t *testing.T) {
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
	links := map[string]bool{}
	for typ, c := range map[string]struct{ id, file string }{
		"Repo":        {"repo:" + cliRepo, "repo"},
		"PullRequest": {"pr:" + ontologyRepo + "#74", "pull"},
		"Commit":      {"commit:" + ontologyRepo + "@aa1a6ac4fc166ef904f112e64784566df6a932fe", "commit"},
		"CheckRun":    {"check_run:CR_kwDOWcgrvs8AAAAk9P7__Q", "check"},
	} {
		got, err := fetch(t, typ+" "+c.id, recorded(c.file))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(c.id, set.Objects[typ].IDPrefix+":") {
			t.Errorf("%s의 ID %s. 정의의 접두사 %s", typ, c.id, set.Objects[typ].IDPrefix)
		}
		var want []string
		for name, property := range set.Objects[typ].Properties {
			common := slices.Contains([]string{"id", "source_system", "source_version", "observed_at", "deleted_at", "markings"}, name)
			if !common && property.Writer == "source:github" {
				want = append(want, name)
			}
		}
		if filled := slices.Sorted(maps.Keys(got.Properties)); !slices.Equal(filled, slices.Sorted(slices.Values(want))) {
			t.Errorf("%s: 채운 속성 %v, 정의 %v", typ, filled, want)
		}
		for _, link := range got.Links {
			links[link.Link] = true
		}
	}
	for name, link := range set.Links {
		if (link.Writer == "source:github") != links[name] {
			t.Errorf("링크 %s: 정의의 쓰는 쪽 %s, 수집기가 씀 %t", name, link.Writer, links[name])
		}
	}
}

func TestOwners(t *testing.T) {
	base, paths := owners(`# 기본 소유
* @acme/first @acme/second
* @Acme/Platform @someone other@example.com # 뒤의 줄이 덮음
/api @acme/api @other/team @someone
/docs/ @someone
/my\ dir/ @acme/api
/api @acme/api
/free
`, "acme")
	if want := ends("team:platform"); !reflect.DeepEqual(base, want) {
		t.Errorf("기본 소유 %v, 기대값 %v", base, want)
	}
	if want := []core.LinkEnd{{ID: "team:api", Props: map[string]any{"pattern": []string{"/api", "/my dir/"}}}}; !reflect.DeepEqual(paths, want) {
		t.Errorf("경로 소유 %v, 기대값 %v", paths, want)
	}
	if base, _ := owners("* @acme/platform\n* @someone\n", "acme"); base != nil {
		t.Errorf("팀이 없는 줄이 덮은 뒤의 기본 소유 %v", base)
	}
}

func TestToken_RefusesWritePermission(t *testing.T) {
	for name, c := range map[string]struct {
		permissions []string
		want        string
	}{
		"쓰기":    {[]string{`"contents":"read"`, `"contents":"write"`}, "contents=write"},
		"관리":    {[]string{`"metadata":"read"`, `"metadata":"read","organization_hooks":"admin"`}, "organization_hooks=admin"},
		"권한 없음": {[]string{`"checks":"read",`, ""}, "checks 읽기 권한이 없음"},
		"빈 응답":  {[]string{`"permissions"`, `"other"`}, "읽기 권한이 없음"},
	} {
		fake := &fakeGitHub{token: func() string { return mint(1, c.permissions...) }, answer: answers(recorded("pull"))}
		s := newSource(t, fake)
		for range 2 { // 거부한 토큰을 다음에 쓰지 않는지
			_, err := s.Fetch(t.Context(), core.Ref{Type: "PullRequest", ID: "pr:" + ontologyRepo + "#74"})
			if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "ghs_") {
				t.Errorf("%s: %v", name, err)
			}
		}
		if len(fake.calls) > 0 {
			t.Errorf("%s: 거부한 토큰으로 %d번 부름", name, len(fake.calls))
		}
	}
}

func TestToken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		revoked := ""
		fake := &fakeGitHub{}
		fake.answer = func(c call) string {
			if c.Bearer == revoked {
				return reply(401, "", `{"message":"Bad credentials"}`)
			}
			return recorded("check")
		}
		s := newSource(t, fake)
		get := func() error {
			_, err := s.Fetch(t.Context(), core.Ref{Type: "CheckRun", ID: "check_run:CR_1"})
			return err
		}
		for _, step := range []struct {
			after time.Duration
			token string
		}{{0, "ghs_test1"}, {54 * time.Minute, "ghs_test1"}, {time.Minute, "ghs_test2"}} {
			time.Sleep(step.after)
			if err := get(); err != nil {
				t.Fatal(err)
			}
			if used := fake.calls[len(fake.calls)-1].Bearer; used != step.token {
				t.Errorf("%s 뒤의 토큰 %s, 기대값 %s", step.after, used, step.token)
			}
		}
		revoked = "ghs_test2"
		if err := get(); !hasStatus(err, http.StatusUnauthorized) || errors.Is(err, core.ErrGone) {
			t.Errorf("폐기된 토큰: %v", err)
		}
		if err := get(); err != nil || len(fake.mints) != 3 {
			t.Errorf("다시 부르기 %v, 발급 %d번", err, len(fake.mints))
		}
		checkJWT(t, fake.mints[2])
	})
}

func checkJWT(t *testing.T, jwt string) {
	t.Helper()
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("JWT %q", jwt)
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&signer().PublicKey, crypto.SHA256, digest[:], signature); err != nil {
		t.Error(err)
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var claims struct {
		Iat, Exp int64
		Iss      string
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	if claims.Iss != "12345" || claims.Iat >= now || claims.Exp <= now || claims.Exp-now > 600 { // GitHub의 상한 10분
		t.Errorf("JWT의 값 %+v, 지금 %d", claims, now)
	}
}

func TestNew_RejectsBadKey(t *testing.T) {
	pkcs8, err := x509.MarshalPKCS8PrivateKey(signer())
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		key []byte
		ok  bool
	}{
		"PKCS8":     {pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}), true},
		"빈 파일":      {nil, false},
		"PEM이 아님":   {[]byte("secret"), false},
		"다른 PEM 내용": {pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("secret")}), false},
	} {
		_, err := New(Config{PrivateKey: c.key})
		if (err == nil) != c.ok || err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRateLimit(t *testing.T) {
	// 녹화에 없는 응답. GitHub 문서 「Rate limits」의 헤더와 문구
	reset := func(d time.Duration) string { return fmt.Sprintf("X-RateLimit-Reset: %d\n", time.Now().Add(d).Unix()) }
	for name, c := range map[string]struct {
		reply func() string
		wait  time.Duration
	}{
		"Retry-After": {func() string {
			return reply(403, "Retry-After: 90\n", `{"message":"You have exceeded a secondary rate limit"}`)
		}, 90 * time.Second},
		"다 쓴 REST": {func() string { return reply(403, "X-RateLimit-Remaining: 0\n"+reset(20*time.Minute), `{}`) }, 20*time.Minute + time.Second},
		"다 쓴 GraphQL": {func() string {
			return reply(200, "X-RateLimit-Remaining: 0\n"+reset(10*time.Minute), `{"errors":[{"type":"RATE_LIMITED"}]}`)
		}, 10*time.Minute + time.Second},
		"헤더 없는 429":   {func() string { return reply(429, "", ``) }, time.Minute},
		"헤더 없는 2차 제한": {func() string { return reply(403, "", `{"message":"You have exceeded a secondary rate limit."}`) }, time.Minute},
		"200으로 온 2차 제한": {func() string {
			return reply(200, "", `{"errors":[{"message":"You have exceeded a secondary rate limit."}]}`)
		}, time.Minute},
		"200의 Retry-After": {func() string {
			return reply(200, "Retry-After: 30\n", `{"errors":[{"message":"You have exceeded a secondary rate limit."}]}`)
		}, 30 * time.Second},
		"점검 중": {func() string { return reply(503, "Retry-After: 120\n", ``) }, 2 * time.Minute},
		"시계가 다른 서버": {func() string {
			ahead := time.Now().Add(3 * time.Hour)
			return fmt.Sprintf("HTTP/1.1 403 Forbidden\nDate: %s\nX-RateLimit-Remaining: 0\nX-RateLimit-Reset: %d\n\n", ahead.UTC().Format(http.TimeFormat), ahead.Add(5*time.Minute).Unix())
		}, 5*time.Minute + time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fake := &fakeGitHub{answer: answers(c.reply(), recorded("check"))}
				s := newSource(t, fake)
				ref := core.Ref{Type: "CheckRun", ID: "check_run:CR_1"}
				limited := func(wait time.Duration, calls int) {
					t.Helper()
					_, err := s.Fetch(t.Context(), ref)
					var later *core.RetryAfterError
					if !errors.As(err, &later) || later.Wait != wait || len(fake.calls) != calls {
						t.Errorf("%v, 부른 횟수 %d. 기대값 %s, %d", err, len(fake.calls), wait, calls)
					}
				}
				limited(c.wait, 1)
				time.Sleep(c.wait - time.Second)
				limited(time.Second, 1) // 풀리기 전에는 GitHub을 부르지 않음
				time.Sleep(time.Second)
				if _, err := s.Fetch(t.Context(), ref); err != nil || len(fake.calls) != 2 {
					t.Errorf("풀린 뒤: %v, 부른 횟수 %d", err, len(fake.calls))
				}
			})
		})
	}
}

// 마지막 한 번이 성공하면 그 값을 쓰고, 한도가 다시 찰 때까지 그 자원만 부르지 않음.
func TestRateLimit_LastCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := &fakeGitHub{}
		fake.answer = func(c call) string {
			if c.Method == http.MethodGet {
				return reply(200, fmt.Sprintf("X-RateLimit-Remaining: 0\nX-RateLimit-Reset: %d\n", time.Now().Add(time.Hour).Unix()), `{"run_attempt":1}`)
			}
			return recorded("check-rerun")
		}
		s := newSource(t, fake)
		if got, err := s.Fetch(t.Context(), core.Ref{Type: "CheckRun", ID: "check_run:CR_1"}); err != nil || got.Properties["attempt"] != 1 {
			t.Fatalf("%v, %v", got.Properties, err)
		}
		_, err := s.Fetch(t.Context(), core.Ref{Type: "CheckRun", ID: "check_run:CR_1"})
		var later *core.RetryAfterError
		if !errors.As(err, &later) || later.Wait != time.Hour+time.Second {
			t.Errorf("REST를 다 쓴 뒤: %v", err)
		}
		methods := []string{}
		for _, c := range fake.calls {
			methods = append(methods, c.Method)
		}
		if want := []string{"POST", "GET", "POST"}; !slices.Equal(methods, want) { // GraphQL은 계속 부름
			t.Errorf("부른 요청 %v, 기대값 %v", methods, want)
		}
	})
}

// 2차 제한은 자원을 가리지 않으므로 GraphQL이 받은 제한에 REST도 멈춤.
func TestRateLimit_SecondaryStopsAll(t *testing.T) {
	for name, headers := range map[string]string{"헤더 있음": "Retry-After: 60\n", "헤더 없음": ""} {
		fake := &fakeGitHub{answer: answers(reply(403, headers, `{"message":"You have exceeded a secondary rate limit"}`), recorded("list-repos"))}
		s := newSource(t, fake)
		var later *core.RetryAfterError
		if _, err := s.Fetch(t.Context(), core.Ref{Type: "CheckRun", ID: "check_run:CR_1"}); !errors.As(err, &later) {
			t.Errorf("%s: GraphQL %v", name, err)
		}
		err := s.List(t.Context(), "Repo", time.Time{}, func(core.Ref) error { return nil })
		if !errors.As(err, &later) || len(fake.calls) != 1 {
			t.Errorf("%s: REST %v, 부른 횟수 %d", name, err, len(fake.calls))
		}
	}
}

// 한도와 관계없는 403은 기다려도 풀리지 않으므로 다른 객체까지 멈추지 않음.
func TestRateLimit_NotPermission(t *testing.T) {
	fake := &fakeGitHub{answer: answers(reply(403, "X-RateLimit-Remaining: 4000\n", `{"message":"Resource not accessible by integration"}`), recorded("check"))}
	s := newSource(t, fake)
	_, err := s.Fetch(t.Context(), core.Ref{Type: "CheckRun", ID: "check_run:CR_1"})
	var later *core.RetryAfterError
	if !hasStatus(err, http.StatusForbidden) || errors.As(err, &later) {
		t.Errorf("권한 오류: %v", err)
	}
	if _, err := s.Fetch(t.Context(), core.Ref{Type: "CheckRun", ID: "check_run:CR_1"}); err != nil {
		t.Errorf("다음 호출: %v", err)
	}
}

func TestList(t *testing.T) {
	const second = "https://api.github.com/repositories/1504193470/commits?per_page=100&page=2"
	since := time.Date(2026, 12, 23, 23, 30, 0, 0, time.FixedZone("KST", 9*3600))
	fake := &fakeGitHub{}
	fake.answer = func(c call) string {
		switch strings.TrimPrefix(c.URL, "https://api.github.com") {
		case "/installation/repositories?per_page=100":
			return recorded("list-repos")
		case "/repos/bot-loop/ontology/pulls?state=open&per_page=100":
			return recorded("list-pulls")
		case "/repos/bot-loop/ontology/commits?per_page=100&since=2026-12-23T14:30:00Z":
			return recorded("list-commits", "X-Ratelimit-Limit", "Link: <"+second+`>; rel="next", <`+second+`>; rel="last"`+"\nX-Ratelimit-Limit")
		case strings.TrimPrefix(second, "https://api.github.com"):
			return reply(200, `Link: <https://api.github.com/first>; rel="first"`+"\n", `[{"sha":"`+strings.Repeat("a", 40)+`"}]`)
		case "/repos/bot-loop/ontology/commits/2a679fea324df508838972b783b18cdb8e22e824/check-runs?per_page=100":
			return recorded("list-checks")
		}
		return reply(404, "", `{}`)
	}
	s := newSource(t, fake)
	list := func(typ string) (ids []string, err error) {
		err = s.List(t.Context(), typ, since, func(ref core.Ref) error {
			if ref.Type != typ || !idShapes[typ].MatchString(ref.ID) {
				t.Errorf("%s의 목록에 %+v", typ, ref)
			}
			ids = append(ids, ref.ID)
			return nil
		})
		return ids, err
	}
	for typ, want := range map[string][]string{
		"Repo":        {"repo:" + ontologyRepo},
		"PullRequest": {"pr:" + ontologyRepo + "#76"},
		"CheckRun":    {"check_run:CR_kwDOWcgrvs8AAAAk9W-Tig", "check_run:CR_kwDOWcgrvs8AAAAk9W-P6w", "check_run:CR_kwDOWcgrvs8AAAAk9W-N-A"},
	} {
		if got, err := list(typ); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %v, %v. 기대값 %v", typ, got, err, want)
		}
	}
	commits, err := list("Commit")
	if err != nil || len(commits) < 2 || commits[0] != "commit:"+ontologyRepo+"@8779112ee4d6b4ca6292e3aafd06f4bea3eaaea8" ||
		commits[len(commits)-1] != "commit:"+ontologyRepo+"@"+strings.Repeat("a", 40) {
		t.Errorf("Commit: %v, %v", commits, err)
	}
	if _, err := list("Issue"); err == nil {
		t.Error("다른 수집기의 유형을 받음")
	}

	normal := fake.answer
	fake.answer = func(c call) string {
		if strings.Contains(c.URL, "/ontology/commits?") {
			return reply(409, "", `{"message":"Git Repository is empty."}`)
		}
		return normal(c)
	}
	if got, err := list("Commit"); err != nil || got != nil {
		t.Errorf("커밋이 없는 저장소: %v, %v", got, err)
	}
	// 목록을 끝까지 읽지 못하면 오류. 읽은 데까지를 전부로 여기면 안 됨
	for name, next := range map[string]string{
		"둘째 쪽의 오류": "https://api.github.com/missing",
		"다른 서버":    "https://api.github.com.example.com/x",
	} {
		fake.answer = func(c call) string {
			if strings.Contains(c.URL, "/installation/") {
				return recorded("list-repos", "X-Ratelimit-Limit", "Link: <"+next+`>; rel="next"`+"\nX-Ratelimit-Limit")
			}
			return normal(c)
		}
		if _, err := list("Repo"); err == nil {
			t.Errorf("%s를 오류 없이 끝냄", name)
		}
		if last := fake.calls[len(fake.calls)-1].URL; strings.Contains(last, "example.com") {
			t.Errorf("다른 서버로 토큰을 보냄: %s", last)
		}
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// 동시에 보낸 두 호출에서 긴 제한이 먼저 오고 짧은 제한이 뒤에 와도 긴 쪽까지 기다림.
func TestRateLimit_ConcurrentKeepsLongest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSource(t, nil)
		var sent atomic.Int32
		s.client.http.Transport = transport(func(req *http.Request) (*http.Response, error) {
			after, seconds := time.Second, 600
			if sent.Add(1) == 2 {
				after, seconds = 2*time.Second, 60
			}
			time.Sleep(after)
			return response(req, reply(429, fmt.Sprintf("Retry-After: %d\n", seconds), ``))
		})
		call := func() error {
			_, err := s.client.send(t.Context(), resourceREST, http.MethodGet, "https://api.github.com/x", "token", nil, &struct{}{})
			return err
		}
		var both sync.WaitGroup
		for range 2 {
			both.Go(func() { _ = call() })
		}
		both.Wait()
		var later *core.RetryAfterError
		// 긴 제한은 1초에 받았고 지금은 2초임
		if err := call(); !errors.As(err, &later) || later.Wait != 599*time.Second || sent.Load() != 2 {
			t.Errorf("%v, 부른 횟수 %d", err, sent.Load())
		}
	})
}

// 16MiB를 넘는 응답은 잘라 읽지 않고 거부함.
func TestSend_LimitsBody(t *testing.T) {
	for size, ok := range map[int]bool{16 << 20: true, 16<<20 + 1: false} {
		body := "{}" + strings.Repeat(" ", size-2) // 잘라 읽어도 JSON으로는 읽힘
		s := newSource(t, &fakeGitHub{answer: answers(reply(200, "", body))})
		_, err := s.client.send(t.Context(), resourceREST, http.MethodGet, "https://api.github.com/x", "token", nil, &struct{}{})
		if (err == nil) != ok {
			t.Errorf("%d바이트: %v", size, err)
		}
	}
}

// 사람 계정이 아닌 글쓴이는 로그인이 사람의 것과 같아도 연결하지 않음.
func TestAuthored_OnlyUsers(t *testing.T) {
	s := newSource(t, nil)
	for typ, want := range map[string]int{"User": 1, "Bot": 0, "Organization": 0, "Mannequin": 0} {
		links, err := s.authored(t.Context(), &actor{Typename: typ, Login: "octocat"})
		if err != nil || len(links) != want {
			t.Errorf("%s: %v, %v", typ, links, err)
		}
	}
}
