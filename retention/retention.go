// Package retention은 월 파티션을 미리 만들고 보관 기간이 지난 파티션과 지워진 객체를 정리함.
// 보관 기간과 지우면 안 되는 것의 거부는 DB 함수에 있음. 규칙은 docs/design/object-store.md 「월 파티션과 보관 기간」.
package retention

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/jackc/pgx/v5"
)

// Report는 정리 한 번의 결과.
type Report struct {
	Added   int64    // 새로 만든 파티션의 수
	Dropped []string // 보관 기간이 지나 지운 파티션
	Purged  int64    // 이력만 남기고 지운 객체의 수
}

func (r Report) String() string {
	return fmt.Sprintf("만든 파티션 %d개, 지운 파티션 %d개 %v, 지운 객체 %d개", r.Added, len(r.Dropped), r.Dropped, r.Purged)
}

type table struct {
	OID  uint32
	Name string
}

// Run은 정리를 한 번 실행함. 표마다 트랜잭션이 따로라 오류가 나도 앞에서 끝낸 일은 남고, 다시 부르면 이어서 함.
func Run(ctx context.Context, conn *pgx.Conn) (Report, error) {
	var done Report
	err := each(ctx, conn, "SELECT oid, oid::regclass::text FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relkind = 'p' ORDER BY relname",
		func(t table) error {
			n, err := call(ctx, conn, "SELECT add_month_partitions(%d)", t.OID)
			done.Added += n
			return err
		})
	if err != nil {
		return done, fmt.Errorf("파티션 만들기: %w", err)
	}
	err = each(ctx, conn, "SELECT p::oid, p::text FROM expired_partitions() p", func(t table) error {
		if _, err := call(ctx, conn, "SELECT count(*) FROM drop_expired_partition(%d)", t.OID); err != nil {
			return err
		}
		slog.InfoContext(ctx, "보관 기간이 지난 파티션을 지움", "partition", t.Name)
		done.Dropped = append(done.Dropped, t.Name)
		return nil
	})
	if err != nil {
		return done, fmt.Errorf("지난 파티션 지우기: %w", err)
	}
	err = each(ctx, conn, "SELECT t::oid, t::text FROM purgeable_tables() t", func(t table) error {
		for {
			n, err := call(ctx, conn, "SELECT purge_deleted(%d)", t.OID)
			done.Purged += n
			if err != nil || n == 0 {
				return err
			}
		}
	})
	if err != nil {
		return done, fmt.Errorf("지워진 객체 정리: %w", err)
	}
	return done, nil
}

func each(ctx context.Context, conn *pgx.Conn, list string, do func(table) error) error {
	rows, err := conn.Query(ctx, list)
	if err != nil {
		return err
	}
	tables, err := pgx.CollectRows(rows, pgx.RowToStructByPos[table])
	if err != nil {
		return err
	}
	for _, t := range tables {
		if err := do(t); err != nil {
			return fmt.Errorf("%s: %w", t.Name, err)
		}
	}
	return nil
}

// call은 표의 OID를 넣은 문장을 한 트랜잭션에서 실행하고 결과의 수를 돌려줌.
// 표의 잠금을 기다리는 동안 뒤에 온 읽기와 쓰기도 줄을 서므로 1초만 기다림.
// 두 문장을 한 번에 보내므로 이 프로세스가 중간에 멈춰도 잠금이 남지 않음.
func call(ctx context.Context, conn *pgx.Conn, sql string, target uint32) (int64, error) {
	results, err := conn.PgConn().Exec(ctx, "SET LOCAL lock_timeout = '1s'; "+fmt.Sprintf(sql, target)).ReadAll()
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(string(results[1].Rows[0][0]), 10, 64)
}
