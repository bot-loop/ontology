package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bot-loop/bot-approval/reqauth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"gopkg.in/yaml.v3"

	"ontology/authz"
	"ontology/defs"
)

var _ Subjects = (*authz.Decider)(nil)

var loadDefinitions = sync.OnceValues(func() (defs.Set, error) {
	schema, err := os.ReadFile("../schema/ontology.v1.json")
	if err != nil {
		return defs.Set{}, err
	}
	validator, err := defs.NewValidator(schema)
	if err != nil {
		return defs.Set{}, err
	}
	return validator.LoadSet(os.DirFS(".."))
})

func definitions(t *testing.T) defs.Set {
	t.Helper()
	set, err := loadDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	return set
}

// fakeSubjects는 주체를 정한 트랜잭션을 흉내 냄. rows는 질의가 돌려줄 행.
type fakeSubjects struct {
	rows  [][]any
	fail  error // As의 오류
	wait  bool  // ctx가 끝날 때까지 기다림
	calls int
	left  time.Duration // As를 부른 때 남은 기한
}

func (f *fakeSubjects) As(ctx context.Context, _ string, run func(pgx.Tx, authz.Subject) error) error {
	f.calls++
	if deadline, ok := ctx.Deadline(); ok {
		f.left = time.Until(deadline)
	}
	if f.wait {
		<-ctx.Done()
		return ctx.Err()
	}
	if f.fail != nil {
		return f.fail
	}
	return run(&fakeTx{rows: f.rows}, authz.Subject{})
}

type fakeTx struct {
	pgx.Tx
	rows [][]any
}

func (*fakeTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func (f *fakeTx) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return &fakeRows{rows: f.rows}, nil
}

type fakeRows struct {
	pgx.Rows
	rows [][]any
	at   int
}

func (r *fakeRows) Next() bool { r.at++; return r.at <= len(r.rows) }
func (*fakeRows) Close()       {}
func (*fakeRows) Err() error   { return nil }

func (r *fakeRows) Scan(to ...any) error {
	for i, value := range r.rows[r.at-1] {
		target := reflect.ValueOf(to[i]).Elem()
		switch {
		case value == nil:
			target.SetZero()
		case target.Kind() == reflect.Pointer:
			p := reflect.New(target.Type().Elem())
			p.Elem().Set(reflect.ValueOf(value))
			target.Set(p)
		default:
			target.Set(reflect.ValueOf(value))
		}
	}
	return nil
}

const queryPath = "/v1/query"

func signedQuery(t *testing.T, body string) *http.Request {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, queryPath, strings.NewReader(body))
	reqauth.Sign(r, []byte(body), queryCaller, testKey(t, "0c"), time.Now())
	return r
}

func queryKeys(t *testing.T) map[string][]reqauth.Key {
	t.Helper()
	return map[string][]reqauth.Key{queryCaller: {testKey(t, "0c")}, "bot-approval": {testKey(t, "0a")}, issueCaller: {testKey(t, "0d")}}
}

// send는 서명한 질의 하나의 상태와 본문.
func send(t *testing.T, subjects Subjects, body string) (int, string) {
	t.Helper()
	w := httptest.NewRecorder()
	Query(subjects, definitions(t), queryKeys(t), slog.New(slog.DiscardHandler)).ServeHTTP(w, signedQuery(t, body))
	return w.Code, w.Body.String()
}

