package ops

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"ontology/collect/core"
)

// Reconcile은 저장된 객체를 도구의 지금 상태와 맞추고 고친 객체 수를 돌려줌. db는 ontology_sync로 접속한 풀.
// 저장돼 있는데 목록에 없는 객체는 하나씩 다시 읽음. 지워졌는지를 목록으로 정하지 않음.
// 쓰지 못한 객체는 건너뛰고 오류에 모음.
func Reconcile(ctx context.Context, store *core.Store, db *pgxpool.Pool, s *Source) (drift int, err error) {
	observed, err := store.Now(ctx)
	if err != nil {
		return 0, err
	}
	since := observed.Add(-s.window)
	listed, err := s.tool.List(ctx, since)
	if err != nil {
		return 0, fmt.Errorf("%s 목록: %w", s.name, err)
	}
	stored, err := s.stored(ctx, db, since)
	if err != nil {
		return 0, fmt.Errorf("저장된 %s: %w", s.name, err)
	}
	var failed []error
	count := func(ref core.Ref, result core.Result, err error) {
		if err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", ref.ID, err))
		} else if result == core.Changed {
			drift++
		}
	}
	for _, key := range slices.Sorted(maps.Keys(listed)) {
		ref := s.ref(key)
		result, err := store.Write(ctx, s.name, ref, observed, listed[key])
		count(ref, result, err)
	}
	for _, id := range stored {
		ref := core.Ref{Type: s.kind, ID: id}
		if _, ok := listed[id[len(s.prefix):]]; ok {
			continue
		}
		result, err := store.Sync(ctx, s, ref)
		count(ref, result, err)
	}
	return drift, errors.Join(failed...)
}

// stored는 끝나지 않았거나 since 뒤에 바뀐, 지워지지 않은 객체의 ID.
func (s *Source) stored(ctx context.Context, db *pgxpool.Pool, since time.Time) (ids []string, err error) {
	err = asSource(ctx, db, s.name, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, fmt.Sprintf(`SELECT id FROM obj_%s WHERE deleted_at IS NULL AND starts_with(id, $1)
			AND (%s IS NULL OR source_version::timestamptz >= $2) ORDER BY id`, s.name, s.open), s.prefix, since)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	return ids, err
}
