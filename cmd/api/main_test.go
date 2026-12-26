package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bot-loop/bot-approval/reqauth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const nowhere = "postgres://ontology_api@127.0.0.1:1/ontology?sslmode=disable&pool_max_conns=50"

func keyOf(pair string) string { return strings.Repeat(pair, 32) }

func setKeys(t *testing.T, content string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "keys.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ONTOLOGY_CALLER_KEYS_FILE", path)
}

// setUp은 빠진 것이 없는 설정.
func setUp(t *testing.T) {
	t.Helper()
	t.Setenv("ONTOLOGY_API_LISTEN_ADDRESS", "127.0.0.1:0")
	t.Setenv("ONTOLOGY_API_DATABASE_URL", nowhere)
	t.Setenv("ONTOLOGY_ROLES_FILE", "../../authz/testdata/roles.json")
	t.Setenv("ONTOLOGY_DEFINITIONS_DIR", "../..")
	t.Setenv("ONTOLOGY_SLACK_WORKSPACE", "T0EXAMPLE")
	setKeys(t, `{"approval": ["`+keyOf("0a")+`"], "bot-runtime": ["`+keyOf("0e")+`"], "ontology-ui": ["`+keyOf("0c")+`", "`+keyOf("0d")+`"]}`)
}

func TestSettings(t *testing.T) {
	setUp(t)
	s, err := readSettings()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.keys["ontology-ui"]) != 2 || len(s.keys["approval"]) != 1 || len(s.set.Objects) == 0 || len(s.roles.Roles) == 0 {
		t.Errorf("읽은 설정 %+v", s)
	}
	for _, name := range []string{"ONTOLOGY_API_LISTEN_ADDRESS", "ONTOLOGY_API_DATABASE_URL", "ONTOLOGY_ROLES_FILE", "ONTOLOGY_CALLER_KEYS_FILE", "ONTOLOGY_SLACK_WORKSPACE"} {
		t.Run(name, func(t *testing.T) {
			setUp(t)
			t.Setenv(name, "")
			if _, err := readSettings(); err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("오류 %v", err)
			}
		})
	}
	t.Run("워크스페이스의 이름", func(t *testing.T) {
		setUp(t)
		t.Setenv("ONTOLOGY_SLACK_WORKSPACE", "acme")
		if _, err := readSettings(); err == nil || !strings.Contains(err.Error(), "ONTOLOGY_SLACK_WORKSPACE") {
			t.Errorf("오류 %v", err)
		}
	})
	t.Run("틀린 정의", func(t *testing.T) {
		setUp(t)
		t.Setenv("ONTOLOGY_DEFINITIONS_DIR", t.TempDir())
		if _, err := readSettings(); err == nil || !strings.Contains(err.Error(), "ONTOLOGY_DEFINITIONS_DIR") {
			t.Errorf("오류 %v", err)
		}
	})

	t.Run("호출자가 빠진 키 파일", func(t *testing.T) {
		setUp(t)
		setKeys(t, `{"approval": ["`+keyOf("0a")+`"]}`)
		if s, err := readSettings(); err != nil || len(s.keys) != 1 {
			t.Errorf("키 %v, 오류 %v", s.keys, err)
		}
	})
	secret := keyOf("ab")
	for name, content := range map[string]string{
		"JSON이 아님":    secret,
		"목록이 아님":      `{"approval": "` + secret + `"}`,
		"겹친 이름":       `{"approval": ["` + secret + `"], "approval": ["` + secret + `"]}`,
		"모르는 호출자":     `{"other": ["` + secret + `"]}`,
		"없앤 호출자":      `{"approval": ["` + secret + `"], "bot-approval": ["` + keyOf("cd") + `"]}`,
		"이름 자리에 적은 키": `{"` + secret + `": ["approval"]}`,
		"빈 목록":        `{"approval": []}`,
		"null":        `{"approval": null}`,
		"셋":           `{"approval": ["` + secret + `", "` + secret + `", "` + secret + `"]}`,
		"짧은 키":        `{"approval": ["` + secret[2:] + `"]}`,
		"16진이 아닌 글자":  `{"approval": ["` + secret[2:] + `zz"]}`,
		"둘째 키가 비어 있음": `{"approval": ["` + secret + `", ""]}`,
	} {
		t.Run(name, func(t *testing.T) {
			setUp(t)
			setKeys(t, content)
			_, err := readSettings()
			if err == nil || !strings.Contains(err.Error(), "ONTOLOGY_CALLER_KEYS_FILE") {
				t.Fatalf("오류 %v", err)
			}
			if strings.Contains(err.Error(), "abab") {
				t.Errorf("오류에 키가 있음: %v", err)
			}
		})
	}
}

