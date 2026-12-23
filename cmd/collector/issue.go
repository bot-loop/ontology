package main

import (
	"context"
	"log/slog"
	"os"

	"ontology/collect/core"
	"ontology/collect/issue"
)

func init() {
	sources["issue"] = func(ctx context.Context) (core.Source, error) { return newIssue(ctx) }
	reconcilers["issue"] = func(ctx context.Context, log *slog.Logger) error {
		source, err := newIssue(ctx)
		if err != nil {
			return err
		}
		report, err := source.Reconcile(ctx, log)
		log.Info("재대조", "source", "issue", "listed", report.Listed, "drift", report.Drift, "invalid", report.Invalid, "finished", err == nil)
		return err
	}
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
