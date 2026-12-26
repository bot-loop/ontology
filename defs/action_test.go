package defs

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"gopkg.in/yaml.v3"
)

// 기준 정의는 계약의 「부록: 테스트 기준 파일」 그대로임. 운영 정의가 아님.
const blockIP = `api_version: action_type.v1
id: block_ip
version: auto
description: 게이트웨이에서 IP 대역을 만료 시각까지 차단한다
owner_team: team:security
risk: high
executor: guard
target: {param: cidr, object_type: IpBlock, creates: true}
parameters:
  - {name: cidr, type: cidr, required: true}
  - {name: ttl, type: duration, required: true, max: 86400}
  - {name: gateway, type: enum, values_from: config.gateways, required: true}
  - {name: evidence, type: object_ref, object_types: [Alert, Incident], required: true}
proposers: {bots: [ops-board], roles: [security-oncall]}
validation:
  - id: public_only
    rule: {name: cidr_not_in, args: {param: cidr, ranges: [private, reserved, loopback, link_local]}}
    stages: [propose, sign, execute]
    message: 사설·예약 대역은 차단할 수 없음
  - id: no_active_overlap
    rule: {name: no_active_overlap, args: {param: cidr}}
    stages: [propose, sign]
submission:
  approvals: 2
  approver_roles: [security-approver]
  role_scope: global
  distinct: true
  self_approval: forbid
  bind_sha: none
  expires_in: 1800
effect: {handler: block_ip, idempotency_key: proposal_id, readback: required}
ontology_edits:
  - create: IpBlock
    set:
      cidr: {param: cidr}
      expires_at: {now_plus: ttl}
      reason: {proposal: reason}
      readback_ok: {const: true}
  - {link: block_for, from: {created: IpBlock}, to: {param: evidence}}
revert: {kind: action_and_expiry, action: unblock_ip}
limits: {per_target_open_proposals: 1, per_day: 50}
audit: {sensitive_params: [], record: [cidr, ttl, gateway, evidence]}
`

const unblockIP = `api_version: action_type.v1
id: unblock_ip
version: auto
description: IP 차단을 만료 전에 해제한다
owner_team: team:security
risk: medium
executor: guard
target: {param: ip_block, object_type: IpBlock}
parameters:
  - {name: ip_block, type: object_ref, object_types: [IpBlock], required: true}
proposers: {roles: [security-oncall]}
validation: []
submission: {approvals: 1, approver_roles: [security-approver], role_scope: global, distinct: true, self_approval: forbid, bind_sha: none, expires_in: 1800}
effect: {handler: unblock_ip, idempotency_key: proposal_id, readback: required}
ontology_edits:
  - {update: ip_block, set: {removed_at: {now: true}}}
revert: {kind: none}
limits: {per_target_open_proposals: 1, per_day: 50}
audit: {sensitive_params: [], record: [ip_block]}
`

const reviewComment = `api_version: action_type.v1
id: post_review_comment
version: auto
description: 리뷰 댓글을 게시한다
owner_team: team:devex
risk: low
executor: publisher
target: {param: pr, object_type: PullRequest}
parameters:
  - {name: pr, type: object_ref, object_types: [PullRequest], required: true}
  - {name: summary, type: markdown, max_bytes: 8192, required: true}
proposers: {bots: [review-bot]}
validation: []
submission: {approvals: 0, approver_roles: [], role_scope: global, distinct: true, self_approval: forbid, bind_sha: repo_head, expires_in: 1800}
effect: {handler: post_review_comment, idempotency_key: proposal_id, readback: required}
ontology_edits: []
revert: {kind: none}
limits: {per_target_open_proposals: 1, per_day: 50}
audit: {sensitive_params: [], record: [pr]}
`

const (
	cidrParam = "  - {name: cidr, type: cidr, required: true}\n"
	editsKey  = "ontology_edits:\n"
)

func linkYAML(name, writer, from, to string) *fstest.MapFile {
	return yamlFile("api_version: ontology.v1\nkind: link\nname: " + name + "\ndescription: 시험\nwriter: " + writer +
		"\nends: [{from: [" + from + "], to: [" + to + "], cardinality: many_to_many}]\n")
}

func deprecated(f *fstest.MapFile) *fstest.MapFile {
	f.Data = append(f.Data, "deprecated: true\n"...)
	return f
}

