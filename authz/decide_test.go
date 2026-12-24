package authz

import (
	"os"
	"strings"
	"testing"
)

func TestReadConfig(t *testing.T) {
	data, err := os.ReadFile("testdata/roles.json")
	if err != nil {
		t.Fatal(err)
	}
	sample := string(data)
	config, err := ReadConfig(strings.NewReader(sample))
	if err != nil {
		t.Fatal(err)
	}
	if got := config.Roles["ontology-editor"]; len(got) != 1 || got[0] != "team:platform" {
		t.Errorf("ontology-editor의 그룹 %q", got)
	}
	for name, change := range map[string][2]string{
		"다른 버전":        {"authz_roles.v1", "authz_roles.v2"},
		"버전이 없음":       {`"api_version": "authz_roles.v1",`, ""},
		"모르는 역할":       {`"analyst": [],`, `"analyst": [], "viewer": [],`},
		"빠진 역할":        {`"analyst": [],`, ""},
		"null인 역할":     {`"analyst": [],`, `"analyst": null,`},
		"모르는 표지":       {`"data:customer": [],`, `"data:customer": [], "repo:1": [],`},
		"빠진 표지":        {`"data:customer": [],`, ""},
		"null인 표지":     {`"data:customer": [],`, `"data:customer": null,`},
		"team:이 없는 그룹": {`["team:oncall"]`, `["oncall"]`},
		"빈 slug":       {`["team:oncall"]`, `["team:"]`},
		"null인 그룹":     {`["team:oncall"]`, `[null]`},
		"겹친 역할":        {`"analyst": [],`, `"analyst": [], "analyst": ["team:oncall"],`},
		"겹친 필드":        {`"roles": {`, `"roles": {}, "roles": {`},
		"모르는 필드":       {`"roles": {`, `"note": "", "roles": {`},
		"대소문자가 다른 필드":  {`"roles": {`, `"Roles": {`},
		"뒤에 남은 글":      {"\n}\n", "\n}\n{}"},
		"JSON이 끝나지 않음": {"\n}\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			text := strings.Replace(sample, change[0], change[1], 1)
			if text == sample {
				t.Fatalf("바꿀 글 %q가 없음", change[0])
			}
			if config, err := ReadConfig(strings.NewReader(text)); err == nil || config.Roles != nil {
				t.Errorf("오류 %v, 설정 %v", err, config)
			}
		})
	}
}

func TestHolds(t *testing.T) {
	s := Subject{markings: []string{"repo:1", "security", "team:payments"}, roles: []string{"admin"}}
	for _, c := range []struct {
		subject    Subject
		role, team string
		want       bool
	}{
		{s, "admin", "", true},
		{s, "admin", "team:payments", true},
		{s, "admin", "team:other", false},
		{s, "admin", "payments", false},
		{s, "analyst", "", false},
		{s, "analyst", "team:payments", false},
		{s, "member", "team:payments", true},
		{s, "member", "team:other", false},
		{s, "member", "", false},
		{s, "member", "repo:1", false},
		{s, "admin", "repo:1", false},
		{s, "security", "", false}, // 표지는 역할이 아님
		{Subject{}, "admin", "", false},
		{Subject{}, "member", "team:payments", false},
	} {
		if got := c.subject.Holds(c.role, c.team); got != c.want {
			t.Errorf("Holds(%q, %q) = %t", c.role, c.team, got)
		}
	}
}

func TestValidRoles(t *testing.T) {
	for _, c := range []struct {
		roles []string
		team  string
		want  bool
	}{
		{[]string{"security-approver", "admin"}, "", true},
		{[]string{"release-approver", "member"}, "team:payments", true},
		{nil, "", false},
		{[]string{"member"}, "", false},
		{[]string{"admin", "viewer"}, "", false},
		{[]string{"admin", ""}, "", false},
		{[]string{"security"}, "", false},
	} {
		if got := ValidRoles(c.roles, c.team); got != c.want {
			t.Errorf("ValidRoles(%q, %q) = %t", c.roles, c.team, got)
		}
	}
}
