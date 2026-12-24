package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"time"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/contrib/envconfig"
	"go.temporal.io/sdk/log"

	"ontology/collect/resync"
)

// runResync는 수집기에 한 유형을 다시 읽게 하고 끝나기를 기다림. 읽고 쓰는 일은 수집기 프로세스가 하므로 끊어도 계속 실행됨.
func runResync(global *flag.FlagSet, out *bytes.Buffer, stderr io.Writer, now time.Time) error {
	var before []string
	global.Visit(func(f *flag.Flag) { before = append(before, "-"+f.Name) })
	if len(before) > 0 {
		return fmt.Errorf("resync 앞에는 플래그를 쓰지 않습니다 (%s)", strings.Join(before, ", "))
	}
	request, err := resyncRequest(global.Args()[1:], stderr, now)
	if err != nil {
		return err
	}
	ctx := context.Background()
	options, err := envconfig.LoadDefaultClientOptions()
	if err != nil {
		return fmt.Errorf("temporal 설정: %w", err)
	}
	options.Logger = log.NewStructuredLogger(slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelWarn})))
	c, err := client.DialContext(ctx, options)
	if err != nil {
		return fmt.Errorf("temporal 접속: %w", err)
	}
	defer c.Close()
	run, err := resync.Start(ctx, c, request)
	if err != nil {
		return err
	}
	// 표준 오류에 쓰지 못하면 알릴 곳이 없다. cli의 오류 줄과 같다.
	_, _ = fmt.Fprintf(stderr, "%s 시작: %s %s부터. 이 명령을 끊어도 계속 실행됩니다\n", run.GetID(), request.Type, request.Since.Format(time.RFC3339))
	var report resync.Report
	if err := run.Get(ctx, &report); err != nil {
		return err
	}
	return printResync(report, out)
}

func resyncRequest(args []string, stderr io.Writer, now time.Time) (request resync.Request, err error) {
	form := fmt.Errorf("resync <유형> --since <시각>으로 씁니다 (예: resync PullRequest --since 2026-12-01T09:00). 유형: %s", strings.Join(resync.Types(), ", "))
	if len(args) == 0 || !slices.Contains(resync.Types(), args[0]) {
		return request, form
	}
	fs := flag.NewFlagSet("resync", flag.ContinueOnError)
	fs.SetOutput(stderr)
	since := fs.String("since", "", "이 시각부터 받은 이벤트를 다시 처리")
	if err := fs.Parse(args[1:]); err != nil {
		return request, err
	}
	if *since == "" || fs.NArg() > 0 {
		return request, form
	}
	request.Type = args[0]
	request.Since, _, err = timeRange(*since, now)
	return request, err
}

// printResync는 결과를 찍고, 다시 실행해야 할 객체가 남았으면 오류를 돌려줌.
func printResync(r resync.Report, out *bytes.Buffer) error {
	how := "이벤트 재처리와 재대조"
	if r.Full {
		how = "전체 재대조 (이벤트의 보관 기간 30일 밖)"
	}
	fmt.Fprintf(out, "%s\n다시 읽은 객체: 고침 %d, 그대로 %d, 쓰지 않음 %d, 거부 %d, 실패 %d\n재대조: 목록 %d, 고침 %d, 거부 %d, 실패 %d, 다음 주기 %d\n",
		how, r.Changed, r.Same, r.Skipped, r.Invalid, r.Failed,
		r.Reconcile.Listed, r.Reconcile.Drift, r.Reconcile.Invalid, r.Reconcile.Failed, r.Reconcile.Left)
	if r.Failed > 0 {
		return errors.New("고치지 못한 객체가 있습니다. 원인을 고친 뒤 같은 명령을 다시 실행합니다")
	}
	return nil
}
