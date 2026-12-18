package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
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
		want := run(args, new(bytes.Buffer), quiet(), testNow)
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

// -json types는 종류마다 원소 하나인 배열이다. 키는 늘 있고 빈 값은 [], {}, ""이다.
func TestJSONTypes(t *testing.T) {
	var out, errs bytes.Buffer
	if code := cli([]string{"-json", "types"}, &out, &errs, testNow); code != 0 {
		t.Fatalf("종료 코드 = %d, 표준 오류 = %q", code, errs.String())
	}
	var types []map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &types); err != nil {
		t.Fatalf("JSON = %q, 오류 = %v", out.String(), err)
	}
	schema, err := LoadSchema("schema.yaml")
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{"type", "table", "key", "properties", "times", "numbers", "descriptions", "segments", "derived", "durations", "links"}
	var names []string
	links := 0
	for _, o := range types {
		var name string
		_ = json.Unmarshal(o["type"], &name)
		names = append(names, name)
		for _, k := range keys {
			if v, ok := o[k]; !ok || string(v) == "null" {
				t.Errorf("%s의 %s = %s", name, k, v)
			}
		}
		if len(o) != len(keys) {
			t.Errorf("%s의 키 %d개", name, len(o))
		}
		var l []map[string]string
		_ = json.Unmarshal(o["links"], &l)
		links += len(l)
	}
	if strings.Join(names, ",") != strings.Join(schema.Types(), ",") || links != len(schema.Links) {
		t.Errorf("종류 = %v, 링크 %d개", names, links)
	}

	var runType struct {
		Table, Key   string
		Numbers      []string
		Descriptions map[string]string
		Segments     map[string][]string
		Derived      []struct {
			Name, Of, Agg, Property string
			Where                   []string
		}
		Durations map[string]string
		Links     []struct{ Name, Column, To string }
	}
	for _, o := range types {
		if string(o["type"]) == `"run"` {
			raw, _ := json.Marshal(o)
			_ = json.Unmarshal(raw, &runType)
		}
	}
	if runType.Table != "runs" || runType.Key != "id" || !slices.Equal(runType.Numbers, []string{"attempts", "cost_micros"}) ||
		runType.Descriptions["attempts"] != "그 실행의 시도 수" || !slices.Equal(runType.Segments["waiting"], []string{"outcome=published", "settled_at="}) ||
		len(runType.Derived) != 3 || runType.Derived[2].Agg != "max" || runType.Derived[2].Property != "attempt" || !slices.Equal(runType.Derived[1].Where, []string{"ok=0"}) ||
		runType.Durations["review_h"] != "settled_at-ended_at:h" || len(runType.Links) != 1 || runType.Links[0] != (struct{ Name, Column, To string }{"task", "task_id", "task"}) {
		t.Errorf("run = %+v", runType)
	}
	if !strings.Contains(out.String(), `"segments": {}`) || !strings.Contains(out.String(), `"numbers": []`) {
		t.Errorf("빈 값이 {}와 []가 아님: %s", out.String())
	}

	// -json 없는 types는 그대로 탭 글이다.
	out.Reset()
	if err := run([]string{"types"}, &out, quiet(), testNow); err != nil || strings.HasPrefix(out.String(), "[") || !strings.HasPrefix(out.String(), "check\tchecks.name\t") {
		t.Errorf("types = %q, 오류 = %v", out.String(), err)
	}
}

