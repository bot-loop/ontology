package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const unblockDefinition = `api_version: action_type.v1
id: unblock_ip
version: auto
description: IP 차단을 만료 전에 해제한다
owner_team: team:security
risk: medium
executor: guard
target: {param: ip_block, object_type: IpBlock}
parameters:
  - {name: ip_block, type: object_ref, object_types: [IpBlock], required: true}
proposers: {bots: [ops-board]}
validation: []
submission: {approvals: 1, approver_roles: [security-approver], role_scope: global, distinct: true, self_approval: forbid, bind_sha: none, expires_in: 1800}
effect: {handler: unblock_ip, idempotency_key: proposal_id, readback: required}
ontology_edits: []
revert: {kind: none}
limits: {per_target_open_proposals: 1, per_day: 50}
audit: {sensitive_params: [], record: [ip_block]}
`

// lintDir는 객체 유형 하나와 액션 하나가 든 정의 집합을 만들고 그 폴더로 옮김.
func lintDir(t *testing.T, action string) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"types/ip_block.yaml": "api_version: ontology.v1\nkind: object\nname: IpBlock\ndescription: d\nid_prefix: ipblock\n" +
			"common: {writer: action}\nproperties: {cidr: {type: string, writer: action}}\n",
		"actions/unblock_ip.yaml":  action,
		"handlers.txt":             "unblock_ip\n",
		"other.txt":                "block_ip\n",
		"bots/ops-board/bot.yaml":  "id: ops-board\nactions: [unblock_ip]\n",
		"idle/ops-board/bot.yaml":  "id: ops-board\nactions: []\n",
		"merge/ops-board/bot.yaml": "x: &x {actions: [unblock_ip]}\nid: ops-board\n<<: *x\n",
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
}

func TestLintActions(t *testing.T) {
	lintDir(t, unblockDefinition)
	// 버전은 위 글의 SHA-256 앞 16자임.
	const passed = "unblock_ip 75f74193f02c7689\n액션 유형 1개 통과\n"
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, passed + "대조하지 않음: 핸들러 목록(-handlers), 봇 정의(-bots)\n"},
		{[]string{"-handlers", "handlers.txt"}, passed + "대조하지 않음: 봇 정의(-bots)\n"},
		{[]string{"-bots", "bots"}, passed + "대조하지 않음: 핸들러 목록(-handlers)\n"},
		{[]string{"-handlers", "handlers.txt", "-bots", "bots"}, passed},
	} {
		var out, errs bytes.Buffer
		code := cli(append([]string{"lint", "actions"}, tc.args...), &out, &errs, testNow)
		if code != 0 || errs.Len() != 0 || out.String() != tc.want {
			t.Errorf("%v 종료 코드 = %d, 표준 출력 = %q, 표준 오류 = %q", tc.args, code, out.String(), errs.String())
		}
	}
}

func TestLintActionsRejects(t *testing.T) {
	for _, tc := range []struct {
		name   string
		action string
		args   []string
		want   []string
	}{
		{"틀린 정의", strings.Replace(unblockDefinition, "readback: required", "readback: optional", 1),
			[]string{"lint", "actions"}, []string{"actions/unblock_ip.yaml#/effect/readback: schema/const"}},
		{"핸들러와 봇 대조를 합침", unblockDefinition,
			[]string{"lint", "actions", "-handlers", "other.txt", "-bots", "idle"},
			[]string{"unknown_handler", "bot_action_missing"}},
		{"없는 핸들러 파일", unblockDefinition, []string{"lint", "actions", "-handlers", "none"}, []string{"none"}},
		{"없는 봇 폴더", unblockDefinition, []string{"lint", "actions", "-bots", "none"}, []string{"none"}},
		{"봇 정의의 병합 키", unblockDefinition, []string{"lint", "actions", "-bots", "merge"},
			[]string{"ops-board/bot.yaml#/<<: merge_key"}},
		{"빈 핸들러 경로", unblockDefinition, []string{"lint", "actions", "-handlers", ""}, []string{"오류:"}},
		{"빈 봇 경로", unblockDefinition, []string{"lint", "actions", "-bots", ""}, []string{"오류:"}},
		{"모르는 인자", unblockDefinition, []string{"lint", "actions", "x"}, []string{"인자를 받지 않습니다"}},
		{"모르는 플래그", unblockDefinition, []string{"lint", "actions", "-x"}, []string{"-x"}},
		{"대상 없음", unblockDefinition, []string{"lint"}, []string{"lint types 또는 lint actions로"}},
		{"앞의 플래그", unblockDefinition, []string{"-d", "x", "lint", "actions"}, []string{"-d"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lintDir(t, tc.action)
			var out, errs bytes.Buffer
			code := cli(tc.args, &out, &errs, testNow)
			if code != 1 || out.Len() != 0 {
				t.Errorf("종료 코드 = %d, 표준 출력 = %q", code, out.String())
			}
			for _, want := range tc.want {
				if !strings.Contains(errs.String(), want) {
					t.Errorf("표준 오류 %q에 %q가 없음", errs.String(), want)
				}
			}
		})
	}
}

// types/가 틀리면 그 오류만 냄.
func TestLintActionsStopsAtTypes(t *testing.T) {
	lintDir(t, "id: broken\n")
	if err := os.WriteFile("types/ip_block.yaml", []byte("kind: object\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	code := cli([]string{"lint", "actions"}, &out, &errs, testNow)
	if code != 1 || out.Len() != 0 || !strings.Contains(errs.String(), "types/ip_block.yaml") ||
		strings.Contains(errs.String(), "actions/") {
		t.Errorf("종료 코드 = %d, 표준 오류 = %q", code, errs.String())
	}
}

func TestLintTypes(t *testing.T) {
	var out, errs bytes.Buffer
	if code := cli([]string{"lint", "types"}, &out, &errs, testNow); code != 0 || errs.Len() != 0 ||
		out.String() != "객체 유형 24개, 링크 유형 29개 통과\n" {
		t.Errorf("lint types 종료 코드 = %d, 표준 출력 = %q, 표준 오류 = %q", code, out.String(), errs.String())
	}
	for _, args := range [][]string{{"lint"}, {"lint", "x"}, {"lint", "types", "x"}, {"-d", "x", "lint", "types"}} {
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
