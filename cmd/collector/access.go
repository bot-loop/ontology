package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"

	"ontology/collect/access"
)

func init() { commands["access"] = runAccess }

// runAccess는 저장소의 접근 목록을 한 번 맞춤. 첫 설치와 급한 회수에 씀.
// 종료 코드 1은 맞추지 못한 저장소가 있음, 3은 저장소의 목록이나 DB를 읽고 쓰지 못함.
func runAccess(ctx context.Context, args []string, stderr io.Writer) int {
	if len(args) > 0 {
		_, _ = fmt.Fprintf(stderr, "모르는 인자 %q\n", args)
		return 2
	}
	report, err := syncAccess(ctx, stderr)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "접근 목록 동기화 실패:", err)
		return 3
	}
	return accessExitCode(report)
}

func syncAccess(ctx context.Context, stderr io.Writer) (access.Report, error) {
	build := sources["github"]
	if build == nil {
		return access.Report{}, errors.New("GitHub 수집기가 없음")
	}
	source, err := build(ctx)
	if err != nil {
		return access.Report{}, err
	}
	readers, ok := source.(access.Source)
	if !ok {
		return access.Report{}, errors.New("GitHub 수집기가 접근 목록을 읽지 못함")
	}
	pool, err := open(ctx, "ONTOLOGY_DATABASE_URL")
	if err != nil {
		return access.Report{}, err
	}
	defer pool.Close()
	return access.Sync(ctx, pool, readers, slog.New(slog.NewJSONHandler(stderr, nil)))
}

func accessExitCode(report access.Report) int {
	if report.Failed > 0 || report.Stale > 0 {
		return 1
	}
	return 0
}

// together는 하나가 끝나면 나머지를 멈추고, 모두 끝난 뒤 오류를 돌려줌.
func together(ctx context.Context, runs ...func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errs := make([]error, len(runs))
	var running sync.WaitGroup
	for i, run := range runs {
		running.Go(func() {
			defer cancel()
			errs[i] = run(ctx)
		})
	}
	running.Wait()
	return errors.Join(errs...)
}
