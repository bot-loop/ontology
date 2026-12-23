package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"ontology/collect/core"
	"ontology/collect/ops"
)

func init() {
	for name, build := range opsSources() {
		sources[name] = func(ctx context.Context) (core.Source, error) { return build(ctx) }
	}
	commands["reconcile-ops"] = runReconcileOps
}

// opsSources는 주소가 설정된 알림, 장애, 배포 수집기. 설정하지 않은 도구는 수집하지 않음.
func opsSources() map[string]func(context.Context) (*ops.Source, error) {
	set := map[string]func(context.Context) (*ops.Source, error){}
	if base := os.Getenv("ALERTMANAGER_URL"); base != "" {
		set["alert"] = func(ctx context.Context) (*ops.Source, error) {
			tool, err := ops.NewAlertmanager(base, os.Getenv("ALERTMANAGER_TOKEN_FILE"), os.Getenv("ALERTMANAGER_SECURITY_MATCHER"))
			if err != nil {
				return nil, err
			}
			db, err := open(ctx, "ONTOLOGY_DATABASE_URL")
			if err != nil {
				return nil, err
			}
			return ops.Alerts(tool, db), nil // 풀은 프로세스가 끝날 때까지 씀
		}
	}
	if path := os.Getenv("INCIDENT_FILE"); path != "" {
		set["incident"] = func(context.Context) (*ops.Source, error) {
			return ops.Incidents(ops.File[ops.Incident]{Source: "incident", Path: path}), nil
		}
	}
	if path := os.Getenv("DEPLOY_FILE"); path != "" {
		set["deploy"] = func(context.Context) (*ops.Source, error) {
			return ops.Deploys(ops.File[ops.Deploy]{Source: "deploy", Path: path}), nil
		}
	}
	return set
}

// gateways는 GATEWAY_BLOCKLISTS의 `<이름>=<파일>` 목록. 쉼표로 나눔.
func gateways() (list []ops.Gateway, err error) {
	value := os.Getenv("GATEWAY_BLOCKLISTS")
	if value == "" {
		return nil, nil
	}
	for item := range strings.SplitSeq(value, ",") {
		name, path, _ := strings.Cut(item, "=")
		if name == "" || path == "" {
			return nil, fmt.Errorf("GATEWAY_BLOCKLISTS의 %q는 <이름>=<파일>이어야 함", item)
		}
		list = append(list, ops.Blocklist{Gateway: name, Path: path})
	}
	return list, nil
}

func runReconcileOps(ctx context.Context, args []string, stderr io.Writer) int {
	if len(args) > 0 {
		_, _ = fmt.Fprintf(stderr, "모르는 인자 %q\n", args)
		return 2
	}
	if err := reconcileOps(ctx, stderr); err != nil {
		_, _ = fmt.Fprintln(stderr, "재대조 실패:", err)
		return 1
	}
	return 0
}

// reconcileOps는 설정된 운영 출처를 한 번씩 재대조함. 하나가 실패해도 나머지를 계속함.
func reconcileOps(ctx context.Context, stderr io.Writer) error {
	log := slog.New(slog.NewJSONHandler(stderr, nil))
	built := opsSources()
	lists, err := gateways()
	if err != nil {
		return err
	}
	if len(built)+len(lists) == 0 {
		return errors.New("재대조할 출처가 설정되지 않음")
	}
	var failed []error
	if len(built) > 0 {
		failed = append(failed, reconcileSources(ctx, log, built))
	}
	if len(lists) > 0 {
		failed = append(failed, markBlocks(ctx, log, lists))
	}
	return errors.Join(failed...)
}

func reconcileSources(ctx context.Context, log *slog.Logger, built map[string]func(context.Context) (*ops.Source, error)) error {
	db, err := open(ctx, "ONTOLOGY_DATABASE_URL")
	if err != nil {
		return err
	}
	defer db.Close()
	store := core.NewStore(db)
	var failed []error
	for _, name := range slices.Sorted(maps.Keys(built)) {
		source, err := built[name](ctx)
		if err != nil {
			failed = append(failed, fmt.Errorf("수집기 %s: %w", name, err))
			continue
		}
		drift, err := ops.Reconcile(ctx, store, db, source)
		failed = append(failed, err)
		log.Info("재대조", "source", name, "drift", drift, "complete", err == nil)
	}
	return errors.Join(failed...)
}

func markBlocks(ctx context.Context, log *slog.Logger, lists []ops.Gateway) error {
	db, err := open(ctx, "ONTOLOGY_API_DATABASE_URL")
	if err != nil {
		return err
	}
	defer db.Close()
	var failed []error
	for _, gateway := range lists {
		drift, err := markGateway(ctx, log, db, gateway)
		if err != nil {
			failed = append(failed, err)
			continue
		}
		log.Info("재대조", "source", gatewaySource(gateway), "drift", drift, "complete", true)
	}
	return errors.Join(failed...)
}

func gatewaySource(gateway ops.Gateway) string { return "gateway:" + gateway.Name() }

// markGateway는 게이트웨이 하나의 목록과 비교하고 고친 객체 수를 돌려줌. db는 ontology_api로 접속한 풀.
func markGateway(ctx context.Context, log *slog.Logger, db *pgxpool.Pool, gateway ops.Gateway) (int, error) {
	marked, err := ops.MarkBlocks(ctx, db, gateway)
	if err != nil {
		return 0, err
	}
	for _, m := range marked.Mismatched {
		log.Error("게이트웨이와 다른 차단", "gateway", gateway.Name(), "id", m.ID, "reason", m.Reason)
	}
	for _, id := range marked.Unrecorded {
		log.Error("온톨로지에 없는 차단", "gateway", gateway.Name(), "proposal", id)
	}
	return marked.Drift, nil
}