// -json q와 -json act는 이름 없이 부르면 정의 목록을 JSON 배열로 낸다. 저널 없이 된다.
func TestJSONQueryAndActionLists(t *testing.T) {
	schema, err := LoadSchema("schema.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run([]string{"-json", "q"}, &out, quiet(), testNow); err != nil {
		t.Fatal(err)
	}
	var queries []struct {
		Name, Description string
		Params            map[string]string
		Args              []string
	}
	if err := json.Unmarshal(out.Bytes(), &queries); err != nil || len(queries) != len(schema.Queries) {
		t.Fatalf("-json q = %q, 오류 = %v", out.String(), err)
	}
	for i, q := range queries {
		want := schema.Queries[i]
		if q.Name != want.Name || q.Description != want.Description || !slices.Equal(q.Args, want.Args) || q.Params == nil || len(q.Params) != len(want.Params) {
			t.Errorf("질의 %d = %+v", i, q)
		}
	}
	if queries[0].Params["since"] != "4w" || !strings.Contains(out.String(), `"params": {}`) {
		t.Errorf("params: %s", out.String())
	}

	out.Reset()
	if err := run([]string{"-json", "act"}, &out, quiet(), testNow); err != nil {
		t.Fatal(err)
	}
	var actions []map[string]any
	if err := json.Unmarshal(out.Bytes(), &actions); err != nil || len(actions) != 1 || len(actions[0]) != 6 || actions[0]["latest_per"] != "task_id" ||
		actions[0]["name"] != "retry-usage-limit" || actions[0]["on"] != "run" || actions[0]["command"] != "factory run {task_id}" ||
		fmt.Sprint(actions[0]["when"]) != "[outcome=interrupted cause=usage_limit]" {
		t.Errorf("-json act = %q, 오류 = %v", out.String(), err)
	}

	// 이름을 준 act에 -json은 지금처럼 오류다. -json 없는 목록은 탭 글 그대로다.
	if err := run([]string{"-json", "-d", newJournal(t, journalDDL), "act", "retry-usage-limit"}, new(bytes.Buffer), quiet(), testNow); err == nil {
		t.Error("-json act <이름>이 오류 없이 끝남")
	}
	for _, args := range [][]string{{"q"}, {"act"}} {
		out.Reset()
		if err := run(args, &out, quiet(), testNow); err != nil || strings.HasPrefix(out.String(), "[") || !strings.Contains(out.String(), "\t") {
			t.Errorf("%v = %q, 오류 = %v", args, out.String(), err)
		}
	}
}

// -json을 준 명령이 결과를 다 만든 뒤 표준 출력에 쓰지 못해도 표준 오류는 {"error": ...} 한 줄이다. -fail과 겹쳐도 한 줄이고 종료 코드는 1이다.
func TestJSONWriteErrorIsOneLine(t *testing.T) {
	one := newJournal(t, journalDDL)
	for _, args := range [][]string{
		{"-json", "-d", one, "list", "run"},
		{"-json", "-fail", "-d", one, "list", "run"},
	} {
		var errs bytes.Buffer
		code := cli(args, failWriter{}, &errs, testNow)
		var got map[string]string
		if code != 1 || strings.Count(errs.String(), "\n") != 1 || json.Unmarshal(errs.Bytes(), &got) != nil ||
			len(got) != 1 || !strings.HasSuffix(got["error"], "쓰기 실패") {
			t.Errorf("%v 종료 코드 = %d, 표준 오류 = %q", args, code, errs.String())
		}
	}
}

// 사용법과 플래그 파서의 오류 줄은 cli가 받은 표준 오류로 간다. -json이면 그 표준 오류에 오류 JSON 한 줄만 남는다.
func TestUsageGoesToStderrArg(t *testing.T) {
	for _, c := range []struct {
		args []string
		want []string
	}{
		{[]string{"-nope", "list", "run"}, []string{"flag provided but not defined: -nope\n사용법: ontology ", "\n오류: flag provided but not defined: -nope\n"}},
		{[]string{"list", "run"}, []string{"사용법: ontology ", "\n오류: -d로 저널 파일을"}},
		{[]string{"-h"}, []string{"사용법: ontology ", "\n오류: flag: help requested\n"}},
	} {
		var errs bytes.Buffer
		code := cli(c.args, new(bytes.Buffer), &errs, testNow)
		if code != 1 || !strings.HasPrefix(errs.String(), c.want[0]) || !strings.Contains(errs.String(), c.want[1]) {
			t.Errorf("%v 종료 코드 = %d, 표준 오류 = %q", c.args, code, errs.String())
		}
	}
	for _, args := range [][]string{{"-json", "-nope", "list", "run"}, {"-json", "list", "run"}, {"-json", "-h"}} {
		var errs bytes.Buffer
		if code := cli(args, new(bytes.Buffer), &errs, testNow); code != 1 || strings.Count(errs.String(), "\n") != 1 ||
			!strings.HasPrefix(errs.String(), `{"error":`) {
			t.Errorf("%v 종료 코드 = %d, 표준 오류 = %q", args, code, errs.String())
		}
	}
}
