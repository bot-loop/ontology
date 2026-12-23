package endpoint

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/bot-loop/ops-board/sketch"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"ontology/collect/core"
)

const (
	source    = "ops_board"
	maxSkew   = 5 * time.Minute // ops-board와 DB 서버의 시계 차이
	batchSize = 10000           // 한 문장에 넣는 창의 수
)

// 아래 둘은 나머지를 모두 쓴 뒤에 돌려주는 오류.
var (
	ErrRawRoute = errors.New("라우트 템플릿이 아닌 경로를 뺌")
	ErrGap      = errors.New("최근 14일에 읽지 않은 시간이 있음")
)

// Report는 한 번의 실행에서 바뀐 것.
type Report struct {
	AsOf      time.Time
	Endpoints int // 최근 14일에 요청이 있던 엔드포인트
	Changed   int // 출처 속성이 바뀐 엔드포인트
	Derived   int // 파생 속성이 바뀐 엔드포인트
}

// Sync는 dir의 마지막 파일을 반영함. objects는 ontology_sync, derive는 ontology_derive로 접속한 풀.
// 같은 파일을 다시 읽거나 중간에 멈춘 뒤 다시 실행해도 결과가 같음.
func Sync(ctx context.Context, dir string, objects, derive *pgxpool.Pool) (Report, error) {
	export, err := Read(dir)
	if err != nil {
		return Report{}, err
	}
	report := Report{AsOf: export.AsOf}
	store := core.NewStore(objects)
	now, err := store.Now(ctx)
	if err != nil {
		return report, err
	}
	// 앞선 시계로 만든 파일을 쓰면 시계를 고친 뒤의 상태가 모두 옛것으로 버려짐
	if export.AsOf.After(now.Add(maxSkew)) {
		return report, fmt.Errorf("as_of %s가 DB의 시각보다 늦음", export.AsOf.Format(time.RFC3339))
	}
	since, keys, err := save(ctx, objects, export)
	if err != nil {
		return report, err
	}
	for _, key := range keys {
		windows, err := load(ctx, objects, key, since)
		if err != nil {
			return report, err
		}
		if len(windows) > 0 {
			report.Endpoints++
			// 읽은 시각 대신 ops-board가 집계한 시각을 씀. 멈춘 ops-board의 파일을 다시 읽어도 새로 본 것이 되지 않음
			result, err := store.Write(ctx, source, ref(windows[0]), export.AsOf, snapshot(windows[len(windows)-1]))
			if err != nil {
				return report, err
			}
			if result == core.Changed {
				report.Changed++
			}
		}
		d := properties(windows)
		tag, err := derive.Exec(ctx, `UPDATE obj_endpoint SET p50_ms_by_hour = $2, p99_ms_by_hour = $3, slow_hours_14d = $4
			WHERE id = $1 AND (p50_ms_by_hour, p99_ms_by_hour, slow_hours_14d) IS DISTINCT FROM ($2::jsonb, $3::jsonb, $4::bigint)`,
			ref(Window{Key: key}).ID, d.P50, d.P99, d.SlowHours)
		if err != nil {
			return report, err
		}
		report.Derived += int(tag.RowsAffected())
	}
	gap, err := prune(ctx, objects, since)
	if err != nil {
		return report, err
	}
	var raw error
	if export.RawRoutes > 0 {
		raw = fmt.Errorf("%w: %d줄", ErrRawRoute, export.RawRoutes)
	}
	return report, errors.Join(raw, gap)
}

