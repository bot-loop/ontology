package authz

import (
	"reflect"
	"testing"
)

func TestRepoMarkings(t *testing.T) {
	const repo = "repo:R_1"
	for _, c := range []struct {
		repo, visibility string
		want             []string
	}{
		{repo, "PUBLIC", []string{}},
		{repo, "public", []string{}},
		{repo, "PRIVATE", []string{repo}},
		{repo, "INTERNAL", []string{repo}},
		{repo, "", []string{repo}},
		{repo, "secret", []string{repo}},
		{"", "PUBLIC", nil},
		{"repo:", "PRIVATE", nil},
		{"pr:R_1#1", "PRIVATE", nil},
	} {
		// 빈 목록은 표지가 없다는 뜻이고 nil은 쓰기를 막으므로 둘을 구분함
		if got := RepoMarkings(c.repo, c.visibility); !reflect.DeepEqual(got, c.want) {
			t.Errorf("RepoMarkings(%q, %q) = %#v, 기대값 %#v", c.repo, c.visibility, got, c.want)
		}
	}
}
