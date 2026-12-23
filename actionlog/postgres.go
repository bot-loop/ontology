package actionlog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"iter"

	"github.com/jackc/pgx/v5"
)

// Report는 DB의 연쇄를 본 결과.
type Report struct {
	Head   Point // 마지막 행
	Rows   int64 // 본 행의 수. erase 포함
	Erased int64 // erase 행의 수
	Breaks []Break
}

// Verify는 DB의 연쇄를 봄. bodies면 본문까지 맞춰 봄. 오류는 검사하지 못했다는 뜻이고 어긋남은 Report에 있음.
func Verify(ctx context.Context, conn *pgx.Conn, start Point, anchors []Point, bodies bool) (Report, error) {
	return read(ctx, conn, start, anchors, bodies, func(Row) {})
}

// Read는 본문을 뺀 Verify와 같이 검사하면서 start 다음 행을 차례로 visit에 넘김.
func Read(ctx context.Context, conn *pgx.Conn, start Point, visit func(Row)) (Report, error) {
	return read(ctx, conn, start, nil, false, visit)
}

func read(ctx context.Context, conn *pgx.Conn, start Point, anchors []Point, bodies bool, visit func(Row)) (Report, error) {
	// 문장마다 스냅숏이 다르면 검사하는 동안 더해진 행 때문에 머리가 어긋나 보임
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Report{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }() // 읽기만 했으므로 되돌리지 못해도 잃는 것이 없음

	var report Report
	report.Head, report.Breaks, err = VerifyChain(readChain(ctx, tx, start, &report, visit), start, anchors...)
	if err != nil {
		return Report{}, err
	}
	var seq int64
	var hash []byte
	err = tx.QueryRow(ctx, "SELECT seq, hash FROM action_log_head").Scan(&seq, &hash)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Report{}, err
	}
	if err != nil || (Point{seq, toHash(hash)}) != report.Head {
		report.Breaks = append(report.Breaks, Break{Code: HeadMismatch, Seq: report.Head.Seq})
	}
	if !bodies {
		return report, nil
	}
	// 본문의 timestamptz는 세션의 시간대로 찍힘. 해시한 트리거도 UTC로 고정함
	if _, err := tx.Exec(ctx, "SET LOCAL TIME ZONE 'UTC'"); err != nil {
		return Report{}, err
	}
	for _, c := range []check{matchBodies(start), findUnlogged, replayStatus} {
		if err := c.run(ctx, tx, &report.Breaks); err != nil {
			return Report{}, err
		}
	}
	return report, nil
}

