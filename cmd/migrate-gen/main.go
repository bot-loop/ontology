// migrate-gen은 기준 커밋과 지금 폴더의 정의를 비교해 migrations/에 SQL 초안을 씀.
// 저장소 루트에서 실행함.
package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"ontology/defs"
	"ontology/migrate"
)

const schemaFile = "schema/ontology.v1.json"

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("migrate-gen", flag.ContinueOnError)
	flags.SetOutput(stderr)
	base := flags.String("base", "origin/main", "비교할 git 커밋. HEAD와 갈라진 지점의 정의를 읽음")
	name := flags.String("name", "", "만들 파일의 이름. NNNN_<이름>.sql")
	check := flags.Bool("check", false, "파일을 만들지 않고 초안의 SQL이 새 마이그레이션 파일에 있는지 확인")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() > 0 || (*name == "") != *check {
		_, _ = fmt.Fprintln(stderr, "migrate-gen [-base <커밋>] -name <이름> 또는 migrate-gen [-base <커밋>] -check로 씀")
		return 2
	}
	message, err := generate(*base, *name, *check)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "오류:", err)
		return 1
	}
	if _, err := fmt.Fprintln(stdout, message); err != nil {
		return 1
	}
	return 0
}

func generate(base, name string, check bool) (string, error) {
	schema, err := os.ReadFile(schemaFile)
	if err != nil {
		return "", err
	}
	v, err := defs.NewValidator(schema)
	if err != nil {
		return "", err
	}
	old, applied, err := readBase(v, base)
	if err != nil {
		return "", fmt.Errorf("기준 %s: %w", base, err)
	}
	here := os.DirFS(".")
	now, err := v.LoadSet(here)
	if err != nil {
		return "", err
	}
	files, err := migrate.ReadFiles(here)
	if err != nil {
		return "", err
	}
	added, err := migrate.Added(applied, files)
	if err != nil {
		return "", err
	}
	if check {
		if len(files) == 0 {
			return migrate.Dir + "/가 아직 없어 확인할 것이 없음", nil
		}
		if err := migrate.Check(old, now, applied, added); err != nil {
			return "", err
		}
		return "정의 차이의 SQL이 모두 있음", nil
	}
	if len(added) > 0 {
		return "", fmt.Errorf("기준에 없는 %s/%s가 이미 있음. 다시 만들려면 지우고 실행함", migrate.Dir, added[0].Name)
	}
	drafts, err := migrate.Draft(old, now, applied, name)
	if err != nil {
		return "", err
	}
	if len(drafts) == 0 {
		return "SQL로 바꿀 차이가 없음", nil
	}
	return write(drafts)
}

func write(drafts []migrate.File) (string, error) {
	if err := os.MkdirAll(migrate.Dir, 0o755); err != nil {
		return "", err
	}
	var paths []string
	for _, f := range drafts {
		path := filepath.Join(migrate.Dir, f.Name)
		if err := os.WriteFile(path, []byte(f.SQL), 0o644); err != nil {
			return "", err
		}
		paths = append(paths, path)
	}
	return strings.Join(paths, "\n"), nil
}

// readBase는 base와 HEAD가 갈라진 커밋의 정의와 마이그레이션을 읽음.
// 마이그레이션이 하나도 없는 커밋은 만든 표가 없으므로 빈 정의로 봄.
func readBase(v *defs.Validator, base string) (defs.Set, []migrate.File, error) {
	commit, err := git("merge-base", base, "HEAD")
	if err != nil {
		return defs.Set{}, nil, err
	}
	archive, err := git("archive", "--format=zip", strings.TrimSpace(string(commit)))
	if err != nil {
		return defs.Set{}, nil, err
	}
	var tree fs.FS
	if tree, err = zip.NewReader(bytes.NewReader(archive), int64(len(archive))); err != nil {
		return defs.Set{}, nil, err
	}
	applied, err := migrate.ReadFiles(tree)
	if err != nil || len(applied) == 0 {
		return defs.Set{}, nil, err
	}
	old, err := v.LoadSet(tree)
	return old, applied, err
}

func git(args ...string) ([]byte, error) {
	out, err := exec.Command("git", args...).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return nil, fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(string(exit.Stderr)))
	}
	return out, err
}
