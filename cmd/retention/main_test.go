package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunRejectsBadArguments(t *testing.T) {
	for _, args := range [][]string{nil, {"clean"}, {"run", "13"}} {
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "retention run") || stdout.Len() > 0 {
			t.Errorf("%q: 종료 코드 %d, 출력 %q, 오류 %q", args, code, stdout.String(), stderr.String())
		}
	}
}

// 접속하지 못한 것을 성공으로 끝내지 않음.
func TestRunFailsWithoutServer(t *testing.T) {
	t.Setenv("PGHOST", t.TempDir())
	t.Setenv("TEMPORAL_ADDRESS", "127.0.0.1:1")
	for _, command := range []string{"run", "worker"} {
		var stdout, stderr bytes.Buffer
		if code := run([]string{command}, &stdout, &stderr); code != 1 || !strings.HasPrefix(stderr.String(), "오류:") {
			t.Errorf("%s: 종료 코드 %d, 오류 %q", command, code, stderr.String())
		}
	}
}
