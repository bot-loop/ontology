package github

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
)

const secretRepo = "acme/secret-plan"

func TestRepos(t *testing.T) {
	const second = "https://api.github.com/installation/repositories?per_page=100&page=2"
	first := reply(200, "Link: <"+second+`>; rel="next"`+"\n", `{"repositories":[
		{"node_id":"R_public","full_name":"acme/public","visibility":"public","private":false},
		{"node_id":"R_private","full_name":"acme/private","visibility":"private","private":true},
		{"node_id":"R_internal","full_name":"acme/internal","visibility":"internal","private":true}]}`)
	fake := &fakeGitHub{answer: answers(first, reply(200, "", `{"repositories":[
		{"node_id":"R_unknown","full_name":"acme/unknown","private":false},
		{"node_id":"R_mixed","full_name":"acme/mixed","visibility":"public","private":true},
		{"node_id":"R_half","full_name":"acme/half","visibility":"public"},
		{"node_id":"R_new","full_name":"acme/new","visibility":"secret","private":false}]}`))}
	got, err := newSource(t, fake).Repos(t.Context())
	want := []Repo{
		{"repo:R_public", "acme/public", "public"},
		{"repo:R_private", "acme/private", "private"},
		{"repo:R_internal", "acme/internal", "internal"},
		{"repo:R_unknown", "acme/unknown", "private"},
		{"repo:R_mixed", "acme/mixed", "private"},
		{"repo:R_half", "acme/half", "private"},
		{"repo:R_new", "acme/new", "private"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("%v, %v. 기대값 %v", got, err, want)
	}

	for name, last := range map[string]string{
		"둘째 쪽의 오류":   reply(502, "", ``),
		"ID가 없는 저장소": reply(200, "", `{"repositories":[{"full_name":"`+secretRepo+`"}]}`),
	} {
		fake.answer = answers(first, last)
		if got, err := newSource(t, fake).Repos(t.Context()); err == nil || got != nil || strings.Contains(err.Error(), secretRepo) {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}

func TestReaders(t *testing.T) {
	const second = "https://api.github.com/repositories/1/collaborators?affiliation=all&per_page=100&page=2"
	fake := &fakeGitHub{answer: answers(
		recorded("list-collaborators", "X-Ratelimit-Limit", "Link: <"+second+`>; rel="next"`+"\nX-Ratelimit-Limit"),
		reply(200, "", `[{"login":"denied","permissions":{"pull":false}},{"login":"unknown"},{"login":"hubot","permissions":{"pull":true}}]`),
	)}
	got, err := newSource(t, fake).Readers(t.Context(), Repo{ID: "repo:R_1", FullName: secretRepo})
	if want := []string{"octocat", "hubot"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("%v, %v. 기대값 %v", got, err, want)
	}
	var urls []string
	for _, c := range fake.calls {
		urls = append(urls, c.URL)
	}
	if want := []string{"https://api.github.com/repos/" + secretRepo + "/collaborators?affiliation=all&per_page=100", second}; !slices.Equal(urls, want) {
		t.Errorf("부른 주소 %v, 기대값 %v", urls, want)
	}
}

// 끝까지 읽지 못한 목록을 돌려주면 저장된 목록이 읽은 데까지로 바뀜.
func TestReaders_BrokenPage(t *testing.T) {
	const second = "https://api.github.com/repos/" + secretRepo + "/collaborators?page=2"
	for name, c := range map[string]struct{ next, reply string }{
		"둘째 쪽의 오류": {second, reply(502, "", `{"message":"`+secretRepo+` octocat"}`)},
		"깨진 둘째 쪽":  {second, reply(200, "", `[{"login":"octocat"`)},
		"끊긴 연결":    {second, ""},
		"다른 서버":    {"https://api.github.com.example.com/" + secretRepo, reply(200, "", `[]`)},
	} {
		fake := &fakeGitHub{answer: answers(recorded("list-collaborators", "X-Ratelimit-Limit", "Link: <"+c.next+`>; rel="next"`+"\nX-Ratelimit-Limit"), c.reply)}
		got, err := newSource(t, fake).Readers(t.Context(), Repo{ID: "repo:R_1", FullName: secretRepo})
		if err == nil || got != nil {
			t.Errorf("%s: %v, %v", name, got, err)
			continue
		}
		if text := err.Error(); strings.Contains(text, secretRepo) || strings.Contains(text, "octocat") {
			t.Errorf("%s: 오류에 이름이 있음: %s", name, text)
		}
		if last := fake.calls[len(fake.calls)-1].URL; strings.Contains(last, "example.com") {
			t.Errorf("%s: 다른 서버로 토큰을 보냄: %s", name, last)
		}
	}
	fake := &fakeGitHub{answer: answers(reply(404, "", `{}`))}
	var status *statusError
	if _, err := newSource(t, fake).Readers(t.Context(), Repo{ID: "repo:R_1", FullName: secretRepo}); !errors.As(err, &status) || status.code != http.StatusNotFound {
		t.Errorf("보이지 않는 저장소: %v", err)
	}
}
