package api

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bot-loop/bot-approval/reqauth"
	"gopkg.in/yaml.v3"

	"ontology/authz"
)

var _ Roles = (*authz.Decider)(nil)

const roleCheckPath = "/v1/authz/role-check"

// fakeRoles는 사람마다 정해진 역할이나 오류를 돌려줌. 기한이 없거나 1초보다 길면 오류.
type fakeRoles struct {
	held map[string]string
	fail error
	team string // 마지막으로 물은 팀
}

func (f *fakeRoles) Role(ctx context.Context, subject string, roles []string, team string) (string, error) {
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > time.Second {
		return "", errors.New("기한이 1초보다 김")
	}
	f.team = team
	if role := f.held[subject]; slices.Contains(roles, role) {
		return role, f.fail
	}
	return "", f.fail
}

func testKey(t *testing.T, pair string) reqauth.Key {
	t.Helper()
	key, err := reqauth.ParseKey(strings.Repeat(pair, 32))
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestRoleCheck(t *testing.T) {
	// 키가 있는 호출자만 403까지 감. 키 파일에 적지 못하는 bot-approval도 넣어 이름 검사를 봄
	keys := map[string][]reqauth.Key{
		"approval": {testKey(t, "0a")}, "bot-runtime": {testKey(t, "0b")}, "ontology-ui": {testKey(t, "0c")}, "bot-approval": {testKey(t, "0d")},
	}
	const ask = `{"subject": "person:123", "roles": ["security-approver", "admin"], "team": "team:payments"}`
	const denied = `{"allowed":false,"role":""}`
	padded := func(size int) string { return ask + strings.Repeat(" ", size-len(ask)) }
	documented := documentedStatuses(t)
	seen := map[int]bool{}
	for name, c := range map[string]struct {
		body   string
		caller string // 비면 approval
		key    string // 비면 호출자의 키
		tamper func(*http.Request)
		fail   error
		status int
		want   string
	}{
		"가진 역할이 있음":        {body: ask, status: 200, want: `{"allowed":true,"role":"security-approver"}`},
		"4KiB":             {body: padded(4 << 10), status: 200, want: `{"allowed":true,"role":"security-approver"}`},
		"가진 역할이 없음":        {body: `{"subject": "person:123", "roles": ["admin"], "team": ""}`, status: 200, want: denied},
		"모르는 사람":           {body: `{"subject": "person:9", "roles": ["admin"]}`, status: 200, want: denied},
		"JSON이 아님":         {body: `subject=person:123`, status: 400, want: `{"code":"bad_request"}`},
		"뒤에 남은 글":          {body: ask + `{}`, status: 400, want: `{"code":"bad_request"}`},
		"모르는 필드":           {body: `{"subject": "person:123", "roles": ["admin"], "allowed": true}`, status: 400, want: `{"code":"bad_request"}`},
		"겹친 필드":            {body: `{"subject": "person:9", "subject": "person:123", "roles": ["admin"]}`, status: 400, want: `{"code":"bad_request"}`},
		"모르는 역할":           {body: `{"subject": "person:123", "roles": ["security-approver", "owner"]}`, status: 400, want: `{"code":"bad_request"}`},
		"빈 roles":          {body: `{"subject": "person:123", "roles": []}`, status: 400, want: `{"code":"bad_request"}`},
		"빈 subject":        {body: `{"subject": "", "roles": ["admin"]}`, status: 400, want: `{"code":"bad_request"}`},
		"팀 없는 member":      {body: `{"subject": "person:123", "roles": ["member"]}`, status: 400, want: `{"code":"bad_request"}`},
		"서명이 없음":           {body: ask, tamper: func(r *http.Request) { r.Header.Del(reqauth.HeaderSignature) }, status: 401, want: `{"code":"unauthorized"}`},
		"다른 키의 서명":         {body: ask, key: "0b", status: 401, want: `{"code":"unauthorized"}`},
		"모르는 호출자":          {body: ask, caller: "other", key: "0a", status: 401, want: `{"code":"unauthorized"}`},
		"bot-approval의 서명": {body: ask, caller: "bot-approval", key: "0d", status: 403, want: `{"code":"wrong_caller"}`},
		"bot-runtime의 서명":  {body: ask, caller: "bot-runtime", key: "0b", status: 403, want: `{"code":"wrong_caller"}`},
		"ontology-ui의 서명":  {body: ask, caller: "ontology-ui", key: "0c", status: 403, want: `{"code":"wrong_caller"}`},
		"4KiB를 넘음":         {body: padded(4<<10 + 1), status: 413, want: `{"code":"too_large"}`},
		"DB에 닿지 못함":        {body: ask, fail: errors.New("db-secret-host 연결 실패"), status: 503, want: `{"code":"role_unavailable"}`},
		"기한을 넘김":           {body: ask, fail: context.DeadlineExceeded, status: 503, want: `{"code":"role_unavailable"}`},
		"행 보안이 없는 접속":      {body: ask, fail: authz.ErrUnprotected, status: 503, want: `{"code":"role_unavailable"}`},
	} {
		t.Run(name, func(t *testing.T) {
			caller, key := "approval", "0a"
			if c.caller != "" {
				caller = c.caller
			}
			if c.key != "" {
				key = c.key
			}
			r := httptest.NewRequest(http.MethodPost, roleCheckPath, strings.NewReader(c.body))
			reqauth.Sign(r, []byte(c.body), caller, testKey(t, key), time.Now())
			if c.tamper != nil {
				c.tamper(r)
			}
			var log bytes.Buffer
			roles := &fakeRoles{held: map[string]string{"person:123": "security-approver"}, fail: c.fail}
			w := httptest.NewRecorder()
			RoleCheck(roles, keys, slog.New(slog.NewJSONHandler(&log, nil))).ServeHTTP(w, r)
			if w.Code != c.status || w.Body.String() != c.want {
				t.Errorf("응답 %d %s, 기대값 %d %s", w.Code, w.Body, c.status, c.want)
			}
			if got := w.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type %q", got)
			}
			if logged := strings.Contains(log.String(), "역할을 확인하지 못함"); logged != (c.fail != nil) || logged && !strings.Contains(log.String(), c.fail.Error()) {
				t.Errorf("로그 %q", log.String())
			}
			if c.body == ask && c.status == 200 && roles.team != "team:payments" {
				t.Errorf("물은 팀 %q", roles.team)
			}
		})
		seen[c.status] = true
	}
	for status := range seen {
		if !documented[status] {
			t.Errorf("openapi.yaml에 없는 상태 %d", status)
		}
	}
	for status := range documented {
		if !seen[status] {
			t.Errorf("테스트하지 않은 상태 %d", status)
		}
	}
}

// documentedStatuses는 openapi.yaml에 적은 역할 확인 API의 상태.
func documentedStatuses(t *testing.T) map[int]bool {
	t.Helper()
	data, err := os.ReadFile("openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]struct {
			Post struct {
				Responses map[string]any `yaml:"responses"`
			} `yaml:"post"`
		} `yaml:"paths"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	statuses := map[int]bool{}
	for code := range doc.Paths[roleCheckPath].Post.Responses {
		status, err := strconv.Atoi(code)
		if err != nil {
			t.Fatal(err)
		}
		statuses[status] = true
	}
	return statuses
}
