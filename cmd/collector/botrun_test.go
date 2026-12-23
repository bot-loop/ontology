package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

func TestRun_BotrunNeedsSettings(t *testing.T) {
	const unreachable = "postgres://u:secret@127.0.0.1:1/db?sslmode=disable&connect_timeout=1"
	for name, c := range map[string]struct{ address, objects, want string }{
		"받을 주소 없음": {"", unreachable, "OTLP_LISTEN_ADDRESS가 비어 있음"},
		"DB 주소 없음": {"127.0.0.1:0", "", "ONTOLOGY_DATABASE_URL가 비어 있음"},
		"닿지 않는 DB": {"127.0.0.1:0", unreachable, "ONTOLOGY_DATABASE_URL"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("OTLP_LISTEN_ADDRESS", c.address)
			t.Setenv("ONTOLOGY_DATABASE_URL", c.objects)
			var stderr strings.Builder
			if code := run(t.Context(), []string{"botrun"}, &stderr); code != 1 || !strings.Contains(stderr.String(), c.want) {
				t.Errorf("종료 코드 %d, 출력 %q. 기대값 1, %q", code, stderr.String(), c.want)
			}
			if strings.Contains(stderr.String(), "secret") {
				t.Errorf("비밀번호가 출력에 있음: %q", stderr.String())
			}
		})
	}
}

func TestRun_BotrunRejectsArguments(t *testing.T) {
	var stderr strings.Builder
	if code := run(t.Context(), []string{"botrun", "extra"}, &stderr); code != 2 || !strings.Contains(stderr.String(), "extra") {
		t.Errorf("종료 코드 %d, 출력 %q", code, stderr.String())
	}
}

// 배포로 멈출 때 받던 요청을 끊지 않음.
func TestServe_FinishesRequestOnStop(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	finish := make(chan struct{})
	stopped := make(chan error, 1)
	go func() {
		stopped <- serve(ctx, listener, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			stop()
			<-finish
			_, _ = io.WriteString(w, "끝")
		}))
	}()
	go func() {
		<-ctx.Done()
		// 새 접속을 거부하면 멈추기 시작한 것임
		for {
			c, err := net.Dial("tcp", listener.Addr().String())
			if err != nil {
				close(finish)
				return
			}
			_ = c.Close()
		}
	}()
	response, err := http.Get("http://" + listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if body, err := io.ReadAll(response.Body); err != nil || string(body) != "끝" {
		t.Errorf("응답 %q, %v", body, err)
	}
	if err := <-stopped; err != nil {
		t.Error(err)
	}
}
