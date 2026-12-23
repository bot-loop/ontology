package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"

	"ontology/collect/core"
	"ontology/collect/issue"
)

func init() {
	sources["issue"] = func(ctx context.Context) (core.Source, error) { return newIssue(ctx) }
	commands["reconcile-issue"] = runReconcileIssue
}

// runReconcileIssue는 설정한 출처의 이슈 전체를 저장된 것과 한 번 맞추고 끝남.
func runReconcileIssue(ctx context.Context, args []string, stderr io.Writer) int {
	if len(args) > 0 {
		_, _ = fmt.Fprintf(stderr, "모르는 인자 %q\n", args)
		return 2
	}
	if err := reconcileIssue(ctx, stderr); err != nil {
		_, _ = fmt.Fprintln(stderr, "reconcile-issue:", err)
		return 1
	}
	return 0
}

func reconcileIssue(ctx context.Context, stderr io.Writer) error {
	source, err := newIssue(ctx)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(stderr, nil))
	report, err := source.Reconcile(ctx, log)
	log.Info("재대조", "source", "issue", "listed", report.Listed, "drift", report.Drift, "invalid", report.Invalid, "finished", err == nil)
	return err
}

// newIssue의 DB 풀은 프로세스가 끝날 때까지 씀.
func newIssue(ctx context.Context) (*issue.Source, error) {
	pool, err := open(ctx, "ONTOLOGY_DATABASE_URL")
	if err != nil {
		return nil, err
	}
	source, err := issue.New(issueConfig(), pool)
	if err != nil {
		pool.Close()
		return nil, err
	}
	return source, nil
}

func issueConfig() issue.Config {
	return issue.Config{
		GitHubTokenFile: os.Getenv("ISSUE_GITHUB_TOKEN_FILE"),
		GitHubRepos:     os.Getenv("ISSUE_GITHUB_REPOS"),
		JiraURL:         os.Getenv("ISSUE_JIRA_URL"),
		JiraUser:        os.Getenv("ISSUE_JIRA_USER"),
		JiraTokenFile:   os.Getenv("ISSUE_JIRA_TOKEN_FILE"),
		JiraProjects:    os.Getenv("ISSUE_JIRA_PROJECTS"),
	}
}
