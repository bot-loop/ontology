// action-log는 DB에 있는 액션 기록의 해시 연쇄를 검사함. 접속 정보는 PG* 환경 변수에서 읽음.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/jackc/pgx/v5"

	"ontology/actionlog"
)

// 종료 코드. 변조와 접속 장애는 대응하는 사람이 달라 나눔.
const (
	exitIntact    = 0
	exitBroken    = 1
	exitUsage     = 2
	exitUnchecked = 3
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "verify" {
		_, _ = fmt.Fprintln(stderr, "action-log verify [-bodies] [-anchor <번호>:<해시>]... [-after <번호>:<해시>]로 씀")
		return exitUsage
	}
	flags := flag.NewFlagSet("action-log verify", flag.ContinueOnError)
	flags.SetOutput(stderr)
	bodies := flags.Bool("bodies", false, "본문도 맞춰 봄. 연쇄만 옮긴 DB에서는 쓰지 않음")
	var anchors []actionlog.Point
	flags.Func("anchor", "해시가 같아야 하는 자리 `<번호>:<해시>`. 여러 번 줄 수 있음", func(s string) error {
		point, err := actionlog.ParsePoint(s)
		anchors = append(anchors, point)
		return err
	})
	var start actionlog.Point
	flags.Func("after", "이 자리 `<번호>:<해시>`의 다음 행부터 봄", func(s string) (err error) {
		start, err = actionlog.ParsePoint(s)
		return err
	})
	if err := flags.Parse(args[1:]); err != nil {
		return exitUsage
	}
	if flags.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "모르는 인자 %q\n", flags.Args())
		return exitUsage
	}
	report, err := verify(start, anchors, *bodies)
	return conclude(report, err, stdout, stderr)
}

// conclude는 결과를 찍고 종료 코드를 정함. 결과를 다 찍지 못하면 검사하지 못한 것으로 봄.
func conclude(report actionlog.Report, err error, stdout, stderr io.Writer) int {
	if err == nil {
		err = write(stdout, report)
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "검사하지 못함:", err)
		return exitUnchecked
	}
	if len(report.Breaks) > 0 {
		return exitBroken
	}
	return exitIntact
}

func verify(start actionlog.Point, anchors []actionlog.Point, bodies bool) (actionlog.Report, error) {
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, "")
	if err != nil {
		return actionlog.Report{}, err
	}
	defer func() { _ = conn.Close(ctx) }()
	return actionlog.Verify(ctx, conn, start, anchors, bodies)
}

func write(w io.Writer, report actionlog.Report) error {
	for _, b := range report.Breaks {
		line := fmt.Sprintf("%s %d", b.Code, b.Seq)
		if b.Record != "" {
			line += " " + b.Record
		}
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(w, "행 %d개, 지운 기록 %d개, 머리 %s\n", report.Rows, report.Erased, report.Head)
	return err
}
