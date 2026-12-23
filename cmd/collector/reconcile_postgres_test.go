//go:build integration

package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ontology/collect/reconcile"
	"ontology/internal/pgtest"
)

// 설정한 출처마다 재대조가 하나씩 생기고 그 출처의 유형을 맞춤.
func TestReconcileJobs(t *testing.T) {
	pgtest.Deploy(t)
	t.Cleanup(func() { // reconcileJobs의 풀은 프로세스가 끝날 때까지 열려 있어 DB를 지우지 못함
		pgtest.Run(t, pgtest.As("", "-c", "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()"))
	})
	dir := t.TempDir()
	file := func(name, content string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	database := func(user string) string {
		return (&url.URL{Scheme: "postgres", User: url.UserPassword(user, pgtest.Password), Path: pgtest.Database,
			Host: net.JoinHostPort(os.Getenv("PGHOST"), os.Getenv("PGPORT"))}).String()
	}
	tools := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := map[string]string{
			"/api/v2/alerts":          `[]`,
			"/rest/api/2/project/PAY": `{"key": "PAY"}`,
			"/rest/api/2/search": `{"total": 1, "issues": [{"id": "1", "key": "PAY-1", "fields": {"project": {"key": "PAY"}, "summary": "제목",
				"status": {"name": "할 일", "statusCategory": {"key": "new"}}, "updated": "2026-12-24T10:00:00.123+0900"}}]}`,
		}[r.URL.Path]
		if reply == "" {
			w.WriteHeader(http.StatusNotFound)
		}
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(tools.Close)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const updated = `"updated_at": "2026-12-24T00:00:00Z", "markings": []`
	setOps(t, map[string]string{
		"ONTOLOGY_DATABASE_URL": database("ontology_sync"), "ONTOLOGY_API_DATABASE_URL": database("ontology_api"),
		"ALERTMANAGER_URL": tools.URL, "ALERTMANAGER_SECURITY_MATCHER": "team=security",
		"INCIDENT_FILE":      file("incident.json", `[{"id": "1", `+updated+`}]`),
		"DEPLOY_FILE":        file("deploy.json", `[{"id": "1", `+updated+`}, {"id": "2", `+updated+`}]`),
		"GATEWAY_BLOCKLISTS": "edge-1=" + file("blocks.json", `{"version": 1, "entries": []}`),
	})
	for name, value := range map[string]string{
		"GITHUB_APP_ID": "1", "GITHUB_APP_INSTALLATION_ID": "2",
		"GITHUB_APP_PRIVATE_KEY_FILE": file("key.pem", string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))),
		"ISSUE_GITHUB_TOKEN_FILE":     "", "ISSUE_GITHUB_REPOS": "", "ISSUE_JIRA_USER": "",
		"ISSUE_JIRA_URL": tools.URL, "ISSUE_JIRA_TOKEN_FILE": file("jira", "token"), "ISSUE_JIRA_PROJECTS": "PAY=public",
	} {
		t.Setenv(name, value)
	}
	pgtest.Run(t, pgtest.As("", "-c", `INSERT INTO obj_ip_block (id, source_system, source_version, observed_at, markings, cidr, gateway, expires_at, applied_at, readback_ok)
		VALUES ('ip_block:1', 'ontology', '1', now(), '{security}', '198.51.100.1/32', 'edge-1', now() + interval '1 day', now(), true)`))

	jobs, err := reconcileJobs(t.Context(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, job := range jobs {
		ids = append(ids, strings.TrimPrefix(job.ID(), "reconcile-"))
		if job.Source == "github" { // 실제 api.github.com을 부름
			continue
		}
		want := map[string]reconcile.Report{"Issue": {Listed: 1, Drift: 1}, "Incident": {Drift: 1}, "Deploy": {Drift: 2}, "IpBlock": {Drift: 1}}[job.Type]
		if got, err := job.Run(t.Context()); err != nil || got != want {
			t.Errorf("%s: %+v, %v, 기대값 %+v", job.ID(), got, err, want)
		}
	}
	slices.Sort(ids)
	if want := []string{"alert-Alert", "deploy-Deploy", "gateway:edge-1-IpBlock", "github-CheckRun", "github-Commit", "github-PullRequest", "github-Repo",
		"incident-Incident", "issue-Issue"}; !slices.Equal(ids, want) {
		t.Errorf("재대조 %q, 기대값 %q", ids, want)
	}
}
