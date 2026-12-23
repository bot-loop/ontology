package issue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"ontology/collect/core"
)

// Report는 재대조 한 번의 결과.
type Report struct {
	Listed  int // 출처의 목록에서 읽은 이슈
	Drift   int // 저장된 것과 달라 고친 이슈. 지운 것을 포함
	Invalid int // DB가 거부해 건너뛴 이슈
}

// Reconcile은 출처의 이슈 전체를 저장된 것과 맞춤.
// 목록에 없는 이슈는 하나씩 다시 읽어 출처가 없다고 답할 때만 지움. 목록을 끝까지 읽지 못하면 이 단계에 가지 않음.
func (s *Source) Reconcile(ctx context.Context, log *slog.Logger) (Report, error) {
	var report Report
	store := core.NewStore(s.pool)
	started, err := store.Now(ctx)
	if err != nil {
		return report, err
	}
	rejected := map[string]bool{}
	count := func(ref core.Ref, result core.Result, err error) error {
		if errors.Is(err, core.ErrInvalid) {
			rejected[ref.ID] = true
			report.Invalid = len(rejected)
			log.Error("이슈를 건너뜀", "id", ref.ID, "error", err)
			return nil
		}
		if result == core.Changed {
			report.Drift++
		}
		return err
	}
	names := slices.Sorted(maps.Keys(s.trackers))
	for _, name := range names {
		for _, container := range s.trackers[name].containers() {
			err := s.each(ctx, store, name, container, func(ref core.Ref, observed time.Time, snap core.Snapshot) error {
				report.Listed++
				result, err := store.Write(ctx, s.Name(), ref, observed, snap)
				return count(ref, result, err)
			})
			if errors.Is(err, errMissing) {
				log.Error("저장소나 프로젝트를 읽지 못함. 거기 있던 이슈는 지운 것으로 적음", "tracker", name, "container", container)
				continue
			}
			if err != nil {
				return report, fmt.Errorf("%s의 이슈 목록: %w", container, err)
			}
		}
	}
	unseen, err := rows(ctx, s, `SELECT id FROM obj_issue
		WHERE deleted_at IS NULL AND observed_at < $1 AND source_system = ANY ($2) ORDER BY id`, pgx.RowTo[string], started, names)
	if err != nil {
		return report, fmt.Errorf("목록에 없는 이슈 찾기: %w", err)
	}
	for _, id := range unseen {
		if rejected[id] {
			continue
		}
		ref := core.Ref{Type: "Issue", ID: id}
		var result core.Result
		err := patiently(ctx, func() (err error) {
			result, err = store.Sync(ctx, s, ref)
			return err
		})
		if err := count(ref, result, err); err != nil {
			return report, fmt.Errorf("%s 다시 읽기: %w", id, err)
		}
	}
	return report, nil
}

// each는 container의 이슈마다 visit을 부름. 읽은 시각은 그 쪽을 부르기 전에 잼.
func (s *Source) each(ctx context.Context, store *core.Store, name, container string, visit func(core.Ref, time.Time, core.Snapshot) error) error {
	next := ""
	for {
		observed, err := store.Now(ctx)
		if err != nil {
			return err
		}
		var page []issue
		after := next
		err = patiently(ctx, func() (err error) {
			page, next, err = s.trackers[name].list(ctx, container, after)
			return err
		})
		if err != nil {
			return err
		}
		snaps, err := s.snapshots(ctx, name, page)
		if err != nil {
			return err
		}
		for n, snap := range snaps {
			if err := visit(refOf(page[n].id), observed, snap); err != nil {
				return err
			}
		}
		if next == "" {
			return nil
		}
	}
}

// patiently는 출처가 정한 시간을 기다려 다시 부름. 이벤트 경로에서는 Temporal이 이 일을 함.
func patiently(ctx context.Context, call func() error) error {
	for {
		err := call()
		var later *core.RetryAfterError
		if !errors.As(err, &later) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(later.Wait):
		}
	}
}

type person struct{ Account, ID string }

// lookUp은 계정마다 Person의 ID를 찾음. Person 표를 읽을 권한은 없어 DB 함수를 부름.
func (s *Source) lookUp(ctx context.Context, tracker string, accounts []string) (map[string]string, error) {
	found, err := rows(ctx, s, "SELECT account, person FROM people_by_account($1, $2)", pgx.RowToStructByPos[person], tracker, accounts)
	people := map[string]string{}
	for _, p := range found {
		people[p.Account] = p.ID
	}
	return people, err
}

// rows는 이 수집기의 DB 역할로 읽음.
func rows[T any](ctx context.Context, s *Source, sql string, scan pgx.RowToFunc[T], args ...any) (found []T, err error) {
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE ontology_sync_issue"); err != nil {
			return err
		}
		result, err := tx.Query(ctx, sql, args...)
		if err != nil {
			return err
		}
		found, err = pgx.CollectRows(result, scan)
		return err
	})
	return found, err
}
