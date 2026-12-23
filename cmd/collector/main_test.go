package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"ontology/collect/core"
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
		"내보내기 폴더":  {[]string{"endpoint"}, nil, unreachable, "ENDPOINT_EXPORT_DIR가 비어 있음", 1},
		"수집기 설정":   {nil, broken, unreachable, "수집기 github: 토큰이 없음", 1},
		"주소 없음":    {nil, nil, "", "ONTOLOGY_DATABASE_URL가 비어 있음", 1},
		"닿지 않는 DB": {nil, nil, unreachable, "ONTOLOGY_DATABASE_URL", 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("ONTOLOGY_DATABASE_URL", c.objects)
			t.Setenv("INBOX_DATABASE_URL", "")
			t.Setenv("ENDPOINT_EXPORT_DIR", "")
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
