package github

import (
	"slices"
	"strings"

	"ontology/collect/core"
)

// owners는 CODEOWNERS에서 저장소의 기본 소유 팀과 경로마다의 소유 팀을 읽음.
// 기본 소유 팀은 마지막 * 줄의 첫 팀. 경로는 팀마다 패턴을 파일의 순서대로 모음.
// 사람과 이메일, 다른 조직의 팀은 팀 객체와 이을 수 없어 뺌.
func owners(text, org string) (base, paths []core.LinkEnd) {
	patterns := map[string][]string{}
	for line := range strings.Lines(text) {
		fields := ruleFields(line)
		if len(fields) == 0 {
			continue
		}
		var teams []string
		for _, owner := range fields[1:] {
			name, team, ok := strings.Cut(owner, "/")
			if ok && strings.EqualFold(name, "@"+org) {
				teams = append(teams, "team:"+strings.ToLower(team))
			}
		}
		if fields[0] == "*" { // 뒤의 줄이 앞의 줄을 덮음. 팀이 없는 줄도 덮음
			base = nil
			if len(teams) > 0 {
				base = []core.LinkEnd{{ID: teams[0]}}
			}
			continue
		}
		for _, team := range teams {
			if !slices.Contains(patterns[team], fields[0]) {
				patterns[team] = append(patterns[team], fields[0])
			}
		}
	}
	for team, list := range patterns {
		paths = append(paths, core.LinkEnd{ID: team, Props: map[string]any{"pattern": list}})
	}
	return base, paths
}

// ruleFields는 한 줄을 공백으로 나눔. # 뒤는 주석이고 \ 뒤의 공백은 패턴의 글자임.
func ruleFields(line string) []string {
	line, _, _ = strings.Cut(line, "#")
	var fields []string
	for _, field := range strings.Fields(line) {
		if last := len(fields) - 1; last >= 0 && strings.HasSuffix(fields[last], `\`) {
			fields[last] = strings.TrimSuffix(fields[last], `\`) + " " + field
			continue
		}
		fields = append(fields, field)
	}
	return fields
}
