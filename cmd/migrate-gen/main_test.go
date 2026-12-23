package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, name, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func runGit(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func commit(t *testing.T) {
	t.Helper()
	runGit(t, "add", "-A")
	runGit(t, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "x")
}

func setRepo(t *testing.T, properties string) {
	t.Helper()
	writeFile(t, "types/repo.yaml", "api_version: ontology.v1\nkind: object\nname: Repo\ndescription: d\nid_prefix: repo\n"+
		"common: {writer: action}\nproperties: {"+properties+"}\n")
}

// expect는 명령을 돌려 종료 코드와, 성공이면 표준 출력, 실패면 표준 오류에 든 글을 봄.
func expect(t *testing.T, code int, text string, args ...string) {
	t.Helper()
	var out, errs bytes.Buffer
	got := run(args, &out, &errs)
	said, quiet := out.String(), errs.String()
	if code != 0 {
		said, quiet = quiet, said
	}
	if got != code || !strings.Contains(said, text) || quiet != "" {
		t.Errorf("%v: 종료 코드 %d, 표준 출력 %q, 표준 오류 %q", args, got, out.String(), errs.String())
	}
}

const full, topics = "full_name: {type: string, writer: action}", "topics: {type: string, list: true, writer: action"

// 열 하나를 더하고, 쓰지 않는다고 표시하고, 지우는 PR 셋을 차례로 만듦.
func TestPullRequests(t *testing.T) {
	schema, err := os.ReadFile("../../schema/ontology.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	runGit(t, "init", "-q")
	writeFile(t, schemaFile, string(schema))
	setRepo(t, full)
	commit(t)

	// 기준에 정의가 있어도 마이그레이션이 없으면 표를 모두 만듦.
	expect(t, 0, "확인할 것이 없음", "-base", "HEAD", "-check")
	expect(t, 0, "migrations/0001_init.sql\n", "-base", "HEAD", "-name", "init")
	expect(t, 0, "모두 있음", "-base", "HEAD", "-check")
	expect(t, 1, "migrations/0001_init.sql가 이미 있음", "-base", "HEAD", "-name", "again")
	commit(t)
	expect(t, 0, "모두 있음", "-base", "HEAD^1", "-check")
	expect(t, 0, "차이가 없음", "-base", "HEAD", "-name", "none")

	setRepo(t, full+", "+topics+"}")
	expect(t, 1, `ADD COLUMN "topics" text[];`, "-base", "HEAD", "-check")
	expect(t, 0, "migrations/0002_topics.sql\n", "-base", "HEAD", "-name", "topics")
	commit(t)

	setRepo(t, full)
	expect(t, 1, "types/repo.yaml#/properties/topics: dropped_at_once", "-base", "HEAD", "-name", "drop")
	expect(t, 1, "dropped_at_once", "-base", "HEAD", "-check")

	setRepo(t, full+", "+topics+", deprecated: true}")
	expect(t, 0, "migrations/0003_unused.sql\n", "-base", "HEAD", "-name", "unused")
	commit(t)

	// 기준 브랜치가 앞서가도 갈라진 커밋과 비교함.
	runGit(t, "checkout", "-q", "-b", "ahead")
	setRepo(t, full+", "+topics+", deprecated: true}, stars: {type: int, writer: action}")
	expect(t, 0, "migrations/0004_stars.sql\n", "-base", "HEAD", "-name", "stars")
	commit(t)
	runGit(t, "checkout", "-q", "--detach", "HEAD^1")
	expect(t, 0, "모두 있음", "-base", "ahead", "-check")

	setRepo(t, full)
	expect(t, 0, "migrations/0004_drop_contract.sql\n", "-base", "HEAD", "-name", "drop")
	got, err := os.ReadFile("migrations/0004_drop_contract.sql")
	if err != nil {
		t.Fatal(err)
	}
	if text := string(got); !strings.HasPrefix(text, "-- bot-migrate: contract after=0003\n") ||
		!strings.HasSuffix(text, "\n\nALTER TABLE obj_repo DROP COLUMN \"topics\";\n") {
		t.Errorf("%q", text)
	}

	writeFile(t, "migrations/0001_init.sql", "SELECT 1;\n")
	expect(t, 1, "병합된 파일이 바뀌거나 없어짐", "-base", "HEAD", "-check")
	if err := os.RemoveAll("migrations"); err != nil {
		t.Fatal(err)
	}
	expect(t, 1, "병합된 파일이 바뀌거나 없어짐", "-base", "HEAD", "-check")
}

func TestErrors(t *testing.T) {
	expect(t, 1, schemaFile, "-check")
	t.Chdir("../..")
	expect(t, 1, "기준 no-such-ref: git merge-base", "-base", "no-such-ref", "-check")
	expect(t, 2, "로 씀")
	expect(t, 2, "로 씀", "-check", "-name", "x")
	expect(t, 2, "로 씀", "-check", "x")
	expect(t, 2, "-x", "-x")
}
