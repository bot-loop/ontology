package worm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"

	"ontology/actionlog"
)

// Bodies는 본문을 백업하는 버킷. 지운 것이 옛 버전으로 남지 않게 버전 관리를 켠 적이 없어야 함.
type Bodies struct {
	Client *s3.Client
	Bucket string
}

const (
	bodyPrefix = "action-body/"
	bodySuffix = ".json"
)

// body는 기록 하나의 백업. Body는 연쇄가 해시한 글 그대로임.
type body struct {
	Record   string  `json:"record"`
	RecordID string  `json:"record_id"`
	Proposal *string `json:"proposal"`
	Salt     []byte  `json:"salt"`
	Body     string  `json:"body"`
}

func bodyKey(ref [16]byte) string { return bodyPrefix + hex.EncodeToString(ref[:]) + bodySuffix }

// list는 백업이 있는 참조 ID를 돌려줌.
func (b Bodies) list(ctx context.Context) (map[[16]byte]bool, error) {
	versioning, err := b.Client.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{Bucket: &b.Bucket})
	if err != nil {
		return nil, fmt.Errorf("버킷의 버전 관리를 읽지 못함: %w", err)
	}
	if versioning.Status != "" {
		return nil, fmt.Errorf("본문 버킷의 버전 관리가 %s라 지운 본문이 옛 버전으로 남음", versioning.Status)
	}
	refs := map[[16]byte]bool{}
	pages := s3.NewListObjectsV2Paginator(b.Client, &s3.ListObjectsV2Input{Bucket: &b.Bucket, Prefix: aws.String(bodyPrefix)})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("본문 백업의 목록을 읽지 못함: %w", err)
		}
		for _, object := range page.Contents {
			key := aws.ToString(object.Key)
			id, err := hex.DecodeString(strings.TrimSuffix(strings.TrimPrefix(key, bodyPrefix), bodySuffix))
			if err != nil || len(id) != 16 || bodyKey([16]byte(id)) != key {
				return nil, fmt.Errorf("본문 백업이 아닌 객체 %s가 있음", key)
			}
			refs[[16]byte(id)] = true
		}
	}
	return refs, nil
}

// Backup은 백업에 없는 본문을 쓰고 지운 기록의 백업을 지움. 지웠다는 행이 연쇄에 있는 것만 지우므로
// 빈 DB나 다른 DB에 잘못 접속해도 백업이 사라지지 않음.
func (b Bodies) Backup(ctx context.Context, conn *pgx.Conn) (written, erased int, err error) {
	// DB보다 먼저 읽어야 그 사이에 더해진 기록을 DB에 없는 것으로 잘못 보지 않음
	backed, err := b.list(ctx)
	if err != nil {
		return 0, 0, err
	}
	current, err := refs(ctx, conn, "SELECT ref FROM action_ref")
	if err != nil {
		return 0, 0, err
	}
	var missing [][16]byte
	for _, ref := range current {
		if !backed[ref] {
			missing = append(missing, ref)
		}
	}
	var lost []error
	for chunk := range slices.Chunk(missing, 500) {
		bodies, err := readBodies(ctx, conn, chunk)
		if err != nil {
			return written, 0, fmt.Errorf("본문을 읽지 못함: %w", err)
		}
		for ref, body := range bodies {
			if body.Body == "" {
				lost = append(lost, fmt.Errorf("%s의 본문이 DB에 없음", body.RecordID))
				continue
			}
			content, err := json.Marshal(body)
			if err != nil {
				return written, 0, err
			}
			if _, err := b.Client.PutObject(ctx, &s3.PutObjectInput{
				Bucket: &b.Bucket, Key: aws.String(bodyKey(ref)), Body: bytes.NewReader(content), ContentType: aws.String("application/json"),
			}); err != nil {
				return written, 0, fmt.Errorf("본문 백업을 쓰지 못함: %w", err)
			}
			backed[ref] = true
			written++
		}
	}
	// 쓰는 동안 지운 기록도 지우도록 마지막에 읽음
	gone, err := refs(ctx, conn, "SELECT DISTINCT ref FROM action_log WHERE kind = 'erase'")
	if err != nil {
		return written, 0, err
	}
	for _, ref := range gone {
		if !backed[ref] {
			continue
		}
		if _, err := b.Client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &b.Bucket, Key: aws.String(bodyKey(ref))}); err != nil {
			return written, erased, fmt.Errorf("지운 기록의 백업을 지우지 못함: %w", err)
		}
		delete(backed, ref)
		erased++
	}
	for _, ref := range current {
		delete(backed, ref)
	}
	if len(backed) > 0 {
		lost = append(lost, fmt.Errorf("DB에 기록도 지웠다는 행도 없는 백업 %d개", len(backed)))
	}
	return written, erased, errors.Join(lost...)
}

