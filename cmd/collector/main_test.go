package main

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"ontology/collect/core"
	"ontology/collect/issue"
)

func TestRun_RejectsBadSetup(t *testing.T) {
	const unreachable = "postgres://u:secret@127.0.0.1:1/db?sslmode=disable&connect_timeout=1"
	broken := func(context.Context) (core.Source, error) { return nil, errors.New("토큰이 없음") }
	for name, c := range map[string]struct {
		args          []string
		source        func(context.Context) (core.Source, error)
		objects, want string
		code          int
	}{
		"모르는 인자":   {[]string{"github"}, nil, unreachable, "모르는 인자", 2},
		"수집기 설정":   {nil, broken, unreachable, "수집기 github: 토큰이 없음", 1},
		"주소 없음":    {nil, nil, "", "ONTOLOGY_DATABASE_URL가 비어 있음", 1},
		"닿지 않는 DB": {nil, nil, unreachable, "ONTOLOGY_DATABASE_URL", 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("ONTOLOGY_DATABASE_URL", c.objects)
			t.Setenv("INBOX_DATABASE_URL", "")
			before := sources
			t.Cleanup(func() { sources = before })
			sources = map[string]func(context.Context) (core.Source, error){}
			if c.source != nil {
				sources["github"] = c.source
			}
			var stderr strings.Builder
			if code := run(t.Context(), c.args, &stderr); code != c.code || !strings.Contains(stderr.String(), c.want) {
				t.Errorf("종료 코드 %d, 출력 %q. 기대값 %d, %q", code, stderr.String(), c.code, c.want)
			}
			if strings.Contains(stderr.String(), "secret") {
				t.Errorf("비밀번호가 출력에 있음: %q", stderr.String())
			}
		})
	}
}

func TestRun_Reconcile(t *testing.T) {
	before := reconcilers
	t.Cleanup(func() { reconcilers = before })
	var fail error
	reconcilers = map[string]func(context.Context, *slog.Logger) error{"github": func(_ context.Context, log *slog.Logger) error {
		log.Info("재대조", "drift", 3)
		return fail
	}}
	for _, c := range []struct {
		args []string
		fail error
		want string
		code int
	}{
		{[]string{"reconcile", "github"}, nil, `"drift":3`, 0},
		{[]string{"reconcile", "github"}, errors.New("출처 오류"), "출처 오류", 1},
		{[]string{"reconcile", "jira"}, nil, "모르는 인자", 2},
		{[]string{"reconcile"}, nil, "모르는 인자", 2},
		{[]string{"reconcile", "github", "x"}, nil, "모르는 인자", 2},
	} {
		fail = c.fail
		var stderr strings.Builder
		if code := run(t.Context(), c.args, &stderr); code != c.code || !strings.Contains(stderr.String(), c.want) {
			t.Errorf("%q: 종료 코드 %d, 출력 %q", c.args, code, stderr.String())
		}
	}
}

func TestIssue(t *testing.T) {
	t.Setenv("ONTOLOGY_DATABASE_URL", "")
	if _, err := sources["issue"](t.Context()); err == nil || !strings.Contains(err.Error(), "ONTOLOGY_DATABASE_URL") {
		t.Errorf("수집: %v", err)
	}
	if err := reconcilers["issue"](t.Context(), slog.New(slog.DiscardHandler)); err == nil || !strings.Contains(err.Error(), "ONTOLOGY_DATABASE_URL") {
		t.Errorf("재대조: %v", err)
	}
	for _, name := range []string{"GITHUB_TOKEN_FILE", "GITHUB_REPOS", "JIRA_URL", "JIRA_USER", "JIRA_TOKEN_FILE", "JIRA_PROJECTS"} {
		t.Setenv("ISSUE_"+name, name)
	}
	want := issue.Config{
		GitHubTokenFile: "GITHUB_TOKEN_FILE", GitHubRepos: "GITHUB_REPOS",
		JiraURL: "JIRA_URL", JiraUser: "JIRA_USER", JiraTokenFile: "JIRA_TOKEN_FILE", JiraProjects: "JIRA_PROJECTS",
	}
	if got := issueConfig(); got != want {
		t.Errorf("설정 %+v, 기대값 %+v", got, want)
	}
}