func TestQuery(t *testing.T) {
	const subject, value = "person:hidden-subject", "hidden-value"
	const ask = `{"subject": "` + subject + `", "type": "Repo", "where": ["full_name=` + value + `"]}`
	const badRequest, unavailable = `{"code":"bad_request"}`, `{"code":"query_unavailable"}`
	observed := time.Date(2026, 12, 25, 12, 0, 0, 123456000, time.FixedZone("", 9*3600))
	padded := func(size int) string { return ask + strings.Repeat(" ", size-len(ask)) }
	tooMany := make([][]any, maxObjects+1)
	for i := range tooMany {
		tooMany[i] = []any{fmt.Sprintf("[%d]", i), int64(1), observed, false}
	}
	seen, codes := map[int]bool{}, map[string]bool{}
	for name, c := range map[string]struct {
		body   string // 비면 ask
		caller string // 비면 ontology-ui
		key    string // 비면 ontology-ui의 키
		tamper func(*http.Request)
		rows   [][]any
		fail   error
		status int
		want   string // reason이 붙으면 앞부분
	}{
		"객체": {rows: [][]any{{1, "repo:1", observed, false, `{"archived":null}`, "repo:1"}}, status: 200,
			want: `{"objects":[{"type":"Repo","id":"repo:1","observed_at":"2026-12-25T03:00:00.123456Z","stale":false,"properties":{"archived":null}}],"next":""}`},
		"객체가 없음": {rows: [][]any{{0, nil, nil, nil, "{}", nil}}, status: 200, want: `{"objects":[],"next":""}`},
		"세기": {body: `{"subject": "person:1", "type": "Repo", "count": []}`, rows: [][]any{{"[]", int64(0), nil, nil}}, status: 200,
			want: `{"counts":[{"values":[],"count":0,"observed_at":null,"stale":null}]}`},
		"64KiB":           {body: padded(64 << 10), rows: [][]any{{0, nil, nil, nil, "{}", nil}}, status: 200, want: `{"objects":[],"next":""}`},
		"JSON이 아님":        {body: "type=Repo", status: 400, want: badRequest},
		"뒤에 남은 글":         {body: ask + "{}", status: 400, want: badRequest},
		"모르는 필드":          {body: `{"subject": "person:1", "type": "Repo", "offset": 1}`, status: 400, want: badRequest},
		"겹친 필드":           {body: `{"subject": "person:1", "subject": "person:2", "type": "Repo"}`, status: 400, want: badRequest},
		"없는 유형":           {body: `{"subject": "person:1", "type": "Nothing"}`, status: 400, want: `{"code":"bad_request","reason":"없는 유형`},
		"DB가 값을 거부함":      {fail: &pgconn.PgError{Code: "22021", Message: value}, status: 400, want: badRequest},
		"서명이 없음":          {tamper: func(r *http.Request) { r.Header.Del(reqauth.HeaderSignature) }, status: 401, want: `{"code":"unauthorized"}`},
		"다른 키의 서명":        {key: "0a", status: 401, want: `{"code":"unauthorized"}`},
		"ontology-ui가 아님": {caller: "bot-approval", key: "0a", status: 403, want: `{"code":"wrong_caller"}`},
		"사람이 아님":          {body: `{"subject": "bot:1", "type": "Repo"}`, status: 403, want: `{"code":"unknown_subject"}`},
		"모르는 사람":          {fail: authz.ErrUnknownSubject, status: 403, want: `{"code":"unknown_subject"}`},
		"64KiB를 넘음":       {body: padded(64<<10 + 1), status: 413, want: `{"code":"too_large"}`},
		"다섯 단계":           {body: `{"subject": "person:1", "type": "Endpoint", "follow": [{"link": "calls", "depth": 5}]}`, status: 422, want: `{"code":"too_many_steps"}`},
		"객체가 1만을 넘음":      {rows: [][]any{{maxObjects + 1, nil, nil, nil, "{}", nil}}, status: 422, want: `{"code":"too_many_objects"}`},
		"세기의 줄이 1만을 넘음":   {body: `{"subject": "person:1", "type": "Repo", "count": ["id"]}`, rows: tooMany, status: 422, want: `{"code":"too_many_objects"}`},
		"DB에 닿지 못함":       {fail: errors.New("연결 실패"), status: 503, want: unavailable},
		"행 보안이 없는 접속":     {fail: authz.ErrUnprotected, status: 503, want: unavailable},
		"정의와 DB의 열이 다름":   {fail: &pgconn.PgError{Code: "42703", Message: "열이 없음"}, status: 503, want: unavailable},
		"DB가 시간 상한으로 멈춤":  {fail: &pgconn.PgError{Code: "57014", Message: "statement timeout"}, status: 504, want: `{"code":"query_timeout"}`},
		"고른 객체가 보이지 않게 됨": {rows: [][]any{{1, "repo:1", nil, nil, "{}", "repo:1"}}, status: 503, want: unavailable},
	} {
		t.Run(name, func(t *testing.T) {
			body := c.body
			if body == "" {
				body = ask
			}
			r := signedQuery(t, body)
			if c.caller != "" || c.key != "" {
				caller := queryCaller
				if c.caller != "" {
					caller = c.caller
				}
				reqauth.Sign(r, []byte(body), caller, testKey(t, c.key), time.Now())
			}
			if c.tamper != nil {
				c.tamper(r)
			}
			var log bytes.Buffer
			w := httptest.NewRecorder()
			Query(&fakeSubjects{rows: c.rows, fail: c.fail}, definitions(t), queryKeys(t), slog.New(slog.NewJSONHandler(&log, nil))).ServeHTTP(w, r)
			got := w.Body.String()
			if w.Code != c.status || got != c.want && (!strings.Contains(c.want, "reason") || !strings.HasPrefix(got, c.want)) {
				t.Errorf("응답 %d %s, 기대값 %d %s", w.Code, got, c.status, c.want)
			}
			if got := w.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type %q", got)
			}
			if logged := strings.Contains(log.String(), "질의하지 못함"); logged != (c.status >= 500) {
				t.Errorf("로그 %q", log.String())
			}
			if strings.Contains(log.String(), subject) || strings.Contains(log.String(), value) {
				t.Errorf("로그에 주체나 조건의 값이 있음: %s", &log)
			}
		})
		seen[c.status] = true
		code, _, _ := strings.Cut(strings.TrimPrefix(c.want, `{"code":"`), `"`)
		if c.status != 200 {
			codes[code] = true
		}
	}
	documented, documentedCodes := documentedQuery(t, queryPath, "post")
	if !maps.Equal(seen, documented) {
		t.Errorf("테스트한 상태 %v, openapi.yaml의 상태 %v", seen, documented)
	}
	for code := range codes {
		if !documentedCodes[code] {
			t.Errorf("openapi.yaml의 code에 %s가 없음", code)
		}
	}
}

