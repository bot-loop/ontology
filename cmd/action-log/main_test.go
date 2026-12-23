package main

import (
	"bytes"
	"errors"
	"net"
	"strings"
	"testing"

	"ontology/actionlog"
)

func TestUsage(t *testing.T) {
	for name, args := range map[string][]string{
		"하위 명령 없음":             nil,
		"모르는 하위 명령":            {"repair"},
		"모르는 옵션":               {"verify", "-fix"},
		"틀린 anchor":            {"verify", "-anchor", "3:zz"},
		"틀린 after":             {"verify", "-after", "3"},
		"남은 인자":                {"verify", "-bodies", "true"},
		"export의 옵션":           {"export", "-bodies"},
		"export의 남은 인자":        {"export", "today"},
		"export의 버킷 없음":        {"export"},
		"verify-export의 버킷 없음": {"verify-export"},
		"backup의 버킷 없음":        {"backup"},
		"restore의 버킷 없음":       {"restore"},
		"둘째 anchor만 틀림":        {"verify", "-anchor", "0:" + strings.Repeat("0", 64), "-anchor", "1"},
	} {
		t.Setenv("ACTION_LOG_WORM_BUCKET", "")
		t.Setenv("ACTION_LOG_BODY_BUCKET", "")
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != 2 || stdout.Len() > 0 || stderr.Len() == 0 {
			t.Errorf("%s: 종료 코드 %d, 표준 출력 %q, 표준 오류 %q", name, code, &stdout, &stderr)
		}
	}
}

// closedPort는 방금 닫은 포트라 접속이 거부되는 주소.
func closedPort(t *testing.T) (host, port string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host, port, err = net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return host, port
}

func TestUnreachableServer(t *testing.T) {
	host, port := closedPort(t)
	t.Setenv("PGHOST", host)
	t.Setenv("PGPORT", port)
	t.Setenv("PGUSER", "ontology")
	t.Setenv("PGPASSWORD", "unprinted")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"verify", "-bodies"}, &stdout, &stderr); code != 3 || stdout.Len() > 0 {
		t.Errorf("종료 코드 %d, 표준 출력 %q", code, &stdout)
	}
	if got := stderr.String(); !strings.HasPrefix(got, "검사하지 못함: ") || strings.Contains(got, "unprinted") {
		t.Errorf("표준 오류 %q", got)
	}
}

func TestUnreachableStore(t *testing.T) {
	host, port := closedPort(t)
	for name, value := range map[string]string{
		"PGHOST": host, "PGPORT": port, "PGUSER": "ontology", "AWS_ENDPOINT_URL_S3": "http://" + net.JoinHostPort(host, port), "AWS_MAX_ATTEMPTS": "1",
		"AWS_ACCESS_KEY_ID": "test", "AWS_SECRET_ACCESS_KEY": "unprinted", "ACTION_LOG_WORM_BUCKET": "worm", "ACTION_LOG_BODY_BUCKET": "body",
	} {
		t.Setenv(name, value)
	}
	for _, args := range [][]string{{"export"}, {"verify-export"}, {"backup"}, {"restore", "-bodies"}} {
		var stdout, stderr bytes.Buffer
		code := run(args, &stdout, &stderr)
		if got := stderr.String(); code != 3 || stdout.Len() > 0 || !strings.HasPrefix(got, args[0]+" 실패: ") || strings.Contains(got, "unprinted") {
			t.Errorf("%q: 종료 코드 %d, 표준 출력 %q, 표준 오류 %q", args, code, &stdout, got)
		}
	}
}

type fullDisk struct{}

func (fullDisk) Write([]byte) (int, error) { return 0, errors.New("쓸 자리가 없음") }

func TestConclude(t *testing.T) {
	intact := actionlog.Report{Head: actionlog.Point{Seq: 12, Hash: actionlog.Hash{0xab}}, Rows: 12, Erased: 2}
	broken := intact
	broken.Breaks = []actionlog.Break{{Code: actionlog.SeqGap, Seq: 7}, {Code: actionlog.BodyChanged, Seq: 9, Record: "approval:1"}}
	summary := "행 12개, 지운 기록 2개, 머리 12:ab" + strings.Repeat("0", 62) + "\n"

	var stdout, stderr bytes.Buffer
	if code := conclude(intact, nil, &stdout, &stderr); code != 0 || stdout.String() != summary || stderr.Len() > 0 {
		t.Errorf("어긋남 없음: 종료 코드 %d, 표준 출력 %q, 표준 오류 %q", code, &stdout, &stderr)
	}
	stdout.Reset()
	want := "seq_gap 7\nbody_changed 9 approval:1\n" + summary
	if code := conclude(broken, nil, &stdout, &stderr); code != 1 || stdout.String() != want || stderr.Len() > 0 {
		t.Errorf("어긋남 둘: 종료 코드 %d, 표준 출력 %q, 표준 오류 %q", code, &stdout, &stderr)
	}
	if code := conclude(intact, nil, fullDisk{}, &stderr); code != 3 || stderr.Len() == 0 {
		t.Errorf("찍지 못함: 종료 코드 %d, 표준 오류 %q", code, &stderr)
	}
}
