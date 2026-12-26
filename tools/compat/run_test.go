package compat

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// run.sh가 부르는 명령의 흉내. go test의 출력은 TEST_OUTPUT이고, 부른 패키지를 TEST_ARGS에 적음.
var stubs = map[string]string{
	"docker": `case $1 in run) echo c ;; port) echo 127.0.0.1:5432 ;; esac`,
	"psql":   ``,
	// 진짜 서버를 찾지 않음
	"pg_isready": ``,
	"go": `case $1 in
install) mkdir -p "$GOBIN"; printf '#!/bin/sh\n' >"$GOBIN/migrate"; chmod +x "$GOBIN/migrate" ;;
test) echo "$*" >"$TEST_ARGS"; echo "$TEST_OUTPUT" ;;
esac`,
}

// 건너뛴 테스트와 integration 테스트가 없는 이전 버전을 거부하는지 봄.
func TestRun(t *testing.T) {
	scripts := map[string]string{}
	for _, name := range []string{"base.sh", "run.sh"} {
		text, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		scripts["tools/compat/"+name] = string(text)
	}
	const tagged = "//go:build integration\n\npackage x\n"
	for name, test := range map[string]struct {
		source, output, refusal string
	}{
		"통과":             {source: tagged, output: "--- PASS: TestX (0.00s)"},
		"건너뛴_테스트":        {source: tagged, output: "    --- SKIP: TestX/y (0.00s)", refusal: "건너뛴 테스트가 있음"},
		"integration_없음": {source: "package x\n", refusal: "이전 버전에 integration 테스트가 없음"},
	} {
		t.Run(name, func(t *testing.T) {
			bin, args := t.TempDir(), filepath.Join(t.TempDir(), "args")
			for command, body := range stubs {
				writeFile(t, filepath.Join(bin, command), "#!/bin/sh\n"+body+"\n")
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("TEST_ARGS", args)
			t.Setenv("TEST_OUTPUT", test.output)

			t.Chdir(t.TempDir())
			git(t, "init", "-q")
			files := map[string]string{"store/x_test.go": test.source, "migrations/0001_x.sql": "", "internal/pgtest/pgtest.go": ""}
			for file, text := range scripts {
				files[file] = text
			}
			for file, text := range files {
				if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
					t.Fatal(err)
				}
				writeFile(t, file, text)
			}
			git(t, "add", ".")
			git(t, "commit", "-q", "-m", "base")
			writeFile(t, "tools/compat/base-commit", git(t, "rev-parse", "HEAD")+"\n")
			git(t, "add", ".")
			git(t, "commit", "-q", "-m", "next")

			out, err := exec.Command("tools/compat/run.sh").CombinedOutput()
			if test.refusal != "" {
				if err == nil || !strings.Contains(string(out), test.refusal) {
					t.Errorf("오류 %v, 원함 %q\n%s", err, test.refusal, out)
				}
			} else if err != nil {
				t.Errorf("오류 %v\n%s", err, out)
			}
			// 테스트가 없으면 go test를 부르지 않고, 있으면 그 패키지를 넘김
			called, err := os.ReadFile(args)
			if ran := err == nil && strings.HasSuffix(strings.TrimSpace(string(called)), " ./store"); ran != (test.source == tagged) {
				t.Errorf("go test 인자 %q, %v", called, err)
			}
		})
	}
}
