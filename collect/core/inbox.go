package core

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Inbox는 bot-runtime의 inbox를 ontology 소비자로 읽음.
// 읽는 순서와 잠금 번호는 bot-runtime docs/design/tasks/rt-inbox.md 「Go를 쓰지 않는 소비자」의 계약임.
type Inbox struct{ pool *pgxpool.Pool }

func NewInbox(pool *pgxpool.Pool) *Inbox { return &Inbox{pool} }

// Cursor는 처리를 마친 마지막 id.
func (b *Inbox) Cursor(ctx context.Context) (last int64, err error) {
	if err := b.pool.QueryRow(ctx, "SELECT last_id FROM inbox_cursor WHERE consumer = 'ontology'").Scan(&last); err != nil {
		return 0, fmt.Errorf("inbox 커서 읽기: %w", err)
	}
	return last, nil
}

// Advance는 커서를 last까지 옮김. 이미 그 뒤에 있으면 그대로 둠.
func (b *Inbox) Advance(ctx context.Context, last int64) error {
	if _, err := b.pool.Exec(ctx, "UPDATE inbox_cursor SET last_id = $1 WHERE consumer = 'ontology' AND last_id < $1", last); err != nil {
		return fmt.Errorf("inbox 커서 옮기기: %w", err)
	}
	return nil
}

// Read는 id가 after보다 큰 이벤트를 많아야 limit개의 id 범위에서 차례로 visit에 넘기고, 다음에 넘길 after를 돌려줌.
// visit이 false를 돌려주면 그 이벤트까지만 읽음.
func (b *Inbox) Read(ctx context.Context, after int64, limit int, visit func(Event) bool) (int64, error) {
	var bound *int64
	err := b.pool.QueryRow(ctx, "SELECT max(id) FROM (SELECT id FROM inbox WHERE id > $1 ORDER BY id LIMIT $2) ids", after, limit).Scan(&bound)
	if err != nil {
		return after, fmt.Errorf("inbox 범위 정하기: %w", err)
	}
	if bound == nil {
		return after, nil
	}
	// id를 먼저 받고 아직 커밋하지 않은 넣기를 기다림. 인자가 없으면 pgx가 한 번에 보내 잠금이 바로 풀림
	if _, err := b.pool.Exec(ctx, "SET LOCAL lock_timeout = '1s'; SELECT pg_advisory_xact_lock(1768841839, 1)"); err != nil {
		return after, fmt.Errorf("inbox의 앞선 넣기 기다리기: %w", err)
	}
	rows, err := b.pool.Query(ctx, `SELECT id, source, tenant, type, body FROM inbox
		WHERE id > $1 AND id <= $2 AND state = 'stored' ORDER BY id`, after, *bound)
	if err != nil {
		return after, fmt.Errorf("inbox 읽기: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		e, err := pgx.RowToStructByPos[Event](rows)
		if err != nil {
			return after, fmt.Errorf("inbox 읽기: %w", err)
		}
		if !visit(e) {
			return e.ID, nil
		}
	}
	if err := rows.Err(); err != nil {
		return after, fmt.Errorf("inbox 읽기: %w", err)
	}
	return *bound, nil
}
