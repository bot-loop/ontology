// Package actionlog는 액션 기록의 해시 연쇄를 검사함. 규칙은 docs/design/object-store.md에 있음.
package actionlog

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"iter"
	"strconv"
	"strings"
)

// Hash는 SHA-256 값.
type Hash [32]byte

// Row는 연쇄의 한 행.
type Row struct {
	Seq                int64
	Ref                [16]byte
	Kind               string
	Digest, Prev, Hash Hash
}

// Sum은 행의 내용으로 다시 계산한 hash. migrations의 action_log_hash()와 같은 형식임.
func (r Row) Sum() Hash {
	b := []byte("bot-loop/action-log/v1\x00")
	b = binary.BigEndian.AppendUint64(b, uint64(r.Seq))
	b = append(b, r.Prev[:]...)
	b = append(b, r.Ref[:]...)
	b = append(b, r.Digest[:]...)
	return sha256.Sum256(append(b, r.Kind...))
}

// Point는 연쇄의 한 자리. 글로는 <번호>:<16진 64자>.
type Point struct {
	Seq  int64
	Hash Hash
}

// ParsePoint는 String이 만든 글을 읽음.
func ParsePoint(s string) (Point, error) {
	number, text, _ := strings.Cut(s, ":")
	seq, err := strconv.ParseInt(number, 10, 64)
	hash, hexErr := hex.DecodeString(text)
	if err != nil || seq < 0 || hexErr != nil || len(hash) != len(Hash{}) {
		return Point{}, fmt.Errorf("%q가 <번호>:<16진 64자>가 아님", s)
	}
	return Point{seq, Hash(hash)}, nil
}

func (p Point) String() string { return fmt.Sprintf("%d:%x", p.Seq, p.Hash) }

// 어긋남의 코드. 앞의 여섯은 연쇄, 나머지는 본문의 검사.
const (
	SeqGap         = "seq_gap"          // 앞 행의 다음 번호가 아님
	PrevMismatch   = "prev_mismatch"    // 번호는 이어지는데 앞 행의 해시와 다름
	HashMismatch   = "hash_mismatch"    // 행의 내용으로 계산한 해시와 다름
	AnchorMismatch = "anchor_mismatch"  // 적어 둔 자리의 해시와 다름
	AnchorMissing  = "anchor_missing"   // 적어 둔 자리의 행이 없음
	HeadMismatch   = "head_mismatch"    // 마지막 행이 action_log_head와 다름
	BodyChanged    = "body_changed"     // 본문의 해시가 digest와 다름
	BodyMissing    = "body_missing"     // 본문이나 action_ref가 없는데 erase 행이 없음
	BodyUnlogged   = "body_unlogged"    // 본문은 있는데 연쇄에 없음
	ErasedBodyLeft = "erased_body_left" // erase 행이 있는데 action_ref가 남아 있음
	StatusMismatch = "status_mismatch"  // 제안의 상태가 사건을 차례로 적용한 값과 다름
)

// Break는 어긋난 자리 하나. Record는 본문 검사에서만 채움.
type Break struct {
	Code   string
	Seq    int64
	Record string
}

// VerifyChain은 start 다음 행부터 차례로 봄. 어긋난 뒤에도 끝까지 봄. 돌려주는 Point는 마지막 행.
// 행이 없으면 start를 돌려줌. 오류는 rows가 낸 것이고 거기서 멈춤.
func VerifyChain(rows iter.Seq2[Row, error], start Point, anchors ...Point) (Point, []Break, error) {
	var breaks []Break
	met := make([]bool, len(anchors))
	last := start
	visit := func(p Point) {
		last = p
		for i, anchor := range anchors {
			if anchor.Seq != p.Seq {
				continue
			}
			met[i] = true
			if anchor.Hash != p.Hash {
				breaks = append(breaks, Break{Code: AnchorMismatch, Seq: p.Seq})
			}
		}
	}
	visit(start)
	for row, err := range rows {
		if err != nil {
			return last, breaks, err
		}
		if row.Seq != last.Seq+1 {
			breaks = append(breaks, Break{Code: SeqGap, Seq: row.Seq})
		} else if row.Prev != last.Hash {
			breaks = append(breaks, Break{Code: PrevMismatch, Seq: row.Seq})
		}
		if row.Hash != row.Sum() {
			breaks = append(breaks, Break{Code: HashMismatch, Seq: row.Seq})
		}
		visit(Point{row.Seq, row.Hash})
	}
	for i, anchor := range anchors {
		if !met[i] {
			breaks = append(breaks, Break{Code: AnchorMissing, Seq: anchor.Seq})
		}
	}
	return last, breaks, nil
}
