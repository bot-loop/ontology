package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"ontology/defs"
)

// Result는 쓰기의 결과.
type Result string

const (
	Changed Result = "changed" // 객체나 링크가 바뀜
	Same    Result = "same"    // 출처와 같아 observed_at만 바뀜
	Skipped Result = "skipped" // 저장된 상태가 더 새것이거나 지울 행이 없음
)

// versionFormat은 글로 비교해도 시각 순서와 같게 자릿수를 고정함.
const versionFormat = "2006-01-02T15:04:05.000000000Z"

// Store는 객체 저장소에 쓰는 쪽. ontology_sync로 접속한 풀을 씀.
type Store struct{ pool *pgxpool.Pool }

func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool} }

// Now는 DB의 시각. 출처를 읽기 전에 불러 Write와 Delete의 observed로 넘김.
// 수집기를 여러 대 띄워도 시계가 하나라 읽은 순서를 비교할 수 있음.
func (s *Store) Now(ctx context.Context) (now time.Time, err error) {
	err = s.pool.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now)
	return now, err
}

// Sync는 객체 하나를 출처에서 다시 읽어 씀. 같은 객체에 몇 번을 불러도 결과가 같음.
func (s *Store) Sync(ctx context.Context, src Source, ref Ref) (Result, error) {
	observed, err := s.Now(ctx)
	if err != nil {
		return "", err
	}
	snap, err := src.Fetch(ctx, ref)
	if errors.Is(err, ErrGone) {
		return s.Delete(ctx, src.Name(), ref, observed)
	}
	if err != nil {
		return "", err
	}
	return s.Write(ctx, src.Name(), ref, observed, snap)
}

// Write는 저장된 것보다 새 상태일 때만 객체와 링크를 함께 씀.
// 버전이 크면 새것이고, 버전이 같으면 나중에 읽은 쪽이 새것임. 지운 객체는 지운 뒤에 읽은 상태로만 되살아남.
func (s *Store) Write(ctx context.Context, source string, ref Ref, observed time.Time, snap Snapshot) (Result, error) {
	if snap.Version.IsZero() {
		return "", fmt.Errorf("%w: %s의 버전이 없음", ErrInvalid, ref.ID)
	}
	version := snap.Version.UTC().Format(versionFormat)
	names := []string{"id", "source_system", "source_version", "observed_at", "markings"}
	args := []any{ref.ID, snap.System, version, observed, snap.Markings}
	for _, name := range slices.Sorted(maps.Keys(snap.Properties)) {
		names, args = append(names, name), append(args, snap.Properties[name])
	}
	table := objectTable(ref)
	columns, values, sets := make([]string, len(names)), make([]string, len(names)), []string{}
	for i, name := range names {
		columns[i], values[i] = quote(name), fmt.Sprintf("$%d", i+1)
		if name != "id" && name != "observed_at" {
			sets = append(sets, columns[i]+" = "+values[i])
		}
	}
	// 월 파티션 표는 id만으로 고유 제약을 둘 수 없어 ON CONFLICT (id)를 쓰지 못함
	update := fmt.Sprintf(`UPDATE %s AS t SET %s, deleted_at = NULL, observed_at = greatest(t.observed_at, $4)
		WHERE t.id = $1
		  AND (t.source_version COLLATE "C" < $3 OR t.source_version = $3 AND t.observed_at < $4)
		  AND (t.deleted_at IS NULL OR t.deleted_at < $4)
		RETURNING old.valid_from <> new.valid_from`, table, strings.Join(sets, ", "))
	insert := fmt.Sprintf(`INSERT INTO %s (%s) SELECT %s WHERE NOT EXISTS (SELECT FROM %s WHERE id = $1) RETURNING true`,
		table, strings.Join(columns, ", "), strings.Join(values, ", "), table)

	return s.write(ctx, source, func(tx pgx.Tx) (Result, error) {
		// 같은 객체의 쓰기를 하나씩 실행함. 두 쓰기가 모두 행이 없다고 보고 넣거나 새 상태를 버리지 않음
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", ref.ID); err != nil {
			return "", err
		}
		result, err := one(tx.QueryRow(ctx, update, args...))
		if err == nil && result == Skipped {
			result, err = one(tx.QueryRow(ctx, insert, args...))
		}
		if err != nil || result == Skipped {
			return result, err
		}
		// 객체의 행이 잠겨 있어 같은 객체의 링크를 두 쓰기가 섞지 못함
		for _, set := range snap.Links {
			changed, err := writeLinks(ctx, tx, ref.ID, version, observed, set)
			if err != nil {
				return "", err
			}
			if changed {
				result = Changed
			}
		}
		return result, nil
	})
}

