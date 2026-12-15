package main

import (
	"bufio"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// readmeCommand는 README의 코드 블록에서 뽑은 bin/ontology 명령 하나다. line은 README의 줄 번호다.
type readmeCommand struct {
	line int
	args []string
}

// readmeCommands는 README의 ``` 블록 안에서 "bin/ontology "나 "$ bin/ontology "로 시작하는 줄을 명령 인자로 나눈다.
// 자리표시자 <저널>과 <프로젝트>/.factory/journal.db는 journal로, ~/projects는 root로 바꾼다.
// 작은따옴표 밖의 # 뒤는 주석이고, |, ;, &, >, < 앞까지가 ontology의 인자다(셸의 파이프와 리다이렉션).
func readmeCommands(t *testing.T, readme, journal, root string) []readmeCommand {
	t.Helper()
	f, err := os.Open(readme)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var found []readmeCommand
	inBlock := false
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if strings.HasPrefix(line, "```") {
			inBlock = !inBlock
			continue
		}
		rest, ok := strings.CutPrefix(strings.TrimPrefix(line, "$ "), "bin/ontology ")
		if !inBlock || !ok {
			continue
		}
		rest = strings.NewReplacer("<프로젝트>/.factory/journal.db", journal, "<저널>", journal, "~/projects", root).Replace(rest)
		args, err := shellWords(rest)
		if err != nil {
			t.Errorf("README.md:%d: %v: %s", n, err, line)
			continue
		}
		found = append(found, readmeCommand{n, args})
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return found
}

// shellWords는 셸이 나누듯 s를 낱말로 나눈다. 작은따옴표만 다루고 따옴표 밖의 #, |, ;, &, >, <에서 멈춘다.
func shellWords(s string) ([]string, error) {
	var words []string
	var word strings.Builder
	inWord, quoted := false, false
	for _, r := range s {
		switch {
		case quoted && r == '\'':
			quoted = false
		case quoted:
			word.WriteRune(r)
		case r == '\'':
			quoted, inWord = true, true
		case r == ' ' || r == '\t':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		case strings.ContainsRune("|;&><", r) || (r == '#' && !inWord):
			if inWord {
				words = append(words, word.String())
			}
			return words, nil
		case r == '"' || r == '\\' || r == '$' || r == '`':
			return nil, errors.New("작은따옴표 밖의 \", \\, $, `는 이 하네스가 읽지 않습니다")
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	if quoted {
		return nil, errors.New("닫히지 않은 작은따옴표")
	}
	if inWord {
		words = append(words, word.String())
	}
	return words, nil
}

// README의 코드 블록에 적은 bin/ontology 명령을 고정 픽스처(두 프로젝트의 저널)에 그대로 돌려 오류 없이 끝나는지 본다.
// 출력은 견주지 않는다. README의 출력 예시는 실제 저널에서 다른 날에 찍은 것이다. -fail의 결과 있음(종료 코드 3)은 오류가 아니다.
func TestReadmeExamplesRun(t *testing.T) {
	root := newProjects(t)
	journal := filepath.Join(root, "alpha", ".factory", "journal.db")
	commands := readmeCommands(t, "README.md", journal, root)
	// README의 형식이 바뀌어 명령을 하나도 못 찾고 통과하는 것을 막는다. 2026-12-14에 README에서 찾은 명령은 111개다.
	if len(commands) < 100 {
		t.Fatalf("README에서 찾은 명령이 %d개뿐입니다", len(commands))
	}
	t.Logf("README에서 찾은 명령 %d개", len(commands))
	for _, c := range commands {
		if err := run(c.args, new(bytes.Buffer), quiet(), testNow); err != nil && !errors.Is(err, errFound) {
			t.Errorf("README.md:%d: ontology %s: %v", c.line, strings.Join(c.args, " "), err)
		}
	}
}

func TestShellWords(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []string
	}{
		{"-d x list run 'started_at>=7d'  # 주석", []string{"-d", "x", "list", "run", "started_at>=7d"}},
		{"q used-pages since=90d | tail -n +2", []string{"q", "used-pages", "since=90d"}},
		{"-fail q waiting; echo $?", []string{"-fail", "q", "waiting"}},
		{"list context 'started_at>=90d' > pages.txt", []string{"list", "context", "started_at>=90d"}},
		{"count run outcome 'outcome!=' x#y", []string{"count", "run", "outcome", "outcome!=", "x#y"}},
		{"list run 'a b'c", []string{"list", "run", "a bc"}},
		{"list run & x", []string{"list", "run"}},
		{"list run < f", []string{"list", "run"}},
	} {
		got, err := shellWords(c.in)
		if err != nil || strings.Join(got, "\x00") != strings.Join(c.want, "\x00") {
			t.Errorf("shellWords(%q) = %q, 오류 = %v", c.in, got, err)
		}
	}
	for _, bad := range []string{"list run 'x", `list run "x"`, "list run $X", "list run `x`", `list run a\ b`} {
		if _, err := shellWords(bad); err == nil {
			t.Errorf("shellWords(%q)가 오류 없이 끝남", bad)
		}
	}
}
