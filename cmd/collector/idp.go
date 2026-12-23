package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"ontology/collect/idp"
)

func init() { commands["idp"] = runIDP }

// runIDP는 IDP_GROUP_FILE의 사람과 그룹에 한 번 맞춤.
// 종료 코드 1은 사람이 IdP를 확인할 일, 3은 읽거나 쓰지 못해 다음 실행에서 풀릴 수 있는 일.
func runIDP(ctx context.Context, args []string, stderr io.Writer) int {
	flags := flag.NewFlagSet("collector idp", flag.ContinueOnError)
	flags.SetOutput(stderr)
	allowDrop := flags.Bool("allow-drop", false, "급격한 인원 감소를 적용함. IdP에서 맞는지 먼저 확인함")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "모르는 인자 %q\n", flags.Args())
		return 2
	}
	report, err := syncIDP(ctx, *allowDrop)
	switch {
	case errors.Is(err, idp.ErrRefused):
		_, _ = fmt.Fprintln(stderr, "경보 idp:", err)
		return 1
	case err != nil:
		_, _ = fmt.Fprintln(stderr, "idp 동기화 실패:", err)
		return 3
	}
	_, _ = fmt.Fprintf(stderr, "idp: 바뀜 %d, 그대로 %d, 가명 처리 %d, 지운 팀 %d\n", report.Changed, report.Same, report.Pseudonymized, report.DeletedTeams)
	if len(report.Outdated) > 0 {
		_, _ = fmt.Fprintf(stderr, "경보 idp: updated_at이 저장된 것보다 앞서 쓰지 않음: %q\n", report.Outdated)
		return 1
	}
	return 0
}

func syncIDP(ctx context.Context, allowDrop bool) (idp.Report, error) {
	path := os.Getenv("IDP_GROUP_FILE")
	if path == "" {
		return idp.Report{}, errors.New("IDP_GROUP_FILE이 비어 있음")
	}
	pool, err := open(ctx, "ONTOLOGY_DATABASE_URL")
	if err != nil {
		return idp.Report{}, err
	}
	defer pool.Close()
	return idp.Sync(ctx, pool, func(context.Context) (d idp.Directory, err error) {
		f, err := os.Open(path)
		if err != nil {
			return d, err
		}
		defer func() { err = errors.Join(err, f.Close()) }()
		return idp.Decode(f)
	}, allowDrop)
}