// Delete는 출처에 없는 객체에 deleted_at을 적음. 링크는 마지막 상태로 둠.
func (s *Store) Delete(ctx context.Context, source string, ref Ref, observed time.Time) (Result, error) {
	return s.write(ctx, source, func(tx pgx.Tx) (Result, error) {
		return one(tx.QueryRow(ctx, `UPDATE `+objectTable(ref)+` SET deleted_at = coalesce(deleted_at, $2), observed_at = $2
			WHERE id = $1 AND observed_at < $2 RETURNING old.valid_from <> new.valid_from`, ref.ID, observed))
	})
}

// write는 출처의 역할로 한 트랜잭션을 실행함.
func (s *Store) write(ctx context.Context, source string, do func(pgx.Tx) (Result, error)) (result Result, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+quote("ontology_sync_"+source)); err != nil {
			return err
		}
		result, err = do(tx)
		return refused(err)
	})
	if err != nil {
		return "", err
	}
	return result, nil
}

// writeLinks는 anchor의 링크를 set과 같게 맞추고 바뀐 것이 있는지 돌려줌.
// 속성이 그대로인 링크는 source_version을 두어 객체가 바뀔 때마다 링크의 이력이 쌓이지 않게 함.
func writeLinks(ctx context.Context, tx pgx.Tx, anchor, version string, observed time.Time, set LinkSet) (bool, error) {
	table, here, there := quote("link_"+set.Link), "from_id", "to_id"
	if set.Incoming {
		here, there = there, here
	}
	ids, props := make([]string, len(set.Ends)), make([]string, len(set.Ends))
	for i, end := range set.Ends {
		ids[i], props[i] = end.ID, "{}"
		if end.Props != nil {
			body, err := json.Marshal(end.Props)
			if err != nil {
				return false, fmt.Errorf("%w: %s의 속성: %w", ErrInvalid, set.Link, err)
			}
			props[i] = string(body)
		}
	}
	cut, err := tx.Exec(ctx, fmt.Sprintf("DELETE FROM %s WHERE %s = $1 AND %s <> ALL ($2)", table, here, there), anchor, ids)
	if err != nil {
		return false, err
	}
	var written int64
	err = tx.QueryRow(ctx, fmt.Sprintf(`WITH written AS (
		INSERT INTO %s AS t (%s, %s, props, source_version, observed_at)
		SELECT $1, e.id, e.props::jsonb, $4, $5 FROM unnest($2::text[], $3::text[]) AS e (id, props)
		ON CONFLICT (from_id, to_id) DO UPDATE SET props = excluded.props, observed_at = excluded.observed_at,
			source_version = CASE WHEN t.props = excluded.props THEN t.source_version ELSE excluded.source_version END
		RETURNING old.valid_from IS DISTINCT FROM new.valid_from AS changed)
		SELECT count(*) FROM written WHERE changed`, table, here, there), anchor, ids, props, version, observed).Scan(&written)
	return cut.RowsAffected()+written > 0, err
}

// one은 바뀌었는지를 돌려주는 문장의 결과. 행이 없으면 쓰지 않은 것임.
func one(row pgx.Row) (Result, error) {
	var changed bool
	err := row.Scan(&changed)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Skipped, nil
	case err != nil:
		return "", err
	case changed:
		return Changed, nil
	}
	return Same, nil
}

// refused는 값 때문에 난 DB 오류를 ErrInvalid로 바꿈. 권한이나 열이 없는 오류는 배포가 끝나면 풀리므로 그대로 둠.
// 서버의 문구에는 값이 들어갈 수 있어 옮기지 않음.
func refused(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (strings.HasPrefix(pgErr.Code, "22") || strings.HasPrefix(pgErr.Code, "23")) {
		return fmt.Errorf("%w: SQLSTATE %s %s %s%s", ErrInvalid, pgErr.Code, pgErr.TableName, pgErr.ColumnName, pgErr.ConstraintName)
	}
	return err
}

func objectTable(ref Ref) string { return quote("obj_" + defs.TableName(ref.Type)) }

func quote(name string) string { return pgx.Identifier{name}.Sanitize() }
