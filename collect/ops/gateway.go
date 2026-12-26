package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Gateway는 게이트웨이 하나의 차단 목록을 읽는 어댑터.
type Gateway interface {
	// Name은 IpBlock.gateway의 값.
	Name() string
	// Blocks는 목록에 있는 항목 전부. 일부만 읽었으면 오류를 돌려줌.
	Blocks(context.Context) ([]Block, error)
}

// Block은 차단 목록의 항목. 만료가 지난 항목도 목록에 있으면 들어 있음.
type Block struct {
	ProposalID string
	CIDR       string
	ExpiresAt  time.Time
}

const maxBlocklist = 4 << 20

// Blocklist는 bot-guard의 차단 목록 파일. 형식은 bot-guard docs/design/v0.1-executor.md의 #20 절.
type Blocklist struct{ Gateway, Path string }

func (b Blocklist) Name() string { return b.Gateway }

func (b Blocklist) Blocks(context.Context) ([]Block, error) {
	f, err := os.Open(b.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxBlocklist+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxBlocklist {
		return nil, fmt.Errorf("%s: %d바이트를 넘음", b.Path, maxBlocklist)
	}
	blocks, err := parseBlocklist(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", b.Path, err)
	}
	return blocks, nil
}

func parseBlocklist(data []byte) ([]Block, error) {
	var list struct {
		Version int `json:"version"`
		Entries *[]struct {
			CIDR       string `json:"cidr"`
			ExpiresAt  int64  `json:"expires_at"`
			ProposalID string `json:"proposal_id"`
		} `json:"entries"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&list); err != nil {
		return nil, err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("차단 목록 뒤에 다른 값이 있음")
	}
	if list.Version != 1 || list.Entries == nil {
		return nil, errors.New("version 1의 차단 목록이 아님")
	}
	blocks := make([]Block, 0, len(*list.Entries))
	seen := map[string]bool{}
	for _, e := range *list.Entries {
		cidr, err := netip.ParsePrefix(e.CIDR)
		if err != nil || cidr.Masked().String() != e.CIDR || e.ExpiresAt <= 0 || e.ProposalID == "" || seen[e.ProposalID] {
			return nil, fmt.Errorf("항목 %q의 값이 잘못됨", e.ProposalID)
		}
		seen[e.ProposalID] = true
		blocks = append(blocks, Block{e.ProposalID, e.CIDR, time.Unix(e.ExpiresAt, 0)})
	}
	return blocks, nil
}

// Mismatch는 게이트웨이와 다른 IpBlock.
type Mismatch struct {
	ID     string
	Reason string // missing, cidr, expires_at, not_removed
}

// Marked는 차단 목록 하나를 대조한 결과.
type Marked struct {
	Mismatched []Mismatch
	Unrecorded []string // 목록에는 있고 온톨로지에 없는 항목의 제안 ID
	Drift      int      // 고친 IpBlock 수
}

// lateBy는 온톨로지에 적힌 만료가 게이트웨이보다 늦을 수 있는 시간. 액션은 되읽기를 마친 시각부터, 실행기는 승인 시각부터 ttl을 셈.
// 승인은 30분(block_ip의 expires_in)까지 유효하고, 나머지는 실행과 되읽기의 몫임.
const lateBy = 35 * time.Minute

// blockRow는 저장된 IpBlock에서 견주고 고치는 값.
type blockRow struct {
	CIDR       string
	ExpiresAt  time.Time
	RemovedAt  *time.Time
	ReadbackOK *bool
}

// judge는 저장된 차단을 목록의 항목(없으면 nil)과 견줘 고칠 값과 다른 이유를 돌려줌. 같으면 이유가 비어 있음.
func judge(b blockRow, entry *Block, now time.Time) (blockRow, string) {
	ended := b.RemovedAt != nil || !b.ExpiresAt.After(now)
	reason := ""
	switch {
	case entry == nil && !ended:
		reason = "missing"
	case entry == nil:
		if b.RemovedAt == nil {
			b.RemovedAt = &now
		}
	case entry.CIDR != b.CIDR:
		reason = "cidr"
	case ended:
		reason = "not_removed"
	case entry.ExpiresAt.After(b.ExpiresAt) || b.ExpiresAt.Sub(entry.ExpiresAt) > lateBy:
		reason = "expires_at"
	default:
		b.ExpiresAt = entry.ExpiresAt
	}
	ok := reason == ""
	b.ReadbackOK = &ok
	return b, reason
}

// blockID는 제안이 만든 IpBlock의 ID. 규칙은 types/ip_block.yaml의 description에 있음.
func blockID(proposalID string) string { return "ip_block:" + proposalID }

// MarkBlocks는 저장된 IpBlock을 게이트웨이의 차단 목록과 견줘 다른 것의 readback_ok를 false로 적음. 다시 같아지면 true로 돌림.
// IpBlock은 액션이 쓰는 객체라 db는 ontology_api로 접속한 풀임. 목록을 읽지 못하면 아무것도 바꾸지 않음.
func MarkBlocks(ctx context.Context, db *pgxpool.Pool, gateway Gateway) (Marked, error) {
	var observed time.Time
	if err := db.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&observed); err != nil {
		return Marked{}, err
	}
	blocks, err := gateway.Blocks(ctx)
	if err != nil {
		return Marked{}, fmt.Errorf("게이트웨이 %s의 차단 목록: %w", gateway.Name(), err)
	}
	entries, ids := map[string]*Block{}, []string{}
	for i, b := range blocks {
		id := blockID(b.ProposalID)
		entries[id], ids = &blocks[i], append(ids, id)
	}
	var marked Marked
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		// 주체가 없으면 행 보안이 security 표지가 붙은 차단을 모두 가림. docs/design/authz.md
		if _, err := tx.Exec(ctx, "SELECT set_config('ontology.subject', 'svc:reconcile-ops', true)"); err != nil {
			return err
		}
		// 목록을 읽기 시작한 뒤에 바뀐 행은 목록이 더 옛것일 수 있어 다음 대조로 미룸
		rows, err := tx.Query(ctx, `SELECT id, valid_from < $1, cidr, expires_at, removed_at, readback_ok FROM obj_ip_block
			WHERE gateway = $2 AND (removed_at IS NULL OR readback_ok IS NOT TRUE OR id = ANY ($3)) ORDER BY id FOR UPDATE`,
			observed, gateway.Name(), ids)
		if err != nil {
			return err
		}
		type stored struct {
			id      string
			settled bool
			row     blockRow
		}
		found, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (s stored, err error) {
			err = r.Scan(&s.id, &s.settled, &s.row.CIDR, &s.row.ExpiresAt, &s.row.RemovedAt, &s.row.ReadbackOK)
			return s, err
		})
		if err != nil {
			return err
		}
		recorded := map[string]bool{}
		for _, s := range found {
			recorded[s.id] = true
			if !s.settled {
				continue
			}
			row, reason := judge(s.row, entries[s.id], observed)
			if reason != "" {
				marked.Mismatched = append(marked.Mismatched, Mismatch{s.id, reason})
			}
			var changed bool
			err := tx.QueryRow(ctx, `UPDATE obj_ip_block SET readback_ok = $2, expires_at = $3, removed_at = $4, observed_at = greatest(observed_at, $5)
				WHERE id = $1 RETURNING old.valid_from <> new.valid_from`, s.id, row.ReadbackOK, row.ExpiresAt, row.RemovedAt, observed).Scan(&changed)
			if err != nil {
				return err
			}
			if changed {
				marked.Drift++
			}
		}
		for _, b := range blocks {
			if !recorded[blockID(b.ProposalID)] {
				marked.Unrecorded = append(marked.Unrecorded, b.ProposalID)
			}
		}
		return nil
	})
	if err != nil {
		return Marked{}, err
	}
	return marked, nil
}