// documentedQuery는 openapi.yaml에 적은 경로의 상태와 Error의 code.
func documentedQuery(t *testing.T, path, method string) (statuses map[int]bool, codes map[string]bool) {
	t.Helper()
	data, err := os.ReadFile("openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			Responses map[string]any `yaml:"responses"`
		} `yaml:"paths"`
		Components struct {
			Schemas struct {
				Error struct {
					Properties struct {
						Code struct {
							Enum []string `yaml:"enum"`
						} `yaml:"code"`
					} `yaml:"properties"`
				} `yaml:"Error"`
			} `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	statuses, codes = map[int]bool{}, map[string]bool{}
	for code := range doc.Paths[path][method].Responses {
		status, err := strconv.Atoi(code)
		if err != nil {
			t.Fatal(err)
		}
		statuses[status] = true
	}
	for _, code := range doc.Components.Schemas.Error.Properties.Code.Enum {
		codes[code] = true
	}
	return statuses, codes
}

func TestQueryStepLimit(t *testing.T) {
	const four = `{"link": "finding_on"}, {"link": "pr_in"}, {"link": "repo_owned_by"}, {"link": "member_of", "to": "Unit"}`
	for name, c := range map[string]struct {
		body string
		over bool
	}{
		"depth 4":           {`"type": "Endpoint", "follow": [{"link": "calls", "depth": 4}]`, false},
		"depth 5":           {`"type": "Endpoint", "follow": [{"link": "calls", "depth": 5}]`, true},
		"depth 4와 하나":       {`"type": "Endpoint", "follow": [{"link": "calls", "depth": 4}, {"link": "endpoint_of"}]`, true},
		"follow 넷":          {`"type": "Finding", "follow": [` + four + `]`, false},
		"follow 다섯":         {`"type": "Finding", "follow": [` + four + `, {"link": "member_of", "reverse": true, "to": "Team"}]`, true},
		"링크 조건 하나와 depth 3": {`"type": "Endpoint", "where": ["Service.name=a", "Service.tier=1"], "follow": [{"link": "calls", "depth": 3}]`, false},
		"링크 조건 하나와 depth 4": {`"type": "Endpoint", "where": ["Service.name=a"], "follow": [{"link": "calls", "depth": 4}]`, true},
		"닿은 객체의 링크 조건과 depth 4": {`"type": "Endpoint", "follow": [{"link": "calls", "depth": 4, "where": ["Service.name=a"]}]`, true},
		"세기의 depth 5":           {`"type": "Endpoint", "follow": [{"link": "calls", "depth": 5}], "count": []`, true},
	} {
		t.Run(name, func(t *testing.T) { stepLimit(t, c.body, c.over) })
	}
	// 상한이 없으면 끝나지 않는 요청이라 앞의 경우가 모두 통과한 뒤에 봄
	if !t.Failed() {
		stepLimit(t, `"type": "Endpoint", "follow": [{"link": "calls"}, {"link": "calls", "depth": 9223372036854775807}]`, true)
	}
}

func stepLimit(t *testing.T, body string, over bool) {
	t.Helper()
	subjects := &fakeSubjects{fail: errors.New("여기까지 옴")}
	status, got := send(t, subjects, `{"subject": "person:1", `+body+`}`)
	if over && (status != 422 || got != `{"code":"too_many_steps"}` || subjects.calls != 0) {
		t.Errorf("응답 %d %s, As %d번", status, got, subjects.calls)
	}
	if !over && (status != 503 || subjects.calls != 1) {
		t.Errorf("응답 %d %s, As %d번", status, got, subjects.calls)
	}
}

func TestQueryDeadline(t *testing.T) {
	const body = `{"subject": "person:1", "type": "Repo"}`
	subjects := &fakeSubjects{fail: errors.New("여기까지 옴")}
	send(t, subjects, body)
	if subjects.left < 9*time.Second || subjects.left > 10*time.Second {
		t.Errorf("남은 기한 %s", subjects.left)
	}
	w := httptest.NewRecorder()
	r := signedQuery(t, body)
	outer, cancel := context.WithTimeout(t.Context(), 5*time.Second) // 기한이 없어도 테스트가 멈추지 않게 함
	defer cancel()
	started := time.Now()
	queryWithin(50*time.Millisecond, &fakeSubjects{wait: true}, definitions(t), queryKeys(t), slog.New(slog.DiscardHandler)).ServeHTTP(w, r.WithContext(outer))
	if took := time.Since(started); w.Code != 504 || w.Body.String() != `{"code":"query_timeout"}` || took > 2*time.Second {
		t.Errorf("%s 만에 %d %s", took, w.Code, w.Body)
	}
}

// 부르는 쪽이 끊은 요청은 시간 상한이 아님.
func TestQueryCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w := httptest.NewRecorder()
	Query(&fakeSubjects{wait: true}, definitions(t), queryKeys(t), slog.New(slog.DiscardHandler)).
		ServeHTTP(w, signedQuery(t, `{"subject": "person:1", "type": "Repo"}`).WithContext(ctx))
	if w.Code != 503 {
		t.Errorf("응답 %d %s", w.Code, w.Body)
	}
}

func TestQueryRefusesPlan(t *testing.T) {
	set := definitions(t)
	other, err := newPlan(set, ask{Subject: "person:1", Type: "Issue"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := cursor{Query: other.hash, At: other.at, ID: "issue:1"}.encode()
	if err != nil {
		t.Fatal(err)
	}
	where := func(typ, c string) string { return fmt.Sprintf(`"type": %q, "where": [%q]`, typ, c) }
	cases := map[string]string{
		"빈 유형":            `"where": []`,
		"없는 유형":           `"type": "repo"`,
		"없는 링크":           `"type": "Repo", "follow": [{"link": "nothing"}]`,
		"반대 방향의 링크":       `"type": "Repo", "follow": [{"link": "pr_in"}]`,
		"갈 유형이 둘인 링크":     `"type": "Person", "follow": [{"link": "authored"}]`,
		"갈 수 없는 to":       `"type": "Person", "follow": [{"link": "authored", "to": "Repo"}]`,
		"유형이 다른 depth 2":  `"type": "PullRequest", "follow": [{"link": "pr_in", "depth": 2}]`,
		"음수 depth":        `"type": "Endpoint", "follow": [{"link": "calls", "depth": -1}]`,
		"두 번 건너는 조건":      where("PullRequest", "Repo.Team.name=a"),
		"이어지지 않은 유형의 조건":  where("PullRequest", "Alert.rule=a"),
		"없는 유형의 조건":       where("PullRequest", "Nothing.name=a"),
		"링크가 둘인 조건":       where("Repo", "Team.name=a"),
		"없는 속성":           where("Repo", "name=a"),
		"조건 묶음":           where("BotRun", "@failed"),
		"연산자가 없음":         where("Repo", "full_name"),
		"글자의 크기 비교":       where("Repo", "full_name>=a"),
		"목록의 크기 비교":       where("Repo", "topics>a"),
		"참거짓의 크기 비교":      where("Repo", "archived>false"),
		"참거짓이 아닌 값":       where("Repo", "archived=1"),
		"정수가 아닌 값":        where("PullRequest", "number=abc"),
		"넘치는 정수":          where("PullRequest", "number>9223372036854775808"),
		"수가 아닌 값":         where("BotRun", "cost_usd>NaN"),
		"값이 없는 크기 비교":     where("PullRequest", "number>"),
		"읽지 못하는 시각":       where("Commit", "committed_at>어제"),
		"시각이 붙은 날짜":       where("Issue", "due=2026-12-01T09:00"),
		"json 조건":         where("Alert", "reactions=a"),
		"빈 json 조건":       where("Alert", "reactions="),
		"json 정렬":         `"type": "Alert", "order": "reactions"`,
		"목록 정렬":           `"type": "Repo", "order": "-topics"`,
		"없는 속성의 정렬":       `"type": "Repo", "order": "name"`,
		"이름이 없는 정렬":       `"type": "Repo", "order": "-"`,
		"json 세기":         `"type": "Alert", "count": ["reactions"]`,
		"목록 세기":           `"type": "Repo", "count": ["topics"]`,
		"글자의 주":           `"type": "Repo", "count": ["full_name:week"]`,
		"모르는 묶음":          `"type": "Commit", "count": ["committed_at:hour"]`,
		"묶음 둘":            `"type": "CheckRun", "count": ["started_at:day", "completed_at:day"]`,
		"겹친 열":            `"type": "Repo", "count": ["archived", "archived"]`,
		"세기와 order":       `"type": "Repo", "count": [], "order": "id"`,
		"세기와 cursor":      `"type": "Repo", "count": [], "cursor": "a"`,
		"음수 limit":        `"type": "Repo", "limit": -1`,
		"1만을 넘는 limit":    `"type": "Repo", "limit": 10001`,
		"모르는 시간대":         `"type": "Repo", "time_zone": "Asia/Nowhere"`,
		"Local":           `"type": "Repo", "time_zone": "Local"`,
		"base64가 아닌 커서":   `"type": "Repo", "cursor": "*"`,
		"JSON이 아닌 커서":     `"type": "Repo", "cursor": "` + base64.RawURLEncoding.EncodeToString([]byte("a")) + `"`,
		"null 커서":         `"type": "Repo", "cursor": "` + base64.RawURLEncoding.EncodeToString([]byte("null")) + `"`,
		"다른 질의의 커서":       `"type": "Repo", "cursor": "` + foreign + `"`,
		"다른 주체의 커서":       `"subject": "person:2", "type": "Issue", "cursor": "` + foreign + `"`,
		"SQL을 넣은 이름":      where("Repo", `full_name" OR true --=a`),
		"SQL을 넣은 유형의 이름":  where("Repo", `Team" t.name=a`),
		"다시 읽는 순서가 바뀐 이름": `"type": "Repo", "order": "id DESC"`,
	}
	for typ, names := range map[string][]string{
		"Person": {"github_login", "slack_user_id", "jira_account_id", "markings", "source_version", "deleted_at"},
		"Repo":   {"markings", "source_version", "deleted_at"},
		// 같은 로그인을 authored로 이어진 객체에서 읽는 길
		"Commit":      {"author_login"},
		"PullRequest": {"author"},
	} {
		for _, name := range names {
			cases[typ+" "+name+"의 조건"] = where(typ, name+"=a")
			cases[typ+" "+name+"의 빈 값"] = where(typ, name+"=")
			cases[typ+" "+name+"의 정렬"] = fmt.Sprintf(`"type": %q, "order": %q`, typ, name)
			cases[typ+" "+name+"의 세기"] = fmt.Sprintf(`"type": %q, "count": [%q]`, typ, name)
		}
	}
	cases["링크 조건의 가림 속성"] = where("PullRequest", "Person.github_login=a")
	cases["링크 조건의 PR 작성자"] = where("Person", "PullRequest.author=a")
	cases["링크 조건의 커밋 작성자"] = where("Person", "Commit.author_login=a")
	cases["닿은 PR의 작성자 조건"] = `"type": "Person", "follow": [{"link": "authored", "to": "PullRequest", "where": ["author=a"]}]`
	cases["닿은 커밋의 작성자 조건"] = `"type": "Person", "follow": [{"link": "authored", "to": "Commit", "where": ["author_login=a"]}]`
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			subjects := &fakeSubjects{fail: errors.New("여기까지 옴")}
			if !strings.Contains(body, `"subject"`) {
				body = `"subject": "person:1", ` + body
			}
			status, got := send(t, subjects, "{"+body+"}")
			if status != 400 || !strings.HasPrefix(got, `{"code":"bad_request","reason":"`) || subjects.calls != 0 {
				t.Errorf("응답 %d %s, As %d번", status, got, subjects.calls)
			}
		})
	}
	// 거부한 까닭이 커서가 아니라 다른 것이면 위의 두 경우는 아무것도 보지 못함
	subjects := &fakeSubjects{fail: errors.New("여기까지 옴")}
	if status, got := send(t, subjects, `{"subject": "person:1", "type": "Issue", "limit": 7, "cursor": "`+foreign+`"}`); status != 503 || subjects.calls != 1 {
		t.Errorf("자기 질의의 커서: 응답 %d %s", status, got)
	}
}

