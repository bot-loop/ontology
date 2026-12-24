package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"ontology/collect/access"
	"ontology/collect/core"
	"ontology/collect/github"
)

func TestRunAccess_RejectsBadSetup(t *testing.T) {
	const unreachable = "postgres://u:secret@127.0.0.1:1/db?sslmode=disable&connect_timeout=1"
	built := func(context.Context) (core.Source, error) { return &github.Source{}, nil }
	for name, c := range map[string]struct {
		args          []string
		source        func(context.Context) (core.Source, error)
		objects, want string
		code          int
	}{
		"모르는 인자":   {[]string{"access", "all"}, built, unreachable, "모르는 인자", 2},
		"빈 설정":     {[]string{"access"}, sources["github"], unreachable, "GITHUB_APP_ID가 비어 있음", 3},
		"다른 수집기":   {[]string{"access"}, func(context.Context) (core.Source, error) { return nil, nil }, unreachable, "접근 목록을 읽지 못함", 3},
		"주소 없음":    {[]string{"access"}, built, "", "ONTOLOGY_DATABASE_URL가 비어 있음", 3},
		"닿지 않는 DB": {[]string{"access"}, built, unreachable, "ONTOLOGY_DATABASE_URL", 3},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GITHUB_APP_ID", "")
			t.Setenv("ONTOLOGY_DATABASE_URL", c.objects)
			before := sources
			t.Cleanup(func() { sources = before })
			sources = map[string]func(context.Context) (core.Source, error){"github": c.source}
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

func TestAccessExitCode(t *testing.T) {
	for _, c := range []struct {
		report access.Report
		want   int
	}{
		{access.Report{Repos: 2, Unlinked: 3, Marked: 4}, 0},
		{access.Report{Repos: 2, Failed: 1}, 1},
		{access.Report{Repos: 2, Stale: 1}, 1},
	} {
		if got := accessExitCode(c.report); got != c.want {
			t.Errorf("%+v: %d, 기대값 %d", c.report, got, c.want)
		}
	}
}

func TestTogether(t *testing.T) {
	broken := errors.New("워커가 멈춤")
	stopped := false
	err := together(t.Context(),
		func(context.Context) error { return broken },
		func(ctx context.Context) error {
			<-ctx.Done()
			stopped = true
			return nil
		})
	if !errors.Is(err, broken) || !stopped {
		t.Errorf("%v, 다른 쪽이 끝남: %t", err, stopped)
	}
}