func TestPools(t *testing.T) {
	setUp(t)
	s, err := readSettings()
	if err != nil {
		t.Fatal(err)
	}
	opened, err := openPools(t.Context(), s.database)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.close()
	if q, c := opened.queries.Config().MaxConns, opened.checks.Config().MaxConns; q != 6 || c != 4 {
		t.Errorf("상한 %d와 %d", q, c)
	}

	// 접속하려는 풀의 이름을 적고 거부함
	var dialed []string
	named := func(name string) *pgxpool.Pool {
		config, err := pgxpool.ParseConfig(nowhere)
		if err != nil {
			t.Fatal(err)
		}
		config.BeforeConnect = func(context.Context, *pgx.ConnConfig) error {
			dialed = append(dialed, name)
			return errors.New("접속하지 않음")
		}
		pool, err := pgxpool.NewWithConfig(t.Context(), config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		return pool
	}
	mux := routes(pools{named("queries"), named("checks")}, s, slog.New(slog.DiscardHandler))
	for _, c := range []struct{ method, path, caller, key, body, pool string }{
		{"POST", "/v1/query", "ontology-ui", "0d", `{"subject": "person:1", "type": "Repo"}`, "queries"},
		{"POST", "/v1/authz/role-check", "approval", "0a", `{"subject": "person:1", "roles": ["admin"]}`, "checks"},
		{"GET", "/v1/issues/issue:I_1=", "approval", "0a", "", "checks"},
		{"POST", "/v1/authz/room-check", "bot-runtime", "0e", `{"members": ["slack:T0EXAMPLE/U1"], "evidence": ["repo:1"]}`, "checks"},
		{"GET", "/readyz", "", "", "", "checks"},
	} {
		dialed = nil
		r := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
		if c.caller != "" {
			key, err := reqauth.ParseKey(keyOf(c.key))
			if err != nil {
				t.Fatal(err)
			}
			reqauth.Sign(r, []byte(c.body), c.caller, key, time.Now())
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if names := slices.Compact(dialed); w.Code != http.StatusServiceUnavailable || !slices.Equal(names, []string{c.pool}) {
			t.Errorf("%s: 상태 %d, 쓴 풀 %q", c.path, w.Code, names)
		}
	}
	for request, want := range map[string]int{"GET /v1/query": 405, "GET /v1/other": 404, "GET /healthz": 200} {
		method, path, _ := strings.Cut(request, " ")
		w := httptest.NewRecorder()
		if mux.ServeHTTP(w, httptest.NewRequest(method, path, nil)); w.Code != want {
			t.Errorf("%s: 상태 %d, 기대값 %d", request, w.Code, want)
		}
	}
}

func TestRun_StopsOnSignal(t *testing.T) {
	setUp(t)
	logs, stderr := io.Pipe()
	code := make(chan int, 1)
	go func() {
		code <- run(nil, stderr)
		_ = stderr.Close()
	}()
	lines := bufio.NewScanner(logs)
	if !lines.Scan() {
		t.Fatal("로그가 없음")
	}
	var started struct {
		Address string `json:"address"`
	}
	if err := json.Unmarshal(lines.Bytes(), &started); err != nil || started.Address == "" {
		t.Fatalf("첫 로그 %s: %v", lines.Text(), err)
	}
	go func() {
		for lines.Scan() { // 뒤의 로그가 서버를 막지 않게 비움
		}
	}()
	response, err := http.Get("http://" + started.Address + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Errorf("healthz %d", response.StatusCode)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-code:
		if got != 0 {
			t.Errorf("종료 코드 %d", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("신호를 받고 끝나지 않음")
	}
}

func TestRunFails(t *testing.T) {
	setUp(t)
	var stderr bytes.Buffer
	if code := run([]string{"serve"}, &stderr); code != 2 {
		t.Errorf("인자: 종료 코드 %d", code)
	}
	t.Setenv("ONTOLOGY_API_LISTEN_ADDRESS", "")
	if code := run(nil, &stderr); code != 1 || !strings.Contains(stderr.String(), "ONTOLOGY_API_LISTEN_ADDRESS") {
		t.Errorf("빠진 설정: 종료 코드 %d, %s", code, &stderr)
	}
}
