package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLintTypes(t *testing.T) {
	var out, errs bytes.Buffer
	if code := cli([]string{"lint", "types"}, &out, &errs, testNow); code != 0 || errs.Len() != 0 ||
		out.String() != "객체 유형 24개, 링크 유형 27개 통과\n" {
		t.Errorf("lint types 종료 코드 = %d, 표준 출력 = %q, 표준 오류 = %q", code, out.String(), errs.String())
	}
	for _, args := range [][]string{{"lint"}, {"lint", "actions"}, {"lint", "types", "x"}, {"-d", "x", "lint", "types"}} {
		var out, errs bytes.Buffer
		if code := cli(args, &out, &errs, testNow); code != 1 || out.Len() != 0 {
			t.Errorf("%v 종료 코드 = %d, 표준 출력 = %q", args, code, out.String())
		}
	}
}

func TestLintTypesRejectsLinkWithoutEnd(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"types/repo.yaml": "api_version: ontology.v1\nkind: object\nname: Repo\ndescription: d\nid_prefix: repo\n" +
			"common: {writer: source:github}\nproperties: {full_name: {type: string, writer: source:github}}\n",
		"links/pr_in.yaml": "api_version: ontology.v1\nkind: link\nname: pr_in\ndescription: d\nwriter: source:github\n" +
			"ends: [{from: [PullRequest], to: [Repo], cardinality: many_to_one}]\n",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	var out, errs bytes.Buffer
	code := cli([]string{"lint", "types"}, &out, &errs, testNow)
	if code != 1 || out.Len() != 0 || !strings.Contains(errs.String(), "links/pr_in.yaml#/ends/0/from/0: unknown_type") {
		t.Errorf("종료 코드 = %d, 표준 출력 = %q, 표준 오류 = %q", code, out.String(), errs.String())
	}
}
