package main

import (
	"strings"
	"testing"
)

func TestRunEndpoint_RejectsBadSetup(t *testing.T) {
	const unreachable = "postgres://u:secret@127.0.0.1:1/db?sslmode=disable&connect_timeout=1"
	for name, c := range map[string]struct {
		args               []string
		dir, objects, want string
		code               int
	}{
		"모르는 인자":   {[]string{"endpoint", "all"}, "exports", unreachable, "모르는 인자", 2},
		"폴더 설정 없음": {[]string{"endpoint"}, "", unreachable, "ENDPOINT_EXPORT_DIR가 비어 있음", 1},
		"주소 없음":    {[]string{"endpoint"}, "exports", "", "ONTOLOGY_DATABASE_URL가 비어 있음", 1},
		"닿지 않는 DB": {[]string{"endpoint"}, "exports", unreachable, "ONTOLOGY_DATABASE_URL", 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("ENDPOINT_EXPORT_DIR", c.dir)
			t.Setenv("ONTOLOGY_DATABASE_URL", c.objects)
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
