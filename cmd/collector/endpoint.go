package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"

	"ontology/collect/endpoint"
)

// syncEndpoints는 ops-board가 내보낸 마지막 파일을 한 번 반영하고 끝남.
// 파생 속성은 ontology_derive만 쓸 수 있어 접속이 둘임.
func syncEndpoints(ctx context.Context, stderr io.Writer) error {
	dir := os.Getenv("ENDPOINT_EXPORT_DIR")
	if dir == "" {
		return errors.New("ENDPOINT_EXPORT_DIR가 비어 있음")
	}
	objects, err := open(ctx, "ONTOLOGY_DATABASE_URL")
	if err != nil {
		return err
	}
	defer objects.Close()
	derive, err := open(ctx, "ONTOLOGY_DERIVE_DATABASE_URL")
	if err != nil {
		return err
	}
	defer derive.Close()
	report, err := endpoint.Sync(ctx, dir, objects, derive)
	slog.New(slog.NewJSONHandler(stderr, nil)).Info("엔드포인트 반영", "as_of", report.AsOf,
		"endpoints", report.Endpoints, "changed", report.Changed, "derived", report.Derived, "finished", err == nil)
	return err
}