// readChain은 start 다음 행을 차례로 읽으며 report에 수를 세고 visit에 넘김.
func readChain(ctx context.Context, tx pgx.Tx, start Point, report *Report, visit func(Row)) iter.Seq2[Row, error] {
	return func(yield func(Row, error) bool) {
		rows, err := tx.Query(ctx, "SELECT seq, ref, kind, digest, prev_hash, hash FROM action_log WHERE seq > $1 ORDER BY seq", start.Seq)
		if err != nil {
			yield(Row{}, err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var row Row
			var digest, prev, hash []byte
			if err := rows.Scan(&row.Seq, &row.Ref, &row.Kind, &digest, &prev, &hash); err != nil {
				yield(Row{}, err)
				return
			}
			row.Digest, row.Prev, row.Hash = toHash(digest), toHash(prev), toHash(hash)
			report.Rows++
			if row.Kind == "erase" {
				report.Erased++
			}
			visit(row)
			if !yield(row, nil) {
				return
			}
		}
		if err := rows.Err(); err != nil {
			yield(Row{}, err)
		}
	}
}

// toHash는 길이가 다르게 변조된 값을 0으로 바꿈. 계산한 해시와 같을 수 없어 어긋남으로 드러남.
func toHash(b []byte) Hash {
	if len(b) != len(Hash{}) {
		return Hash{}
	}
	return Hash(b)
}

// check는 본문 검사 하나. row는 질의의 한 행을 보고 맞으면 Code가 빈 Break를 돌려줌.
type check struct {
	sql  string
	args []any
	row  func(pgx.CollectableRow) (Break, error)
}

func (c check) run(ctx context.Context, tx pgx.Tx, breaks *[]Break) error {
	rows, err := tx.Query(ctx, c.sql, c.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		b, err := c.row(rows)
		if err != nil {
			return err
		}
		if b.Code != "" {
			*breaks = append(*breaks, b)
		}
	}
	return rows.Err()
}

// AllBodies는 본문 다섯 표를 body(record, id, body) 하나로 모은 WITH 절.
const AllBodies = `WITH body (record, id, body) AS (
	SELECT 'proposal', id, to_jsonb(t) FROM obj_proposal t
	UNION ALL SELECT 'proposal_event', id, to_jsonb(t) FROM proposal_event t
	UNION ALL SELECT 'approval', id, to_jsonb(t) FROM obj_approval t
	UNION ALL SELECT 'execution', id, to_jsonb(t) FROM obj_execution t
	UNION ALL SELECT 'outcome', id, to_jsonb(t) FROM obj_outcome t
) `

// matchBodies는 start 다음 행을 본문과 맞춰 봄.
func matchBodies(start Point) check {
	return check{AllBodies + `
		SELECT l.seq, l.kind = 'erase', e.ref IS NOT NULL, l.digest, coalesce(r.record_id, ''), r.salt, action_body(b.record, b.body)
		  FROM action_log l
		  LEFT JOIN (SELECT DISTINCT ref FROM action_log WHERE kind = 'erase') e USING (ref)
		  LEFT JOIN action_ref r USING (ref)
		  LEFT JOIN body b ON b.record = r.record AND b.id = r.record_id
		 WHERE l.seq > $1 ORDER BY l.seq`, []any{start.Seq}, func(row pgx.CollectableRow) (Break, error) {
		var b Break
		var erase, erased bool
		var digest, salt []byte
		var body *string
		if err := row.Scan(&b.Seq, &erase, &erased, &digest, &b.Record, &salt, &body); err != nil {
			return b, err
		}
		switch {
		case erase && b.Record != "":
			b.Code = ErasedBodyLeft
		case erased: // 지운 기록의 원래 행
		case body == nil:
			b.Code = BodyMissing
		default:
			if sum := sha256.Sum256(append(salt, *body...)); !bytes.Equal(sum[:], digest) {
				b.Code = BodyChanged
			}
		}
		return b, nil
	}}
}

// findUnlogged는 연쇄 어디에도 없는 본문을 찾음. start 앞의 행에 이어진 본문은 연쇄에 있는 것으로 봄.
var findUnlogged = check{sql: AllBodies + `
	SELECT id FROM body b
	 WHERE NOT EXISTS (SELECT FROM action_ref r JOIN action_log l USING (ref)
	                    WHERE r.record_id = b.id AND r.record = b.record AND l.kind <> 'erase')
	 ORDER BY id`, row: func(row pgx.CollectableRow) (Break, error) {
	b := Break{Code: BodyUnlogged}
	err := row.Scan(&b.Record)
	return b, err
}}

// replayStatus는 제안마다 사건을 연쇄 순서로 다시 적용해 지금 상태와 비교함. Seq는 제안의 행.
var replayStatus = check{sql: `
	SELECT p.id, coalesce(p.status, ''), coalesce(min(pl.seq), 0),
	       coalesce(array_agg(e.status ORDER BY el.seq) FILTER (WHERE el.seq IS NOT NULL), '{}')
	  FROM obj_proposal p
	  LEFT JOIN (action_ref pr JOIN action_log pl ON pl.ref = pr.ref AND pl.kind <> 'erase') ON pr.record_id = p.id
	  LEFT JOIN (proposal_event e JOIN action_ref er ON er.record_id = e.id
	             JOIN action_log el ON el.ref = er.ref AND el.kind <> 'erase') ON e.proposal = p.id
	 GROUP BY p.id ORDER BY 3, 1`, row: func(row pgx.CollectableRow) (Break, error) {
	var b Break
	var status string
	var events []string
	err := row.Scan(&b.Record, &status, &b.Seq, &events)
	if status != replay(events) {
		b.Code = StatusMismatch
	}
	return b, err
}}

// replay는 migrations의 project_proposal_status()와 같은 규칙. 끝난 상태는 바뀌지 않고 approved는 pending으로 돌아가지 않음.
func replay(events []string) string {
	status := "pending"
	for _, next := range events {
		if status == "pending" || status == "approved" && next != "pending" {
			status = next
		}
	}
	return status
}
