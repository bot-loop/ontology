// Package compat는 이전 버전을 새 스키마에서 돌리는 스크립트(run.sh)의 테스트임.
package compat

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func git(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestBase(t *testing.T) {
	script, err := os.ReadFile("base.sh")
	if err != nil {
		t.Fatal(err)
	}
	const file = "tools/compat/base-commit"
	commit := func(t *testing.T) string {
		git(t, "commit", "-q", "--allow-empty", "-m", "x")
		return git(t, "rev-parse", "HEAD")
	}
	for name, test := range map[string]struct {
		// setup은 커밋 넷(main 셋과 PR 하나)이 있는 저장소를 고치고 기대하는 커밋을 돌려줌. 실패해야 하면 오류에 든 글을 돌려줌
		setup func(t *testing.T, commits []string) (want, refusal string)
	}{
		"첫_릴리스_전에는_파일의_커밋": {func(t *testing.T, commits []string) (string, string) {
			writeFile(t, file, commits[1]+"\n")
			return commits[1], ""
		}},
		"가장_가까운_태그": {func(t *testing.T, commits []string) (string, string) {
			writeFile(t, file, commits[0]+"\n")
			git(t, "tag", "v0.1.0", commits[0])
			git(t, "tag", "-a", "-m", "x", "v0.2.0", commits[1])
			git(t, "tag", "nightly", commits[2])
			return commits[1], ""
		}},
		"릴리스한_커밋에서는_그_앞_태그": {func(t *testing.T, commits []string) (string, string) {
			git(t, "tag", "v0.1.0", commits[1])
			git(t, "tag", "v0.2.0", commits[3])
			return commits[1], ""
		}},
		"첫_릴리스한_커밋에서는_파일의_커밋": {func(t *testing.T, commits []string) (string, string) {
			writeFile(t, file, commits[1]+"\n")
			git(t, "tag", "v0.1.0", commits[3])
			return commits[1], ""
		}},
		"태그도_파일도_없음": {func(*testing.T, []string) (string, string) {
			return "", "릴리스 태그도 tools/compat/base-commit도 없음"
		}},
		"태그가_조상에_없음": {func(t *testing.T, commits []string) (string, string) {
			writeFile(t, file, commits[1]+"\n")
			git(t, "checkout", "-q", "-b", "release", commits[1])
			git(t, "commit", "-q", "--allow-empty", "-m", "release") // 같은 글이면 같은 초에 만든 commits[2]와 해시가 같아짐
			git(t, "tag", "v0.1.0")
			git(t, "checkout", "-q", "-")
			return "", "릴리스 태그가 HEAD의 조상에 없음"
		}},
		"PR_브랜치의_커밋": {func(t *testing.T, commits []string) (string, string) {
			writeFile(t, file, commits[3]+"\n")
			return "", "main에 없음"
		}},
		"빈_파일": {func(t *testing.T, _ []string) (string, string) {
			writeFile(t, file, "")
			return "", "main에 없음"
		}},
		"얕은_clone": {func(t *testing.T, commits []string) (string, string) {
			writeFile(t, file, commits[2]+"\n")
			git(t, "add", ".")
			commit(t)
			url := "file://" + git(t, "rev-parse", "--show-toplevel")
			t.Chdir(t.TempDir())
			git(t, "clone", "-q", "--depth", "3", url, ".")
			return "", "얕은 clone임"
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			git(t, "init", "-q")
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, "tools/compat/base.sh", string(script))
			git(t, "add", ".")
			want, refusal := test.setup(t, []string{commit(t), commit(t), commit(t), commit(t)})

			var errs strings.Builder
			cmd := exec.Command("tools/compat/base.sh")
			cmd.Stderr = &errs
			out, err := cmd.Output()
			if refusal != "" {
				if err == nil || len(out) != 0 || !strings.Contains(errs.String(), refusal) {
					t.Errorf("오류 %v, 표준 출력 %q, 표준 오류 %q", err, out, errs.String())
				}
				return
			}
			if err != nil || string(out) != want+"\n" {
				t.Errorf("오류 %v, 얻음 %q, 기대 %q, 표준 오류 %q", err, out, want, errs.String())
			}
		})
	}
}

// run.sh가 빼는 테스트와 base-commit이 문서에 적은 것과 같은지 봄. 한쪽만 고치면 빠진 테스트가 이유 없이 남음.
func TestDocument(t *testing.T) {
	read := func(name string) string {
		text, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	doc := read("../../docs/design/compat-ci.md")

	skip := regexp.MustCompile(`(?m)^skip='\^TestPostgres\$/\^\(([^()]+)\)\$'$`).FindStringSubmatch(read("run.sh"))
	if skip == nil {
		t.Fatal("run.sh에서 skip을 읽지 못함")
	}
	var listed []string
	for _, row := range regexp.MustCompile("(?m)^\\| `TestPostgres/([^`]+)` \\|").FindAllStringSubmatch(doc, -1) {
		listed = append(listed, row[1])
	}
	if skipped := strings.Split(skip[1], "|"); !slices.Equal(skipped, listed) {
		t.Errorf("run.sh가 빼는 테스트 %q, 문서의 표 %q", skipped, listed)
	}

	commit := regexp.MustCompile(`(?m)^- 지금 적은 커밋은 .*? ([0-9a-f]{7,40})\.`).FindStringSubmatch(doc)
	if commit == nil {
		t.Fatal("문서에서 base-commit의 커밋을 읽지 못함")
	}
	if base := read("base-commit"); !strings.HasPrefix(base, commit[1]) {
		t.Errorf("base-commit %q, 문서의 커밋 %q", base, commit[1])
	}
}
