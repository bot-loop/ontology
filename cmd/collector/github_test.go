package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewGitHub_RejectsBadSetup(t *testing.T) {
	key := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(key, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ app, installation, file, want string }{
		"App ID 없음":  {"", "2", key, "GITHUB_APP_ID가 비어 있음"},
		"설치 ID 없음":   {"1", "", key, "GITHUB_APP_INSTALLATION_ID가 비어 있음"},
		"키 파일 이름 없음": {"1", "2", "", "GITHUB_APP_PRIVATE_KEY_FILE"},
		"키 파일이 없음":   {"1", "2", key + ".missing", "GITHUB_APP_PRIVATE_KEY_FILE"},
		"잘못된 키":      {"1", "2", key, "PEM이 아님"},
	} {
		t.Setenv("GITHUB_APP_ID", c.app)
		t.Setenv("GITHUB_APP_INSTALLATION_ID", c.installation)
		t.Setenv("GITHUB_APP_PRIVATE_KEY_FILE", c.file)
		t.Setenv("ONTOLOGY_DATABASE_URL", "")
		_, err := sources["github"](t.Context())
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v. 기대값 %q", name, err, c.want)
		}
	}
}