func refs(ctx context.Context, conn *pgx.Conn, sql string) ([][16]byte, error) {
	rows, err := conn.Query(ctx, sql)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[[16]byte])
}

// readBodies는 그 사이에 지운 기록을 빼고 돌려줌. 본문 표에 행이 없으면 Body가 빔.
func readBodies(ctx context.Context, conn *pgx.Conn, ids [][16]byte) (map[[16]byte]body, error) {
	// 연쇄가 UTC로 찍은 글을 해시함
	if _, err := conn.Exec(ctx, "SET TIME ZONE 'UTC'"); err != nil {
		return nil, err
	}
	rows, err := conn.Query(ctx, actionlog.AllBodies+`
		SELECT r.ref, r.record, r.record_id, r.proposal, r.salt, coalesce(action_body(b.record, b.body), '')
		  FROM action_ref r LEFT JOIN body b ON b.record = r.record AND b.id = r.record_id
		 WHERE r.ref = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bodies := map[[16]byte]body{}
	for rows.Next() {
		var ref [16]byte
		var b body
		if err := rows.Scan(&ref, &b.Record, &b.RecordID, &b.Proposal, &b.Salt, &b.Body); err != nil {
			return nil, err
		}
		bodies[ref] = b
	}
	return bodies, rows.Err()
}

// 기록의 종류마다 본문을 두는 표.
var bodyTables = map[string]string{
	"proposal": "obj_proposal", "proposal_event": "proposal_event", "approval": "obj_approval", "execution": "obj_execution", "outcome": "obj_outcome",
}

// Restore는 연쇄를 복원한 DB에 본문을 넣음. 연쇄에 지웠다는 행이 있는 기록은 백업이 남아 있어도 넣지 않음.
// 백업이 없는 기록은 건너뜀. 그 기록은 본문까지 보는 검사에서 body_missing으로 드러남.
func (b Bodies) Restore(ctx context.Context, conn *pgx.Conn) (restored int, err error) {
	backed, err := b.list(ctx)
	if err != nil {
		return 0, err
	}
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		type entry struct {
			Ref    [16]byte
			Digest []byte
		}
		rows, err := tx.Query(ctx, `SELECT ref, digest FROM action_log l WHERE kind <> 'erase'
			AND NOT EXISTS (SELECT FROM action_log e WHERE e.ref = l.ref AND e.kind = 'erase') ORDER BY seq`)
		if err != nil {
			return err
		}
		entries, err := pgx.CollectRows(rows, pgx.RowToStructByPos[entry])
		if err != nil {
			return err
		}
		// 연쇄의 행은 이미 있으므로 다시 더하지 않게 함. 제안의 상태는 사건을 순서대로 넣을 때 트리거가 채움
		for _, table := range bodyTables {
			if _, err := tx.Exec(ctx, "ALTER TABLE "+table+" DISABLE TRIGGER append_action"); err != nil {
				return err
			}
		}
		for _, e := range entries {
			if !backed[e.Ref] {
				continue
			}
			content, err := get(ctx, b.Client, b.Bucket, bodyKey(e.Ref), nil)
			if err != nil {
				return fmt.Errorf("본문 백업을 읽지 못함: %w", err)
			}
			var item body
			if err := json.Unmarshal(content, &item); err != nil {
				return fmt.Errorf("%s: %w", bodyKey(e.Ref), err)
			}
			table, known := bodyTables[item.Record]
			if sum := sha256.Sum256(append(slices.Clone(item.Salt), item.Body...)); !known || !bytes.Equal(sum[:], e.Digest) {
				return fmt.Errorf("%s가 연쇄의 해시와 다름", bodyKey(e.Ref))
			}
			if _, err := tx.Exec(ctx, "INSERT INTO action_ref (ref, record, record_id, proposal, salt) VALUES ($1, $2, $3, $4, $5)",
				e.Ref, item.Record, item.RecordID, item.Proposal, item.Salt); err != nil {
				return err
			}
			// 해시한 글에 없는 두 열은 처음 값으로 채움
			if _, err := tx.Exec(ctx, "INSERT INTO "+table+" SELECT * FROM jsonb_populate_record(NULL::"+table+
				", jsonb_build_object('valid_from', now(), 'status', 'pending') || $1::text::jsonb)", item.Body); err != nil {
				return err
			}
			restored++
		}
		for _, table := range bodyTables {
			if _, err := tx.Exec(ctx, "ALTER TABLE "+table+" ENABLE TRIGGER append_action"); err != nil {
				return err
			}
		}
		return nil
	})
	return restored, err
}
