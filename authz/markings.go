// Package authz는 객체의 표지와, 주체가 통과하는 표지와 역할을 정함. 규칙은 docs/design/markings.md와 docs/design/authz.md에 있음.
package authz

import "strings"

// RepoMarkings는 저장소에 딸린 객체의 표지. visibility가 public일 때만 빈 목록이고 빈 값과 모르는 값은 비공개로 봄.
// repo가 repo:<node_id> 모양이 아니면 nil. core.Store.Write는 nil을 거부함.
func RepoMarkings(repo, visibility string) []string {
	if node, ok := strings.CutPrefix(repo, "repo:"); !ok || node == "" {
		return nil
	}
	if strings.EqualFold(visibility, "public") {
		return []string{}
	}
	return []string{repo}
}
