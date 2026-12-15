package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// version은 스키마 파일과 저널 없이 JSON 계약의 판 번호를 낸다.
func TestVersionPrintsJSONContract(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "없는 스키마.yaml")
	var out, errs bytes.Buffer
	if code := cli([]string{"-s", missing, "version"}, &out, &errs, testNow); code != 0 || errs.Len() != 0 {
		t.Fatalf("version 종료 코드 = %d, 표준 오류 = %q", code, errs.String())
	}
	if !regexp.MustCompile(`^ontology \S+ json_contract=1\n$`).MatchString(out.String()) {
		t.Errorf("version = %q", out.String())
	}

	out.Reset()
	if code := cli([]string{"-s", missing, "-json", "version"}, &out, &errs, testNow); code != 0 || errs.Len() != 0 {
		t.Fatalf("-json version 종료 코드 = %d, 표준 오류 = %q", code, errs.String())
	}
	var v struct {
		Version  string `json:"version"`
		Contract int    `json:"json_contract"`
	}
	if err := json.Unmarshal(out.Bytes(), &v); err != nil || v.Contract != 1 || v.Version == "" ||
		strings.Count(out.String(), "\n") != 1 {
		t.Errorf("-json version = %q, 오류 = %v", out.String(), err)
	}

	for _, bad := range [][]string{{"version", "x"}, {"-csv", "version"}} {
		if code := cli(append([]string{"-s", missing}, bad...), new(bytes.Buffer), new(bytes.Buffer), testNow); code != 1 {
			t.Errorf("%v 종료 코드 = %d", bad, code)
		}
	}
}

// -json을 준 명령이 오류로 끝나면 표준 오류에 {"error": ...} 한 줄만 쓰고 종료 코드는 1이다. 표준 출력은 비어 있다.
func TestJSONErrorIsOneLine(t *testing.T) {
	one := newJournal(t, journalDDL)
	missing := filepath.Join(t.TempDir(), "없는 저널.db")
	for _, args := range [][]string{
		{"-json", "-d", missing, "list", "run"},
		{"-json", "-d", one, "list", "run", "nope=1"},
		{"-json", "-d", one, "check"},
		{"-json", "-d", one, "nope"},
		{"-json", "list", "run"},
		{"-json", "-nope", "list", "run"},
		{"-json", "-d", one, "q", "nope"},
		{"-json", "-d", one, "-wide", "count", "run", "task_id,outcome"},
	} {
		var out, errs bytes.Buffer
		code := cli(args, &out, &errs, testNow)
		want := run(args, new(bytes.Buffer), testNow)
		var got map[string]string
		if code != 1 || out.Len() != 0 || strings.Count(errs.String(), "\n") != 1 || want == nil ||
			json.Unmarshal(errs.Bytes(), &got) != nil || len(got) != 1 || got["error"] != want.Error() {
			t.Errorf("%v 종료 코드 = %d, 표준 출력 = %q, 표준 오류 = %q", args, code, out.String(), errs.String())
		}
	}

	// 결과 있음(3)은 오류가 아니라서 표준 오류에 아무것도 쓰지 않는다.
	var out, errs bytes.Buffer
	if code := cli([]string{"-json", "-fail", "-d", one, "list", "run"}, &out, &errs, testNow); code != 3 || errs.Len() != 0 ||
		!strings.HasPrefix(out.String(), "[") {
		t.Errorf("-json -fail 종료 코드 = %d, 표준 오류 = %q", code, errs.String())
	}

	// -json 없는 오류는 지금처럼 사람용 한 줄이다.
	errs.Reset()
	if code := cli([]string{"-d", missing, "list", "run"}, new(bytes.Buffer), &errs, testNow); code != 1 ||
		!strings.HasPrefix(errs.String(), "오류: ") || strings.Contains(errs.String(), "{") {
		t.Errorf("사람용 오류 종료 코드 = %d, 표준 오류 = %q", code, errs.String())
	}
}
