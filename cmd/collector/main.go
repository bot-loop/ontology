// collector는 bot-runtime inbox의 이벤트를 따라 출처의 객체를 다시 읽어 객체 저장소에 씀.
// 접속 설정은 환경 변수에서 읽음. 이름은 docs/design/collector.md 「설정」에 있음.
package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/signal"
	"slices"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/contrib/envconfig"
	temporallog "go.temporal.io/sdk/log"

	"ontology/collect/access"
	"ontology/collect/core"
	"ontology/collect/resync"
)

// sources는 이 이미지에 든 수집기를 만드는 함수. 수집기마다 파일 하나(github.go 등)를 두고 그 init에서 더함.
var sources = map[string]func(context.Context) (core.Source, error){}

// commands는 첫 인자로 고르는 하위 명령. 파일마다 init에서 더하고 종료 코드를 돌려줌.
var commands = map[string]func(ctx context.Context, args []string, stderr io.Writer) int{}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stderr))
}

func run(ctx context.Context, args []string, stderr io.Writer) int {
	if len(args) > 0 {
		if command := commands[args[0]]; command != nil {
			return command(ctx, args[1:], stderr)
		}
		_, _ = fmt.Fprintf(stderr, "모르는 인자 %q\n", args)
		return 2
	}
	if err := collect(ctx, stderr); err != nil {
		_, _ = fmt.Fprintln(stderr, "수집기를 멈춤:", err)
		return 1
	}
	return 0
}

func collect(ctx context.Context, stderr io.Writer) error {
	var built []core.Source
	for _, name := range slices.Sorted(maps.Keys(sources)) {
		source, err := sources[name](ctx)
		if err != nil {
			return fmt.Errorf("수집기 %s: %w", name, err)
		}
		built = append(built, source)
	}
	objects, err := open(ctx, "ONTOLOGY_DATABASE_URL")
	if err != nil {
		return err
	}
	defer objects.Close()
	inbox, err := open(ctx, "INBOX_DATABASE_URL")
	if err != nil {
		return err
	}
	defer inbox.Close()
	log := slog.New(slog.NewJSONHandler(stderr, nil))
	c, namespace, err := dialTemporal(ctx, log)
	if err != nil {
		return err
	}
	defer c.Close()
	runs := []func(context.Context) error{
		func(ctx context.Context) error {
			return core.Run(ctx, c, core.NewInbox(inbox), core.NewStore(objects), built)
		},
		func(ctx context.Context) error { return resync.Run(ctx, c, inbox, objects, built, log) },
	}
	for _, source := range built {
		if readers, ok := source.(access.Source); ok {
			runs = append(runs, func(ctx context.Context) error { return access.Run(ctx, c, namespace, objects, readers, log) })
		}
	}
	return together(ctx, runs...)
}

// dialTemporal은 접속한 클라이언트와 그 네임스페이스를 돌려줌.
func dialTemporal(ctx context.Context, log *slog.Logger) (client.Client, string, error) {
	options, err := envconfig.LoadDefaultClientOptions()
	if err != nil {
		return nil, "", fmt.Errorf("temporal 설정: %w", err)
	}
	options.Logger = temporallog.NewStructuredLogger(log)
	c, err := client.DialContext(ctx, options)
	if err != nil {
		return nil, "", fmt.Errorf("temporal 접속: %w", err)
	}
	return c, cmp.Or(options.Namespace, client.DefaultNamespace), nil
}

// open은 비어 있는 설정을 거부함. 빈 접속 문자열은 PG* 환경 변수를 따라가 두 풀이 같은 DB를 볼 수 있음.
func open(ctx context.Context, name string) (*pgxpool.Pool, error) {
	url := os.Getenv(name)
	if url == "" {
		return nil, fmt.Errorf("%s가 비어 있음", name)
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return pool, nil
}
