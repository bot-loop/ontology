package main

import (
	"strings"
	"testing"
)

func TestRunIDP_RejectsBadSetup(t *testing.T) {
	const unreachable = "postgres://u:secret@127.0.0.1:1/db?sslmode=disable&connect_timeout=1"
	for name, c := range map[string]struct {
		args                []string
		file, objects, want string
		code                int
	}{
		"모르는 인자":   {[]string{"idp", "all"}, "groups.json", unreachable, "모르는 인자", 2},
		"모르는 플래그":  {[]string{"idp", "-force"}, "groups.json", unreachable, "-allow-drop", 2},
		"파일 설정 없음": {[]string{"idp"}, "", unreachable, "IDP_GROUP_FILE이 비어 있음", 3},
		"주소 없음":    {[]string{"idp"}, "groups.json", "", "ONTOLOGY_DATABASE_URL가 비어 있음", 3},
		"닿지 않는 DB": {[]string{"idp", "-allow-drop"}, "groups.json", unreachable, "ONTOLOGY_DATABASE_URL", 3},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("IDP_GROUP_FILE", c.file)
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