// 뒤의 쪽은 7d 같은 상대 시각을 첫 쪽의 시각에서 셈.
func TestQueryCursorKeepsTime(t *testing.T) {
	set, q := definitions(t), ask{Subject: "person:1", Type: "Commit", Where: []string{"committed_at>=7d"}}
	first := time.Date(2026, 12, 25, 3, 0, 0, 123456789, time.UTC)
	p, err := newPlan(set, q, first)
	if err != nil {
		t.Fatal(err)
	}
	if q.Cursor, err = (cursor{Query: p.hash, At: p.at, ID: "commit:1@a"}).encode(); err != nil {
		t.Fatal(err)
	}
	p, err = newPlan(set, q, first.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	st, err := p.statement(authz.Subject{})
	if err != nil {
		t.Fatal(err)
	}
	if want := first.AddDate(0, 0, -7); !slices.ContainsFunc(st.args, func(arg any) bool { at, ok := arg.(time.Time); return ok && at.Equal(want) }) {
		t.Errorf("매개변수 %v에 %s가 없음", st.args, want)
	}
}

// 정책도 같은 규칙으로 거르므로 결과로는 드러나지 않음. 그래서 문장에서 봄.
func TestQueryPlanFilters(t *testing.T) {
	set := definitions(t)
	object := regexp.MustCompile(`(?:FROM|JOIN) "obj_[a-z_]+" (\w+)`)
	for name, c := range map[string]struct {
		ask  ask
		want int // 단계와 링크 조건이 읽는 객체 표의 수
	}{
		"유형만": {ask{Type: "Repo"}, 1},
		"단계와 링크 조건": {ask{Type: "PullRequest", Where: []string{"state=open", "Repo.full_name=a", "Finding.line>3"},
			Follow: []follow{{Link: "pr_contains", Where: []string{"committed_at>=7d", "CheckRun.status="}}}}, 5},
		"depth": {ask{Type: "Endpoint", Follow: []follow{{Link: "calls", Reverse: true, Depth: 3, Where: []string{"Service.tier=1"}}}}, 6},
		"세기":    {ask{Type: "Deploy", Where: []string{"Service.name=a"}, Follow: []follow{{Link: "deploy_includes"}}, Count: []string{"committed_at:week", "sha"}}, 3},
	} {
		t.Run(name, func(t *testing.T) {
			p, err := newPlan(set, c.ask, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			st, err := p.statement(authz.Subject{})
			if err != nil {
				t.Fatal(err)
			}
			// 고른 객체를 다시 읽는 자리는 이미 거른 ID만 봄
			steps, _, ok := strings.Cut(st.sql, ",\nfound AS")
			if c.ask.Count != nil {
				steps, _, ok = strings.Cut(st.sql, "\nSELECT json_build_array")
			}
			if !ok {
				t.Fatalf("단계를 나누지 못함: %s", st.sql)
			}
			found := 0
			for step := range strings.SplitSeq(steps, " AS MATERIALIZED (") {
				read := map[string]int{}
				for _, m := range object.FindAllStringSubmatch(step, -1) {
					read[m[1]]++
					found++
				}
				for alias, n := range read {
					filter := alias + ".deleted_at IS NULL AND " + authz.Subject{}.Filter(alias, 1)
					if got := strings.Count(step, filter); got != n {
						t.Errorf("%s를 %d번 읽고 %d번 거름: %s", alias, n, got, step)
					}
				}
			}
			if found != c.want {
				t.Errorf("객체 표 %d개, 기대값 %d: %s", found, c.want, steps)
			}
		})
	}
}

func TestQuerySubjectIsPerson(t *testing.T) {
	for _, subject := range []string{"bot:1", "team:a", "svc:reconcile-ops", "", "Person:1", " person:1"} {
		subjects := &fakeSubjects{rows: [][]any{{0, nil, nil, nil, "{}", nil}}}
		status, got := send(t, subjects, fmt.Sprintf(`{"subject": %q, "type": "Repo"}`, subject))
		if status != 403 || got != `{"code":"unknown_subject"}` || subjects.calls != 0 {
			t.Errorf("%q: 응답 %d %s, As %d번", subject, status, got, subjects.calls)
		}
	}
}

func TestQueryStaleCoversTypes(t *testing.T) {
	set := definitions(t)
	if got, want := slices.Sorted(maps.Keys(stillRead)), slices.Sorted(maps.Keys(set.Objects)); !slices.Equal(got, want) {
		t.Errorf("stale 표의 유형 %q, 정의의 유형 %q", got, want)
	}
	for name, reads := range stillRead {
		if got := stale(set.Objects[name]); reads != "false" && !strings.HasPrefix(got, "CASE WHEN "+reads) {
			t.Errorf("%s에 재대조 주기가 없음: %s", name, got)
		}
	}
}

func TestQueryIssueOwner(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("GET /v1/issues/{id}", IssueOwner(nil, definitions(t), queryKeys(t), slog.New(slog.DiscardHandler)))
	for name, c := range map[string]struct {
		id, caller, key, body string
		status                int
		want                  string
	}{
		"서명이 틀림":       {"issue:I_1", issueCaller, "0a", "", 401, `{"code":"unauthorized"}`},
		"approval이 아님": {"issue:I_1", "bot-approval", "0a", "", 403, `{"code":"wrong_caller"}`},
		"다른 유형의 ID":    {"repo:1", issueCaller, "0d", "", 404, `{"code":"unknown_issue"}`},
		"빈 ID":         {"issue:", issueCaller, "0d", "", 404, `{"code":"unknown_issue"}`},
		"모르는 글자":       {"issue:a%2Fb", issueCaller, "0d", "", 404, `{"code":"unknown_issue"}`},
		"줄바꿈":          {"issue:a%0A", issueCaller, "0d", "", 404, `{"code":"unknown_issue"}`},
		"4KiB를 넘는 본문":  {"issue:I_1", issueCaller, "0d", strings.Repeat(" ", 4<<10+1), 413, `{"code":"too_large"}`},
	} {
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/v1/issues/"+c.id, strings.NewReader(c.body))
			reqauth.Sign(r, []byte(c.body), c.caller, testKey(t, c.key), time.Now())
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			if w.Code != c.status || w.Body.String() != c.want {
				t.Errorf("응답 %d %s, 기대값 %d %s", w.Code, w.Body, c.status, c.want)
			}
		})
	}
	// 200과 503은 DB가 있어야 해 TestQueryPostgres/이슈_조회가 봄
	statuses, codes := documentedQuery(t, "/v1/issues/{id}", "get")
	if want := map[int]bool{200: true, 401: true, 403: true, 404: true, 413: true, 503: true}; !maps.Equal(statuses, want) {
		t.Errorf("openapi.yaml의 상태 %v", statuses)
	}
	if !codes["unknown_issue"] || !codes["issue_unavailable"] {
		t.Errorf("openapi.yaml의 code %v", codes)
	}
}
