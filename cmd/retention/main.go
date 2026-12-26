// retention은 월 파티션을 만들고 보관 기간이 지난 것을 지움. 접속 정보는 PG*와 TEMPORAL_* 환경 변수에서 읽음.
package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/contrib/envconfig"
	"go.temporal.io/sdk/worker"

	"ontology/retention"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] != "run" && args[0] != "worker" {
		_, _ = fmt.Fprintln(stderr, "retention run(한 번 정리)이나 retention worker(매일 예약하고 실행)로 씀")
		return 2
	}
	var err error
	if args[0] == "worker" {
		err = work(context.Background())
	} else {
		var report retention.Report
		report, err = retention.Clean(context.Background())
		_, _ = fmt.Fprintln(stdout, report)
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "오류:", err)
		return 1
	}
	return 0
}

func work(ctx context.Context) error {
	options, err := envconfig.LoadDefaultClientOptions()
	if err != nil {
		return err
	}
	c, err := client.DialContext(ctx, options)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := retention.EnsureSchedule(ctx, c, cmp.Or(options.Namespace, client.DefaultNamespace)); err != nil {
		return err
	}
	return retention.NewWorker(c).Run(worker.InterruptCh())
}
