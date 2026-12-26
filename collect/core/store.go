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

	"ontology/defs"
)

// Result는 쓰기의 결과.
type Result string

const (
	Changed Result = "changed" // 객체나 링크가 바뀜
	Same    Result = "same"    // 출처와 같아 observed_at만 바뀜
	Skipped Result = "skipped" // 저장된 상태가 더 새것이거나 저장된 적 없는 객체를 지움
)

// errTaken은 행이 없음을 본 뒤에 다른 쓰기가 같은 객체를 먼저 넣은 것.
var errTaken = errors.New("같은 ID의 객체가 동시에 저장됨")

// versionFormat은 글로 비교해도 시각 순서와 같게 자릿수를 고정함.
const versionFormat = "2006-01-02T15:04:05.000000000Z"

// tombstone은 저장하기 전에 지워진 객체의 표지. 어느 주체도 통과하지 못해 행이 없을 때처럼 보이지 않음.
const tombstone = "tombstone"

// DB는 *pgxpool.Pool이나 pgx.Tx. 트랜잭션을 주면 여러 객체를 함께 커밋할 수 있음.
type DB interface {
	Begin(context.Context) (pgx.Tx, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Store는 객체 저장소에 쓰는 쪽. ontology_sync의 접속을 씀.
type Store struct{ db DB }

func NewStore(db DB) *Store { return &Store{db} }

// Now는 DB의 시각. 출처를 읽기 전에 불러 Write와 Delete의 observed로 넘김.
// 수집기를 여러 대 띄워도 시계가 하나라 읽은 순서를 비교할 수 있음.
func (s *Store) Now(ctx context.Context) (now time.Time, err error) {
	err = s.db.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now)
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
// 버전이 크면 새것이고, 버전이 같으면 나중에 읽은 쪽이 새것임. 지운 객체는 없음을 마지막으로 확인한 뒤에 읽은 상태로만 되살아남.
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
	columns, values, sets := make([]string, len(names)), make([]string, len(names)), []string{}
	for i, name := range names {
		columns[i], values[i] = quote(name), fmt.Sprintf("$%d", i+1)
		if name != "id" && name != "observed_at" {
			sets = append(sets, columns[i]+" = "+values[i])
		}
	}
	// 월 파티션인 표에는 ID만의 고유 제약이 없어 ON CONFLICT (id)를 쓸 수 없음(docs/design/object-store.md 「BotRun과 Commit에 쓰기」)
	table := objectTable(ref)
	insert := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s) RETURNING true", table, strings.Join(columns, ", "), strings.Join(values, ", "))
	update := fmt.Sprintf(`UPDATE %s SET %s, deleted_at = NULL, observed_at = greatest(observed_at, $4)
		WHERE id = $1 AND (source_version COLLATE "C" < $3 OR source_version = $3 AND observed_at < $4)
		  AND (deleted_at IS NULL OR observed_at < $4)
		RETURNING old.valid_from <> new.valid_from`, table, strings.Join(sets, ", "))
	return s.write(ctx, source, func(tx pgx.Tx) (Result, error) {
		result, err := put(ctx, tx, ref, statement{update, args}, statement{insert, args})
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
// 저장된 적 없는 객체는 값이 없는 행을 넣어, 먼저 읽고 늦게 온 응답이 새 객체로 저장되지 않게 함.
func (s *Store) Delete(ctx context.Context, source string, ref Ref, observed time.Time) (Result, error) {
	table := objectTable(ref)
	update := statement{`UPDATE ` + table + ` SET deleted_at = coalesce(deleted_at, $2), observed_at = $2
		WHERE id = $1 AND observed_at < $2 RETURNING old.valid_from <> new.valid_from`, []any{ref.ID, observed}}
	// 버전은 Write가 받는 어느 버전보다 작음. 보이는 객체가 바뀐 것이 아니라서 RETURNING 없이 Skipped로 끝냄
	insert := statement{`INSERT INTO ` + table + ` (id, source_system, source_version, observed_at, deleted_at, markings) VALUES ($1, $2, $3, $4, $4, $5)`,
		[]any{ref.ID, source, time.Time{}.Format(versionFormat), observed, []string{tombstone}}}
	return s.write(ctx, source, func(tx pgx.Tx) (Result, error) {
		return put(ctx, tx, ref, update, insert)
	})
}

type statement struct {
	sql  string
	args []any
}

// put은 저장된 행이 있으면 update를, 없으면 insert를 실행함. 그 사이 다른 쓰기가 같은 객체를 넣었으면 errTaken.
func put(ctx context.Context, tx pgx.Tx, ref Ref, update, insert statement) (Result, error) {
	// 행이 없는 것과 저장된 것이 더 새것이라 고치지 않은 것을 구분함. 잠그지 않으면 그 사이 정리 작업이 지운 행을 더 새것으로 봄
	found, err := tx.Exec(ctx, "SELECT FROM "+objectTable(ref)+" WHERE id = $1 FOR NO KEY UPDATE", ref.ID)
	if err != nil {
		return "", err
	}
	if found.RowsAffected() > 0 {
		return one(tx.QueryRow(ctx, update.sql, update.args...))
	}
	result, err := one(tx.QueryRow(ctx, insert.sql, insert.args...))
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return "", errTaken
	}
	return result, err
}

// write는 출처의 역할로 한 트랜잭션을 실행함.
func (s *Store) write(ctx context.Context, source string, do func(pgx.Tx) (Result, error)) (Result, error) {
	run := func() (result Result, err error) {
		err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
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
	result, err := run()
	if errors.Is(err, errTaken) { // 먼저 넣은 쪽이 커밋했으므로 다시 하면 그 행과 비교함
		return run()
	}
	return result, err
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

// refused는 값 때문에 난 DB 오류를 ErrInvalid로 바꿈. 54000은 인덱스에 넣기에 긴 값처럼 상한을 넘은 것이라 다시 써도 같음.
// 권한이나 열이 없는 오류는 배포가 끝나면 풀리므로 그대로 둠.
// 서버의 문구에는 값이 들어갈 수 있어 옮기지 않음.
func refused(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (strings.HasPrefix(pgErr.Code, "22") || strings.HasPrefix(pgErr.Code, "23") || pgErr.Code == "54000") {
		return fmt.Errorf("%w: SQLSTATE %s %s %s%s", ErrInvalid, pgErr.Code, pgErr.TableName, pgErr.ColumnName, pgErr.ConstraintName)
	}
	return err
}

func objectTable(ref Ref) string { return quote("obj_" + defs.TableName(ref.Type)) }

func quote(name string) string { return pgx.Identifier{name}.Sanitize() }
