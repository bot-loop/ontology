package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"ontology/collect/botrun"
)

func init() { commands["botrun"] = runBotRun }

func runBotRun(ctx context.Context, args []string, stderr io.Writer) int {
	if len(args) > 0 {
		_, _ = fmt.Fprintf(stderr, "모르는 인자 %q\n", args)
		return 2
	}
	if err := receiveRuns(ctx, stderr); err != nil {
		_, _ = fmt.Fprintln(stderr, "botrun을 멈춤:", err)
		return 1
	}
	return 0
}

// receiveRuns는 OTel Collector가 보내는 span을 받음. inbox와 Temporal을 쓰지 않아 다른 수집기와 프로세스를 나눔.
func receiveRuns(ctx context.Context, stderr io.Writer) error {
	address := os.Getenv("OTLP_LISTEN_ADDRESS")
	if address == "" {
		return errors.New("OTLP_LISTEN_ADDRESS가 비어 있음")
	}
	objects, err := open(ctx, "ONTOLOGY_DATABASE_URL")
	if err != nil {
		return err
	}
	defer objects.Close()
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", address)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(stderr, nil))
	log.Info("span을 받음", "address", listener.Addr().String())
	return serve(ctx, listener, botrun.New(objects, log))
}

// serve는 ctx가 끝나면 받던 요청을 마치고 돌아옴.
func serve(ctx context.Context, listener net.Listener, handler http.Handler) error {
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute}
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(listener) }()
	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
	}
	closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	return server.Shutdown(closing)
}