// save는 파일의 창을 더하고 최근 14일의 시작과 저장된 엔드포인트 전부를 돌려줌.
// 14일은 지금까지 읽은 마지막 시간에서 셈. 옛 파일을 다시 읽어도 뒤로 가지 않음.
func save(ctx context.Context, db *pgxpool.Pool, e Export) (since time.Time, keys []sketch.Key, err error) {
	err = asSource(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO endpoint_hour SELECT unnest($1::timestamptz[]) ON CONFLICT DO NOTHING", e.Hours); err != nil {
			return err
		}
		for batch := range slices.Chunk(e.Windows, batchSize) {
			var services, methods, routes []string
			var starts []time.Time
			var revisions, requests, failures []int64
			var p50, p99 []float64
			for _, w := range batch {
				services, methods, routes = append(services, w.Service), append(methods, w.Method), append(routes, w.Route)
				starts, revisions = append(starts, w.Start), append(revisions, w.Revision)
				requests, failures = append(requests, w.Requests), append(failures, w.Errors)
				p50, p99 = append(p50, w.P50), append(p99, w.P99)
			}
			_, err := tx.Exec(ctx, `INSERT INTO endpoint_window AS t (service, method, route, window_start, revision, request_count, error_count, p50_ms, p99_ms)
				SELECT * FROM unnest($1::text[], $2::text[], $3::text[], $4::timestamptz[], $5::bigint[], $6::bigint[], $7::bigint[], $8::float8[], $9::float8[])
				ON CONFLICT (service, method, route, window_start) DO UPDATE SET revision = excluded.revision,
					request_count = excluded.request_count, error_count = excluded.error_count, p50_ms = excluded.p50_ms, p99_ms = excluded.p99_ms
				WHERE t.revision < excluded.revision`,
				services, methods, routes, starts, revisions, requests, failures, p50, p99)
			if err != nil {
				return err
			}
		}
		if err := tx.QueryRow(ctx, "SELECT max(window_start) FROM endpoint_hour").Scan(&since); err != nil {
			return err
		}
		since = since.Add(time.Hour - period)
		rows, err := tx.Query(ctx, "SELECT DISTINCT service, method, route FROM endpoint_window ORDER BY service, method, route")
		if err != nil {
			return err
		}
		keys, err = pgx.CollectRows(rows, pgx.RowToStructByPos[sketch.Key])
		return err
	})
	return since, keys, err
}

// load는 since부터의 창. 시간 순서임.
func load(ctx context.Context, db *pgxpool.Pool, key sketch.Key, since time.Time) (windows []Window, err error) {
	err = asSource(ctx, db, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT window_start, revision, request_count, error_count, p50_ms, p99_ms FROM endpoint_window
			WHERE service = $1 AND method = $2 AND route = $3 AND window_start >= $4 ORDER BY window_start`, key.Service, key.Method, key.Route, since)
		if err != nil {
			return err
		}
		windows, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Window, error) {
			w := Window{Key: key}
			return w, row.Scan(&w.Start, &w.Revision, &w.Requests, &w.Errors, &w.P50, &w.P99)
		})
		return err
	})
	return windows, err
}

// prune은 14일이 지난 창을 지우고 남은 14일에 읽지 않은 시간이 있으면 gap을 돌려줌.
// 속성을 다시 계산한 뒤에 지움. 먼저 지우면 요청이 끊긴 엔드포인트에 옛 값이 남음.
func prune(ctx context.Context, db *pgxpool.Pool, since time.Time) (gap, err error) {
	err = asSource(ctx, db, func(tx pgx.Tx) error {
		for _, table := range []string{"endpoint_window", "endpoint_hour"} {
			if _, err := tx.Exec(ctx, "DELETE FROM "+table+" WHERE window_start < $1", since); err != nil {
				return err
			}
		}
		var missing int
		var first *time.Time
		err := tx.QueryRow(ctx, `SELECT count(*), min(h) FROM generate_series($1::timestamptz, $2, '1 hour') h
			WHERE h NOT IN (SELECT window_start FROM endpoint_hour)`, since, since.Add(period-time.Hour)).Scan(&missing, &first)
		if err != nil || missing == 0 {
			return err
		}
		window := since.Add(period).Sub(*first)
		gap = fmt.Errorf("%w: %d시간. ops-board collect를 --window %dh로 다시 실행한 뒤 이 명령을 실행", ErrGap, missing, int(window.Hours()))
		return nil
	})
	return gap, err
}

func asSource(ctx context.Context, db *pgxpool.Pool, do func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE ontology_sync_"+source); err != nil {
			return err
		}
		return do(tx)
	})
}