func actionSet(t *testing.T) Set {
	t.Helper()
	actionObject := func(name, prefix, properties string) *fstest.MapFile {
		f := objectYAML(name, prefix, properties)
		f.Data = []byte(strings.Replace(string(f.Data), "{writer: source:github}", "{writer: action}", 1))
		return f
	}
	sourceObject := func(name, prefix, source, property string) *fstest.MapFile {
		f := objectYAML(name, prefix, "  "+property+", writer: "+source+"}\n")
		f.Data = []byte(strings.Replace(string(f.Data), "{writer: source:github}", "{writer: "+source+"}", 1))
		return f
	}
	set, err := newValidator(t).LoadSet(fstest.MapFS{
		"types/ip_block.yaml": actionObject("IpBlock", "ipblock", `  cidr: {type: string, writer: action}
  reason: {type: string, writer: action}
  expires_at: {type: timestamp, writer: action}
  removed_at: {type: timestamp, writer: action}
  readback_ok: {type: bool, writer: action}
  seen_in: {type: string, writer: source:gateway}
  hits: {type: int, writer: derived}
  old_note: {type: string, writer: action, deprecated: true}
`),
		"types/legacy.yaml":   deprecated(actionObject("Legacy", "legacy", "  note: {type: string, writer: action}\n")),
		"types/approval.yaml": actionObject("Approval", "approval", "  approver: {type: string, writer: action}\n"),
		"types/proposal.yaml": actionObject("Proposal", "proposal", "  note: {type: string, writer: action}\n"),
		"types/execution.yaml": actionObject("Execution", "execution",
			"  note: {type: string, writer: action}\n"),
		"types/sample.yaml": actionObject("Sample", "sample", `  s: {type: string, writer: action}
  n: {type: int, writer: action}
  b: {type: bool, writer: action}
  at: {type: timestamp, writer: action}
  e: {type: enum, values: [a, b], writer: action}
  tags: {type: string, list: true, writer: action}
`),
		"types/alert.yaml":        sourceObject("Alert", "alert", "source:alert", "rule: {type: string"),
		"types/mute.yaml":         actionObject("Mute", "mute", "  until: {type: timestamp, writer: action}\n"),
		"types/incident.yaml":     sourceObject("Incident", "incident", "source:incident", "title: {type: string"),
		"types/pull_request.yaml": sourceObject("PullRequest", "pr", "source:github", "number: {type: int"),
		"types/check_run.yaml":    sourceObject("CheckRun", "check", "source:github", "name: {type: string"),
		"types/service.yaml":      sourceObject("Service", "service", "source:github", "name: {type: string"),
		"links/block_for.yaml":    linkYAML("block_for", "action", "IpBlock", "Incident, Alert"),
		"links/block_only.yaml":   linkYAML("block_only", "action", "IpBlock", "Incident"),
		"links/from_source.yaml":  linkYAML("from_source", "source:gateway", "IpBlock", "Incident, Alert"),
		"links/approval_of.yaml":  linkYAML("approval_of", "action", "Approval", "Incident, Alert"),
		"links/block_old.yaml":    deprecated(linkYAML("block_old", "action", "IpBlock", "Incident, Alert")),
		"links/legacy_link.yaml":  linkYAML("legacy_link", "action", "IpBlock, Legacy", "Alert, Legacy"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func newActionValidator(t *testing.T) *Validator {
	t.Helper()
	schema, err := os.ReadFile("../schema/action_type.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := NewValidator(schema)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func baseActions() fstest.MapFS {
	return fstest.MapFS{
		"actions/block_ip.yaml":            yamlFile(blockIP),
		"actions/unblock_ip.yaml":          yamlFile(unblockIP),
		"actions/post_review_comment.yaml": yamlFile(reviewComment),
	}
}

// replaced는 old, new 짝마다 처음 나온 old를 new로 바꿈.
func replaced(t *testing.T, s string, pairs ...string) string {
	t.Helper()
	for i := 0; i < len(pairs); i += 2 {
		if !strings.Contains(s, pairs[i]) {
			t.Fatalf("바꿀 글이 없음: %q", pairs[i])
		}
		s = strings.Replace(s, pairs[i], pairs[i+1], 1)
	}
	return s
}

// actionProblems는 LoadActions가 nil과 Problems를 돌려주는지 확인하고 "파일#위치: 코드"를 꺼냄.
func actionProblems(t *testing.T, fsys fs.FS) []string {
	t.Helper()
	actions, err := newActionValidator(t).LoadActions(fsys, actionSet(t))
	var ps Problems
	if !errors.As(err, &ps) {
		t.Fatalf("Problems가 아님: %v", err)
	}
	if actions != nil {
		t.Errorf("결과가 nil이 아님: %v", actions)
	}
	return where(ps)
}

func wantProblems(t *testing.T, fsys fs.FS, want ...string) {
	t.Helper()
	if got := actionProblems(t, fsys); !slices.Equal(got, want) {
		t.Errorf("오류 %q, 원함 %q", got, want)
	}
}

func wantPass(t *testing.T, fsys fs.FS) map[string]Action {
	t.Helper()
	actions, err := newActionValidator(t).LoadActions(fsys, actionSet(t))
	if err != nil {
		t.Fatal(err)
	}
	return actions
}

func TestActionValid(t *testing.T) {
	actions := wantPass(t, baseActions())
	if got, want := sortedKeys(actions), []string{"block_ip", "post_review_comment", "unblock_ip"}; !slices.Equal(got, want) {
		t.Fatalf("액션 %v, 원함 %v", got, want)
	}
	a := actions["block_ip"]
	var names []string
	for _, p := range a.Parameters {
		names = append(names, p.Name)
	}
	if want := []string{"cidr", "ttl", "gateway", "evidence"}; !slices.Equal(names, want) {
		t.Errorf("파라미터 %v, 원함 %v", names, want)
	}
	if a.Parameters[1].Max != 86400 {
		t.Errorf("ttl max %d", a.Parameters[1].Max)
	}
	wantArgs := map[string]any{"param": "cidr", "ranges": []any{"private", "reserved", "loopback", "link_local"}}
	if !reflect.DeepEqual(a.Validation[0].Rule.Args, wantArgs) {
		t.Errorf("인자 %#v", a.Validation[0].Rule.Args)
	}
	wantEdits := []Edit{
		{Create: "IpBlock", Set: map[string]Value{
			"cidr": {Param: "cidr"}, "expires_at": {NowPlus: "ttl"},
			"reason": {Proposal: "reason"}, "readback_ok": {Const: true},
		}},
		{Link: "block_for", From: Endpoint{Created: "IpBlock"}, To: Endpoint{Param: "evidence"}},
	}
	if !reflect.DeepEqual(a.OntologyEdits, wantEdits) {
		t.Errorf("편집 %#v", a.OntologyEdits)
	}
	if a.Submission.Approvals != 2 || a.Submission.ExpiresIn != 1800 || a.Revert.Action != "unblock_ip" {
		t.Errorf("승인 %+v, 되돌리기 %+v", a.Submission, a.Revert)
	}
}

func TestActionVersion(t *testing.T) {
	if got := wantPass(t, baseActions())["block_ip"].Version; got != "11f7def199f8abaa" {
		t.Errorf("버전 %s", got)
	}
	files := baseActions()
	files["actions/block_ip.yaml"] = yamlFile(blockIP + "# 주석\n")
	if got := wantPass(t, files)["block_ip"].Version; got == "11f7def199f8abaa" || len(got) != 16 {
		t.Errorf("주석을 더한 버전 %s", got)
	}
}

func TestActionInvalid(t *testing.T) {
	const b, u, p = "block_ip", "unblock_ip", "post_review_comment"
	second := func(line string) []string { return []string{cidrParam, cidrParam + "  - " + line + "\n"} }
	legacyParam := "{name: old, type: object_ref, object_types: [Legacy], required: true}"
	firstEdit := func(line string) []string { return []string{editsKey, editsKey + "  - " + line + "\n"} }
	rep := func(pairs ...string) []string { return pairs }
	noApproval := []string{"approvals: 1, approver_roles: [security-approver]", "approvals: 0, approver_roles: []"}

	cases := []struct {
		name, base string
		pairs      []string
		at, code   string
	}{
		{"risk_high_one_approval", b, rep("approvals: 2", "approvals: 1"), "/submission/approvals", "schema/minimum"},
		{"risk_high_publisher", b, rep("executor: guard", "executor: publisher"), "/executor", "schema/const"},
		{"risk_high_revert_none", b, rep("revert: {kind: action_and_expiry, action: unblock_ip}", "revert: {kind: none}"),
			"/revert/kind", "schema/enum"},
		{"risk_medium_no_approval", u, noApproval, "/submission/approvals", "schema/minimum"},
		{"risk_low_no_approval", u, append([]string{"risk: medium", "risk: low"}, noApproval...),
			"/submission/approvals", "schema/minimum"},
		{"policy_medium", p, rep("risk: low", "risk: medium"), "/submission/approvals", "schema/minimum"},
		{"policy_guard_executor", p, rep("executor: publisher", "executor: guard"), "/executor", "schema/const"},
		{"policy_with_roles", p, rep("approver_roles: []", "approver_roles: [member]"),
			"/submission/approver_roles", "schema/maxItems"},
		{"approver_roles_empty", b, rep("[security-approver]", "[]"), "/submission/approver_roles", "schema/minItems"},
		{"param_type_unknown", b, rep("type: cidr,", "type: ip,"), "/parameters/0/type", "schema/enum"},
		{"param_string_unbounded", b, second("{name: note, type: string, required: true}"), "/parameters/1", "schema/required"},
		{"param_int_unbounded", b, second("{name: note, type: int, min: 1, required: true}"),
			"/parameters/1", "schema/required"},
		{"param_int_empty_range", b, second("{name: note, type: int, min: 2, max: 1, required: true}"),
			"/parameters/1/min", "empty_range"},
		{"param_duration_unbounded", b, rep(", max: 86400", ""), "/parameters/1", "schema/required"},
		{"param_duration_text", b, rep("max: 86400", "max: 24h"), "/parameters/1/max", "schema/type"},
		{"param_enum_without_values", b, rep("values_from: config.gateways, ", ""), "/parameters/2", "schema/required"},
		{"param_enum_two_sources", b, rep("values_from: config.gateways, ", "values_from: config.gateways, values: [a], "),
			"/parameters/2/values", "schema/maxItems"},
		{"param_cidr_extra", b, rep("type: cidr,", "type: cidr, max_bytes: 9,"), "/parameters/0", "schema/additionalProperties"},
		{"param_object_ref_untyped", b, rep("object_types: [Alert, Incident], ", ""), "/parameters/3", "schema/required"},
		{"param_object_ref_unknown", b, second("{name: note, type: object_ref, object_types: [Ghost], required: true}"),
			"/parameters/1/object_types/0", "unknown_type"},
		{"param_markdown_unbounded", p, rep("max_bytes: 8192, ", ""), "/parameters/1", "schema/required"},
		{"param_markdown_too_big", p, rep("8192", "8193"), "/parameters/1/max_bytes", "schema/maximum"},
		{"param_attachment_unbounded", b, second("{name: note, type: attachment, required: true}"),
			"/parameters/1", "schema/required"},
		{"param_string_list_unbounded", b, second("{name: note, type: string_list, max_items: 3, required: true}"),
			"/parameters/1", "schema/required"},
		{"param_required_missing", b, second("{name: note, type: sha}"), "/parameters/1", "schema/required"},
		{"param_twice", b, second("{name: cidr, type: cidr, required: true}"), "/parameters/1/name", "duplicate_parameter"},
		{"param_attachments_nine", b, rep(cidrParam, cidrParam+attachments(9)), "/parameters", "schema/maxContains"},
		{"rule_free_text", b, rep("{name: no_active_overlap, args: {param: cidr}}", "not exists IpBlock[active]"),
			"/validation/1/rule", "schema/type"},
		{"rule_unknown", b, rep("{name: no_active_overlap,", "{name: looks_fine,"), "/validation/1/rule/name", "unknown_rule"},
		{"rule_arg_missing", b, rep("ranges: [private, reserved, loopback, link_local]", ""),
			"/validation/0/rule/args", "rule_args"},
		{"rule_arg_unknown", b, rep("args: {param: cidr}}", "args: {param: cidr, force: 1}}"),
			"/validation/1/rule/args", "rule_args"},
		{"rule_arg_wrong_type", b, rep("args: {param: cidr}}", "args: {param: ttl}}"),
			"/validation/1/rule/args/param", "rule_arg"},
		{"rule_range_unknown", b, rep("[private, reserved,", "[privat, reserved,"), "/validation/0/rule/args/ranges", "rule_arg"},
		{"rule_execute_dropped", b, rep("stages: [propose, sign, execute]", "stages: [propose, sign]"),
			"/validation/0/stages", "rule_stages"},
		{"rule_execute_needs_store", b, rep("stages: [propose, sign]\n", "stages: [propose, sign, execute]\n"),
			"/validation/1/stages", "rule_stages"},
		{"rule_id_twice", b, rep("id: no_active_overlap", "id: public_only"), "/validation/1/id", "duplicate_check"},
		{"role_scope_unknown", b, rep("role_scope: global", "role_scope: any"), "/submission/role_scope", "schema/enum"},
		{"distinct_false", b, rep("distinct: true", "distinct: false"), "/submission/distinct", "schema/const"},
		{"self_approval_allowed", b, rep("self_approval: forbid", "self_approval: allow"),
			"/submission/self_approval", "schema/const"},
		{"bind_sha_unknown", b, rep("bind_sha: none", "bind_sha: head"), "/submission/bind_sha", "schema/enum"},
		{"expires_in_text", b, rep("expires_in: 1800", "expires_in: 30m"), "/submission/expires_in", "schema/type"},
		{"readback_missing", b, rep(", readback: required", ""), "/effect", "schema/required"},
		{"readback_optional", b, rep("readback: required", "readback: optional"), "/effect/readback", "schema/const"},
		{"idempotency_key_other", b, rep("idempotency_key: proposal_id", "idempotency_key: cidr"),
			"/effect/idempotency_key", "schema/const"},
		{"revert_action_missing", b, rep(", action: unblock_ip", ""), "/revert", "schema/required"},
		{"revert_action_extra", u, rep("{kind: none}", "{kind: none, action: block_ip}"), "/revert", "schema/maxProperties"},
		{"revert_action_unknown", b, rep("action: unblock_ip", "action: ghost"), "/revert/action", "unknown_action"},
		{"revert_action_self", b, rep("action: unblock_ip", "action: block_ip"), "/revert/action", "revert_self"},
		{"revert_target_differs", b, rep("action: unblock_ip", "action: post_review_comment"),
			"/revert/action", "revert_target"},
		{"revert_expiry_without_duration", u, rep("{kind: none}", "{kind: expiry}"), "/revert/kind", "revert_expiry"},
		{"version_literal", b, rep("version: auto", "version: 0123456789abcdef"), "/version", "schema/const"},
		{"edit_source_property", b, rep("cidr: {param: cidr}", "seen_in: {param: cidr}"),
			"/ontology_edits/0/set/seen_in", "edit_writer"},
		{"edit_update_source_property", u, rep("removed_at: {now: true}", "seen_in: {proposal: reason}"),
			"/ontology_edits/0/set/seen_in", "edit_writer"},
		{"edit_derived_property", b, rep("cidr: {param: cidr}", "hits: {const: 1}"), "/ontology_edits/0/set/hits", "edit_writer"},
		{"edit_create_source_object", b, firstEdit("{create: Alert, set: {rule: {param: cidr}}}"),
			"/ontology_edits/0/create", "edit_writer"},
		{"edit_source_link", b, rep("link: block_for", "link: from_source"), "/ontology_edits/1/link", "edit_writer"},
		{"edit_common_property", b, rep("cidr: {param: cidr}", "observed_at: {now: true}"),
			"/ontology_edits/0/set/observed_at", "edit_common"},
		{"edit_audit_object", b, firstEdit("{create: Approval, set: {approver: {param: cidr}}}"),
			"/ontology_edits/0/create", "edit_audit"},
		{"edit_audit_link", b, append(second("{name: ap, type: object_ref, object_types: [Approval], required: true}"),
			firstEdit("{link: approval_of, from: {param: ap}, to: {param: evidence}}")...),
			"/ontology_edits/0/from", "edit_audit"},
		{"edit_unknown_property", b, rep("cidr: {param: cidr}", "cidrs: {param: cidr}"),
			"/ontology_edits/0/set/cidrs", "unknown_property"},
		{"edit_unknown_type", b, firstEdit("{create: Ghost, set: {a: {now: true}}}"), "/ontology_edits/0/create", "unknown_type"},
		{"edit_unknown_link", b, rep("link: block_for", "link: ghost"), "/ontology_edits/1/link", "unknown_link"},
		{"edit_unknown_param", b, rep("cidr: {param: cidr}", "cidr: {param: ghost}"),
			"/ontology_edits/0/set/cidr/param", "unknown_parameter"},
		{"edit_value_type", b, rep("cidr: {param: cidr}", "cidr: {param: ttl}"), "/ontology_edits/0/set/cidr", "edit_type"},
		{"edit_expiry_not_duration", b, rep("now_plus: ttl", "now_plus: cidr"),
			"/ontology_edits/0/set/expires_at/now_plus", "edit_type"},
		{"edit_create_twice", b, firstEdit("{create: IpBlock, set: {cidr: {param: cidr}}}"),
			"/ontology_edits/1/create", "duplicate_create"},
		{"edit_link_not_created", b, rep("{created: IpBlock}", "{created: Alert}"),
			"/ontology_edits/1/from/created", "not_created"},
		{"edit_link_end", b, rep("link: block_for", "link: block_only"), "/ontology_edits/1", "link_end"},
		{"edit_update_not_object", b, firstEdit("{update: cidr, set: {removed_at: {now: true}}}"),
			"/ontology_edits/0/update", "edit_type"},
		{"edit_deprecated_property", b, rep("reason: {proposal: reason}", "old_note: {proposal: reason}"),
			"/ontology_edits/0/set/old_note", "edit_deprecated"},
		{"edit_update_deprecated_property", u, rep("removed_at: {now: true}", "old_note: {proposal: reason}"),
			"/ontology_edits/0/set/old_note", "edit_deprecated"},
		{"edit_create_deprecated_object", b, firstEdit("{create: Legacy, set: {note: {proposal: reason}}}"),
			"/ontology_edits/0/create", "edit_deprecated"},
		{"edit_update_deprecated_object", b, append(second(legacyParam),
			firstEdit("{update: old, set: {note: {proposal: reason}}}")...), "/ontology_edits/0/update", "edit_deprecated"},
		{"edit_deprecated_link", b, rep("link: block_for", "link: block_old"), "/ontology_edits/1/link", "edit_deprecated"},
		{"edit_link_from_deprecated_object", b, append(second(legacyParam),
			"link: block_for, from: {created: IpBlock}, to: {param: evidence}", "link: legacy_link, from: {param: old}, to: {param: alert}",
			cidrParam, cidrParam+"  - {name: alert, type: object_ref, object_types: [Alert], required: true}\n"),
			"/ontology_edits/1/from/param", "edit_deprecated"},
		{"edit_link_to_deprecated_object", b, append(
			second("{name: any, type: object_ref, object_types: [Alert, Legacy], required: true}"),
			"link: block_for, from: {created: IpBlock}, to: {param: evidence}",
			"link: legacy_link, from: {created: IpBlock}, to: {param: any}"),
			"/ontology_edits/1/to/param", "edit_deprecated"},
		// 만든 유형이 deprecated면 create의 오류 하나만 나옴.
		{"edit_link_created_deprecated_object", b, append(firstEdit("{create: Legacy, set: {note: {proposal: reason}}}"),
			"link: block_for, from: {created: IpBlock}, to: {param: evidence}",
			"link: legacy_link, from: {created: IpBlock}, to: {created: Legacy}"),
			"/ontology_edits/0/create", "edit_deprecated"},
		{"target_param_unknown", u, rep("param: ip_block, object", "param: ghost, object"), "/target/param", "unknown_parameter"},
		{"target_type_unknown", p, rep("object_type: PullRequest", "object_type: Ghost"), "/target/object_type", "unknown_type"},
		{"target_optional", p, rep("[PullRequest], required: true", "[PullRequest], required: false"),
			"/target/param", "target_param"},
		{"target_other_type", p, rep("object_type: PullRequest", "object_type: Alert"), "/target/param", "target_param"},
		{"target_not_text", b, rep("target: {param: cidr", "target: {param: ttl"), "/target/param", "target_param"},
		{"target_existing_not_ref", b, rep(", creates: true", ""), "/target/param", "target_param"},
		{"proposers_empty", b, rep("{bots: [ops-board], roles: [security-oncall]}", "{}"), "/proposers", "schema/minProperties"},
		{"owner_team_shape", b, rep("team:security", "security"), "/owner_team", "schema/pattern"},
		{"description_too_long", b, rep("게이트웨이에서", strings.Repeat("가", 171)), "/description", "too_long"},
		{"description_control", b, rep("description: 게이트웨이에서 IP 대역을 만료 시각까지 차단한다", `description: "a\u0085b"`),
			"/description", "schema/pattern"},
		{"limits_zero", b, rep("per_day: 50", "per_day: 0"), "/limits/per_day", "schema/minimum"},
		{"audit_unknown_param", b, rep("record: [cidr,", "record: [ghost,"), "/audit/record/0", "unknown_parameter"},
		{"sensitive_unknown_param", b, rep("sensitive_params: []", "sensitive_params: [ghost]"),
			"/audit/sensitive_params/0", "unknown_parameter"},
		{"field_unknown", b, rep("version: auto\n", "version: auto\nforce: true\n"), "", "schema/additionalProperties"},
		{"api_version_unknown", b, rep("action_type.v1", "action_type.v2"), "/api_version", "schema/const"},
		{"id_file_differs", u, rep("id: unblock_ip", "id: unblock_ips"), "/id", "name_mismatch"},

		// 계약의 표 밖: 오류 코드 표의 나머지 갈래
		{"value_too_long", b, rep("values_from: config.gateways, ", "values: ["+strings.Repeat("a", 1025)+"], "),
			"/parameters/2/values/0", "too_long"},
		{"param_description_too_long", b, rep("type: cidr,", "type: cidr, description: "+strings.Repeat("a", 513)+","),
			"/parameters/0/description", "too_long"},
		{"message_too_long", b, rep("message: 사설·예약 대역은 차단할 수 없음", "message: "+strings.Repeat("a", 513)),
			"/validation/0/message", "too_long"},
		{"target_string_too_long", b, append(second("{name: note, type: string, max_bytes: 1025, required: true}"),
			"target: {param: cidr", "target: {param: note"), "/target/param", "target_param"},
		{"update_unknown_param", u, rep("update: ip_block", "update: ghost"), "/ontology_edits/0/update", "unknown_parameter"},
		{"update_audit_object", u, append(rep("parameters:\n",
			"parameters:\n  - {name: ap, type: object_ref, object_types: [Approval], required: true}\n"),
			"update: ip_block, set: {removed_at: {now: true}}", "update: ap, set: {approver: {proposal: id}}"),
			"/ontology_edits/0/update", "edit_audit"},
		{"now_plus_unknown", b, rep("now_plus: ttl", "now_plus: ghost"),
			"/ontology_edits/0/set/expires_at/now_plus", "unknown_parameter"},
		{"now_plus_optional", b, append(second("{name: later, type: duration, max: 60, required: false}"),
			"now_plus: ttl", "now_plus: later"), "/ontology_edits/0/set/expires_at/now_plus", "edit_type"},
		{"link_end_unknown_param", b, rep("to: {param: evidence}", "to: {param: ghost}"),
			"/ontology_edits/1/to/param", "unknown_parameter"},
		{"link_end_not_ref", b, rep("to: {param: evidence}", "to: {param: cidr}"), "/ontology_edits/1/to/param", "edit_type"},
		{"revert_expiry_optional_duration", u, append(rep("parameters:\n",
			"parameters:\n  - {name: ttl, type: duration, max: 60, required: false}\n"), "{kind: none}", "{kind: expiry}"),
			"/revert/kind", "revert_expiry"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := baseActions()
			file := "actions/" + tc.base + ".yaml"
			files[file] = yamlFile(replaced(t, string(files[file].Data), tc.pairs...))
			wantProblems(t, files, file+"#"+tc.at+": "+tc.code)
		})
	}
}

func attachments(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString("  - {name: a" + string(rune('0'+i)) + ", type: attachment, max_bytes: 1, required: true}\n")
	}
	return b.String()
}

func TestActionAttachmentsEight(t *testing.T) {
	files := baseActions()
	files["actions/block_ip.yaml"] = yamlFile(replaced(t, blockIP, cidrParam, cidrParam+attachments(8)))
	wantPass(t, files)
}

func TestActionRequiredFields(t *testing.T) {
	for _, field := range []string{
		"api_version", "id", "version", "description", "owner_team", "risk", "executor", "target", "parameters",
		"proposers", "validation", "submission", "effect", "ontology_edits", "revert", "limits", "audit",
	} {
		t.Run(field, func(t *testing.T) {
			var doc map[string]any
			if err := yaml.Unmarshal([]byte(blockIP), &doc); err != nil {
				t.Fatal(err)
			}
			if _, ok := doc[field]; !ok {
				t.Fatalf("기준 파일에 %s가 없음", field)
			}
			delete(doc, field)
			files := baseActions()
			files["actions/block_ip.yaml"] = marshalled(t, doc)
			wantProblems(t, files, "actions/block_ip.yaml#: schema/required")
		})
	}
}

func marshalled(t *testing.T, doc any) *fstest.MapFile {
	t.Helper()
	data, err := yaml.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return &fstest.MapFile{Data: data}
}

func TestActionPolicyApprovalOnlyReviewComment(t *testing.T) {
	for _, id := range []string{
		"block_ip", "unblock_ip", "create_issue", "close_issue", "promote_deploy", "rollback_deploy",
		"mute_alert", "unmute_alert", "dismiss_review_comment",
	} {
		t.Run(id, func(t *testing.T) {
			file := "actions/" + id + ".yaml"
			wantProblems(t, fstest.MapFS{
				file: yamlFile(replaced(t, reviewComment, "id: post_review_comment", "id: "+id)),
			}, file+"#/submission/approvals: schema/minimum")
		})
	}
}

func TestActionEditRejectsCommon(t *testing.T) {
	for _, name := range []string{"id", "source_system", "source_version", "observed_at", "deleted_at", "markings"} {
		t.Run(name, func(t *testing.T) {
			files := baseActions()
			files["actions/block_ip.yaml"] = yamlFile(replaced(t, blockIP, "cidr: {param: cidr}", name+": {param: cidr}"))
			wantProblems(t, files, "actions/block_ip.yaml#/ontology_edits/0/set/"+name+": edit_common")
		})
	}
}

// Proposal과 Execution도 Approval처럼 만들 수 없음.
func TestActionEditRejectsAuditTypes(t *testing.T) {
	for _, name := range []string{"Proposal", "Approval", "Execution"} {
		t.Run(name, func(t *testing.T) {
			files := baseActions()
			files["actions/block_ip.yaml"] = yamlFile(replaced(t, blockIP, editsKey,
				editsKey+"  - {create: "+name+", set: {note: {param: cidr}}}\n"))
			wantProblems(t, files, "actions/block_ip.yaml#/ontology_edits/0/create: edit_audit")
		})
	}
}

// Sample의 속성마다 넣을 수 있는 값과 없는 값을 가름.
func TestActionEditValues(t *testing.T) {
	const params = `  - {name: str, type: string, max_bytes: 8, required: true}
  - {name: num, type: int, min: 0, max: 1, required: true}
  - {name: dur, type: duration, max: 60, required: true}
  - {name: sub, type: enum, values: [a], required: true}
  - {name: other, type: enum, values: [a, c], required: true}
  - {name: fromcfg, type: enum, values_from: config.x, required: true}
  - {name: list, type: string_list, max_items: 2, max_item_bytes: 8, required: true}
  - {name: file, type: attachment, max_bytes: 8, required: true}
  - {name: text, type: markdown, max_bytes: 8, required: true}
  - {name: commit, type: sha, required: true}
`
	allowed := map[string][]string{
		"s": {
			"{param: str}", "{param: sub}", "{param: other}", "{param: fromcfg}", "{param: text}", "{param: commit}",
			"{proposal: id}", "{proposal: reason}", "{proposal: requested_by}", "{const: x}",
		},
		"n":    {"{param: num}", "{param: dur}", "{const: 3}"},
		"b":    {"{const: false}"},
		"at":   {"{now: true}", "{now_plus: dur}"},
		"e":    {"{param: sub}", "{const: b}"},
		"tags": {"{param: list}"},
	}
	values := []string{
		"{param: str}", "{param: num}", "{param: dur}", "{param: sub}", "{param: other}", "{param: fromcfg}",
		"{param: list}", "{param: file}", "{param: text}", "{param: commit}", "{now: true}", "{now_plus: dur}",
		"{proposal: id}", "{proposal: reason}", "{proposal: requested_by}", "{const: x}", "{const: b}", "{const: 3}",
		"{const: false}",
	}
	// "{const: b}"는 문자열이라 string 속성에도 들어감.
	allowed["s"] = append(allowed["s"], "{const: b}")
	for _, prop := range sortedKeys(allowed) {
		for _, value := range values {
			t.Run(prop+" "+value, func(t *testing.T) {
				files := baseActions()
				files["actions/block_ip.yaml"] = yamlFile(replaced(t, blockIP, cidrParam, cidrParam+params,
					editsKey, editsKey+"  - {create: Sample, set: {"+prop+": "+value+"}}\n"))
				if slices.Contains(allowed[prop], value) {
					wantPass(t, files)
					return
				}
				wantProblems(t, files, "actions/block_ip.yaml#/ontology_edits/0/set/"+prop+": edit_type")
			})
		}
	}
}

type ruleCall struct {
	args   map[string]any
	stages []string
}

func ruleCalls() map[string]ruleCall {
	signed := func(args map[string]any) ruleCall { return ruleCall{args, []string{"propose", "sign", "execute"}} }
	stored := func(args map[string]any) ruleCall { return ruleCall{args, []string{"propose", "sign"}} }
	list := func(words ...any) []any { return words }
	return map[string]ruleCall{
		"cidr_not_in": signed(map[string]any{"param": "cidr",
			"ranges": list("private", "reserved", "loopback", "link_local")}),
		"cidr_prefix_min":          signed(map[string]any{"param": "cidr", "v4": 24, "v6": 48}),
		"cidr_disjoint":            signed(map[string]any{"param": "cidr", "config": "config.never_block"}),
		"in_config":                signed(map[string]any{"param": "str", "config": "config.repos"}),
		"attachment_items_max":     signed(map[string]any{"param": "file", "max": 30}),
		"outside_window":           signed(map[string]any{"config": "config.freeze"}),
		"no_active_overlap":        stored(map[string]any{"param": "cidr"}),
		"pr_of_run":                stored(map[string]any{"pr": "pr"}),
		"head_sha_current":         stored(map[string]any{"pr": "pr", "sha": "head"}),
		"attachment_paths_changed": stored(map[string]any{"param": "file", "pr": "pr"}),
		"once_per_run":             stored(map[string]any{"pr": "pr"}),
		"no_open_duplicate":        stored(map[string]any{"param": "str"}),
		"evidence_not_marked": stored(map[string]any{"param": "evidence",
			"markings": list("security", "data:customer", "pii")}),
		"check_run_passed":       stored(map[string]any{"check_run": "check", "digest": "head", "max_age": 86400}),
		"digest_running":         stored(map[string]any{"service": "service", "env": "env", "digest": "head"}),
		"digest_deployed_before": stored(map[string]any{"service": "service", "env": "env", "digest": "head"}),
		"no_open_incident":       stored(map[string]any{"service": "service", "severities": list("sev1", "sev2")}),
		"matchers_single_alert":  stored(map[string]any{"matchers": "matchers", "alert": "alert"}),
		"slo_alert_has_incident": stored(map[string]any{"alert": "alert"}),
		"active_mutes_max":       stored(map[string]any{"alert": "alert", "max": 20}),
		"mute_of_alert":          stored(map[string]any{"mute": "mute", "alert": "alert"}),
		"review_of_pr":           stored(map[string]any{"review_id": "str", "pr": "pr"}),
	}
}

// ruleAction은 규칙 하나를 부르는 정의임. optional_로 시작하는 파라미터는 필수가 아님.
func ruleAction(t *testing.T, name string, args map[string]any, stages []string) fstest.MapFS {
	t.Helper()
	const head = `api_version: action_type.v1
id: probe
version: auto
description: 시험
owner_team: team:x
risk: medium
executor: guard
target: {param: cidr, object_type: IpBlock, creates: true}
parameters:
  - {name: cidr, type: cidr, required: true}
  - {name: optional_cidr, type: cidr, required: false}
  - {name: str, type: string, max_bytes: 64, required: true}
  - {name: optional_str, type: string, max_bytes: 64, required: false}
  - {name: file, type: attachment, max_bytes: 64, required: true}
  - {name: head, type: sha, required: true}
  - {name: env, type: enum, values: [prod], required: true}
  - {name: matchers, type: string_list, max_items: 2, max_item_bytes: 8, required: true}
  - {name: evidence, type: object_ref, object_types: [Alert, Incident], required: true}
  - {name: pr, type: object_ref, object_types: [PullRequest], required: true}
  - {name: optional_pr, type: object_ref, object_types: [PullRequest], required: false}
  - {name: check, type: object_ref, object_types: [CheckRun], required: true}
  - {name: service, type: object_ref, object_types: [Service], required: true}
  - {name: alert, type: object_ref, object_types: [Alert], required: true}
  - {name: mute, type: object_ref, object_types: [Mute], required: true}
  - {name: optional_mute, type: object_ref, object_types: [Mute], required: false}
proposers: {roles: [member]}
submission: {approvals: 1, approver_roles: [member], role_scope: global, distinct: true, self_approval: forbid, bind_sha: none, expires_in: 60}
effect: {handler: probe, idempotency_key: proposal_id, readback: required}
ontology_edits: []
revert: {kind: none}
limits: {per_target_open_proposals: 1, per_day: 1}
audit: {sensitive_params: [], record: []}
`
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(head), &doc); err != nil {
		t.Fatal(err)
	}
	doc["validation"] = []any{map[string]any{
		"id": "v", "rule": map[string]any{"name": name, "args": args}, "stages": stages,
	}}
	return fstest.MapFS{"actions/probe.yaml": marshalled(t, doc)}
}

const probeRule = "actions/probe.yaml#/validation/0"

func with(args map[string]any, name string, value any) map[string]any {
	out := maps.Clone(args)
	out[name] = value
	return out
}

func TestActionRules(t *testing.T) {
	for name, call := range ruleCalls() {
		t.Run(name, func(t *testing.T) {
			wantPass(t, ruleAction(t, name, call.args, call.stages))
			for arg := range call.args {
				rest := maps.Clone(call.args)
				delete(rest, arg)
				want := probeRule + "/rule/args: rule_args"
				// 스키마는 빈 args를 먼저 거부함.
				if len(rest) == 0 {
					want = probeRule + "/rule/args: schema/minProperties"
				}
				wantProblems(t, ruleAction(t, name, rest, call.stages), want)
				// 어느 종류에도 맞지 않는 값임.
				wantProblems(t, ruleAction(t, name, with(call.args, arg, 12345678), call.stages),
					probeRule+"/rule/args/"+arg+": rule_arg")
			}
			other := []string{"propose", "sign"}
			if len(call.stages) == 2 {
				other = []string{"propose", "sign", "execute"}
			}
			wantProblems(t, ruleAction(t, name, call.args, other), probeRule+"/stages: rule_stages")
		})
	}
}

func TestActionRuleArgKinds(t *testing.T) {
	calls := ruleCalls()
	cases := []struct {
		rule, arg string
		value     any
		ok        bool
	}{
		{"cidr_prefix_min", "v4", 1, true},
		{"cidr_prefix_min", "v4", 32, true},
		{"cidr_prefix_min", "v4", 0, false},
		{"cidr_prefix_min", "v4", 33, false},
		{"cidr_prefix_min", "v6", 128, true},
		{"cidr_prefix_min", "v6", 129, false},
		{"cidr_prefix_min", "v4", "24", false},
		{"attachment_items_max", "max", 1000, true},
		{"attachment_items_max", "max", 1001, false},
		{"check_run_passed", "max_age", 604800, true},
		{"check_run_passed", "max_age", 604801, false},
		{"active_mutes_max", "max", 1000, true},
		{"active_mutes_max", "max", 0, false},
		{"cidr_not_in", "ranges", []any{"private"}, true},
		{"cidr_not_in", "ranges", []any{}, false},
		{"cidr_not_in", "ranges", []any{"private", "private"}, false},
		{"cidr_not_in", "ranges", "private", false},
		{"cidr_not_in", "ranges", []any{1}, false},
		{"evidence_not_marked", "markings", []any{"secret"}, false},
		{"no_open_incident", "severities", []any{"sev3"}, false},
		{"cidr_disjoint", "config", "never_block", false},
		{"cidr_disjoint", "param", "optional_cidr", false},
		{"cidr_disjoint", "param", "ghost", false},
		{"cidr_disjoint", "param", "str", false},
		{"pr_of_run", "pr", "optional_pr", false},
		{"pr_of_run", "pr", "service", false},
		{"pr_of_run", "pr", "evidence", false},
		{"pr_of_run", "pr", "str", false},
		{"mute_of_alert", "mute", "optional_mute", false},
		{"mute_of_alert", "mute", "alert", false},
		{"mute_of_alert", "alert", "mute", false},
		{"mute_of_alert", "alert", "evidence", false},
		{"review_of_pr", "review_id", "optional_str", false},
		{"review_of_pr", "review_id", "pr", false},
		{"review_of_pr", "pr", "optional_pr", false},
		{"review_of_pr", "pr", "service", false},
		{"review_of_pr", "pr", "str", false},
	}
	for _, tc := range cases {
		call := calls[tc.rule]
		files := ruleAction(t, tc.rule, with(call.args, tc.arg, tc.value), call.stages)
		if tc.ok {
			wantPass(t, files)
			continue
		}
		wantProblems(t, files, probeRule+"/rule/args/"+tc.arg+": rule_arg")
	}
}

func TestActionRuleNames(t *testing.T) {
	want := []string{
		"active_mutes_max", "attachment_items_max", "attachment_paths_changed", "check_run_passed", "cidr_disjoint",
		"cidr_not_in", "cidr_prefix_min", "digest_deployed_before", "digest_running", "evidence_not_marked",
		"head_sha_current", "in_config", "matchers_single_alert", "mute_of_alert", "no_active_overlap",
		"no_open_duplicate", "no_open_incident", "once_per_run", "outside_window", "pr_of_run", "review_of_pr",
		"slo_alert_has_incident",
	}
	if got := RuleNames(); !slices.Equal(got, want) {
		t.Errorf("규칙 %v, 원함 %v", got, want)
	}
}

// brokenFS는 path를 읽을 때 실패함.
type brokenFS struct {
	fstest.MapFS
	path string
}

var errBroken = errors.New("읽기 실패")

func (b brokenFS) ReadFile(name string) ([]byte, error) {
	if name == b.path {
		return nil, errBroken
	}
	return b.MapFS.ReadFile(name)
}

func (b brokenFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == b.path {
		return nil, errBroken
	}
	return b.MapFS.ReadDir(name)
}

func TestActionFiles(t *testing.T) {
	wantProblems(t, fstest.MapFS{}, "actions#: no_actions")
	wantProblems(t, fstest.MapFS{"actions": {Mode: fs.ModeDir}}, "actions#: no_actions")
	wantProblems(t, fstest.MapFS{"actions/x.yml": yamlFile(unblockIP)}, "actions/x.yml#: unexpected_file")
	wantProblems(t, fstest.MapFS{"actions/sub.yaml/x.yaml": yamlFile(unblockIP)}, "actions/sub.yaml#: unexpected_file")
	wantProblems(t, fstest.MapFS{"actions/x.yaml": yamlFile("")}, "actions/x.yaml#: yaml")
	wantProblems(t, fstest.MapFS{"actions/x.yaml": yamlFile("id: a\nid: b\n")}, "actions/x.yaml#: yaml")

	for _, path := range []string{"actions", "actions/block_ip.yaml"} {
		actions, err := newActionValidator(t).LoadActions(brokenFS{baseActions(), path}, actionSet(t))
		var ps Problems
		if !errors.Is(err, errBroken) || errors.As(err, &ps) || actions != nil || !strings.Contains(err.Error(), path) {
			t.Errorf("%s: %v, %v", path, actions, err)
		}
	}
}

// LoadActions도 LoadSet과 같은 파일 읽기를 씀.
func TestActionMergeKeyAndNonUTF8(t *testing.T) {
	wantProblems(t, fstest.MapFS{"actions/x.yaml": yamlFile("target: {<<: [{creates: true}, {creates: false}]}\n")},
		"actions/x.yaml#/target/<<: merge_key")
	wantProblems(t, fstest.MapFS{"actions/x.yaml": yamlFile("parameters: [{values: [!!binary /w==]}]\n")},
		"actions/x.yaml#/parameters/0/values/0: schema/value")
}

func TestActionSetChecksWaitForFiles(t *testing.T) {
	files := baseActions()
	files["actions/unblock_ip.yaml"] = yamlFile(replaced(t, unblockIP, "risk: medium", "risk: severe"))
	wantProblems(t, files, "actions/unblock_ip.yaml#/risk: schema/enum")
}

func TestActionProblemsSorted(t *testing.T) {
	files := baseActions()
	files["actions/block_ip.yaml"] = yamlFile(replaced(t, blockIP,
		"cidr: {param: cidr}", "seen_in: {param: cidr}", "reason: {proposal: reason}", "hits: {const: 1}"))
	files["actions/unblock_ip.yaml"] = yamlFile(replaced(t, unblockIP, "record: [ip_block]", "record: [ghost]"))
	want := []string{
		"actions/block_ip.yaml#/ontology_edits/0/set/hits: edit_writer",
		"actions/block_ip.yaml#/ontology_edits/0/set/seen_in: edit_writer",
		"actions/unblock_ip.yaml#/audit/record/0: unknown_parameter",
	}
	for range 50 {
		wantProblems(t, files, want...)
	}
}

func TestActionHandlers(t *testing.T) {
	actions := wantPass(t, baseActions())
	handlers, err := ReadHandlers([]byte("block_ip\n"))
	if err != nil {
		t.Fatal(err)
	}
	// post_review_comment는 publisher라 목록에 없어도 됨.
	want := []string{"actions/unblock_ip.yaml#/effect/handler: unknown_handler"}
	if got := where(CheckHandlers(actions, handlers)); !slices.Equal(got, want) {
		t.Errorf("오류 %q, 원함 %q", got, want)
	}
	if got := CheckHandlers(actions, []string{"block_ip", "unblock_ip"}); got != nil {
		t.Errorf("오류 %v", got)
	}
	for _, bad := range []string{"", "\n", "a\n\nb\n", "a\na\n", "# 주석\n", "Block\n", "a b\n", "a\r\n"} {
		if got, err := ReadHandlers([]byte(bad)); err == nil {
			t.Errorf("%q를 받음: %v", bad, got)
		}
	}
}

func TestActionBots(t *testing.T) {
	actions := wantPass(t, baseActions())
	read := func(files fstest.MapFS) map[string][]string {
		t.Helper()
		bots, err := ReadBots(files)
		if err != nil {
			t.Fatal(err)
		}
		return bots
	}
	ok := read(fstest.MapFS{
		"ops-board/bot.yaml":  yamlFile("id: ops-board\nactions: [block_ip]\nextra: 1\n"),
		"review-bot/bot.yaml": yamlFile("id: review-bot\nactions: [post_review_comment]\n"),
		"notes.txt":           yamlFile("x"),
	})
	if got := CheckBots(actions, ok); got != nil {
		t.Errorf("오류 %v", got)
	}
	bad := read(fstest.MapFS{"ops-board/bot.yaml": yamlFile("id: ops-board\nactions: []\n")})
	want := []string{
		"actions/block_ip.yaml#/proposers/bots/0: bot_action_missing",
		"actions/post_review_comment.yaml#/proposers/bots/0: unknown_bot",
	}
	if got := where(CheckBots(actions, bad)); !slices.Equal(got, want) {
		t.Errorf("오류 %q, 원함 %q", got, want)
	}
	for name, files := range map[string]fstest.MapFS{
		"없음":         {"ops-board/readme": yamlFile("x")},
		"id 다름":      {"ops-board/bot.yaml": yamlFile("id: other\nactions: []\n")},
		"actions 없음": {"ops-board/bot.yaml": yamlFile("id: ops-board\n")},
		"YAML 아님":    {"ops-board/bot.yaml": yamlFile("id: [\n")},
	} {
		if got, err := ReadBots(files); err == nil {
			t.Errorf("%s를 받음: %v", name, got)
		}
	}
}

// 병합 키로 채운 actions는 리뷰에서 보이는 자리에 없음. ReadBots도 정의 파일과 같은 검사를 씀.
func TestActionBotsMergeKeyAndNonUTF8(t *testing.T) {
	for name, c := range map[string]struct {
		body string
		want []string
	}{
		"actions를 채움": {"x: &x {actions: [promote_deploy]}\nid: b\n<<: *x\n", []string{"b/bot.yaml#/<<: merge_key"}},
		"id를 채움":      {"x: &x {id: b}\nactions: []\n<<: *x\n", []string{"b/bot.yaml#/<<: merge_key"}},
		"태그로 적음":      {"id: b\n? !!merge \"<<\"\n: {actions: [promote_deploy]}\n", []string{"b/bot.yaml#/<<: merge_key"}},
		"태그만 붙은 키":    {"id: b\n!!merge actions: [promote_deploy]\n", []string{"b/bot.yaml#/actions: merge_key"}},
		"안쪽 매핑": {"id: b\nactions: []\nlimits: {<<: {a: 1}}\nlist: [{<<: {a: 1}}]\n",
			[]string{"b/bot.yaml#/limits/<<: merge_key", "b/bot.yaml#/list/0/<<: merge_key"}},
		"UTF-8 아님": {"id: b\nactions: [!!binary /w==]\n", []string{"b/bot.yaml#/actions/0: schema/value"}},
	} {
		t.Run(name, func(t *testing.T) {
			bots, err := ReadBots(fstest.MapFS{"b/bot.yaml": yamlFile(c.body)})
			var ps Problems
			if !errors.As(err, &ps) || bots != nil {
				t.Fatalf("거부하지 않음: %v, %v", bots, err)
			}
			if got := where(ps); !slices.Equal(got, c.want) {
				t.Errorf("오류 %q, 원함 %q", got, c.want)
			}
		})
	}
	// 병합 태그가 붙은 값을 가리키는 별칭 키는 yaml.v3가 병합하지 않으므로 보통 키임.
	aliased, err := ReadBots(fstest.MapFS{"b/bot.yaml": yamlFile("x: &m <<\n*m : {actions: [promote_deploy]}\nid: b\nactions: [block_ip]\n")})
	if err != nil || !slices.Equal(aliased["b"], []string{"block_ip"}) {
		t.Errorf("별칭 키: %v, %v", aliased, err)
	}
	// 따옴표를 친 "<<"는 보통 키라서 actions를 채우지 못함.
	bots, err := ReadBots(fstest.MapFS{"b/bot.yaml": yamlFile("id: b\nactions: [block_ip]\n\"<<\": {actions: [promote_deploy]}\n")})
	if err != nil || !slices.Equal(bots["b"], []string{"block_ip"}) {
		t.Errorf("%v, %v", bots, err)
	}
}

// 봇이 실제로 쓰는 목록과 대조한 목록이 달라지지 않도록 bot.yaml도 문서 하나만 받음.
func TestActionBotsSingleDocument(t *testing.T) {
	const bot = "id: b\nactions: [a]\n"
	for name, body := range map[string]string{
		"actions를 다시 적음": bot + "---\nactions: [c]\n",
		"같은 문서":          bot + "---\n" + bot,
		"빈 문서":           bot + "---\n",
		"문서 끝 표시 뒤":      bot + "...\n---\nactions: [c]\n",
		"첫 문서가 비어 있음":    "---\n---\n" + bot,
		"깨진 둘째 문서":       bot + "---\nactions: [\n",
	} {
		t.Run(name, func(t *testing.T) {
			bots, err := ReadBots(fstest.MapFS{"b/bot.yaml": yamlFile(body)})
			var ps Problems
			if !errors.As(err, &ps) || bots != nil {
				t.Fatalf("거부하지 않음: %v, %v", bots, err)
			}
			if got, want := where(ps), []string{"b/bot.yaml#: yaml"}; !slices.Equal(got, want) {
				t.Errorf("오류 %q, 원함 %q", got, want)
			}
		})
	}
	// 정의 파일과 같은 parse를 쓰므로 빈 파일과 읽지 않는 필드의 중복 키도 거부함.
	for _, body := range []string{"", bot + "limits: {x: 1, x: 2}\n"} {
		bots, err := ReadBots(fstest.MapFS{"b/bot.yaml": yamlFile(body)})
		var ps Problems
		if !errors.As(err, &ps) || !slices.Equal(where(ps), []string{"b/bot.yaml#: yaml"}) || bots != nil {
			t.Errorf("%q: %v, %v", body, bots, err)
		}
	}
	// 시작과 끝 표시만 있는 파일은 문서가 하나임.
	for _, body := range []string{"---\n" + bot, bot + "...\n", "---\n" + bot + "...\n# 끝\n"} {
		bots, err := ReadBots(fstest.MapFS{"b/bot.yaml": yamlFile(body)})
		if err != nil || !slices.Equal(bots["b"], []string{"a"}) {
			t.Errorf("%q: %v, %v", body, bots, err)
		}
	}
}
