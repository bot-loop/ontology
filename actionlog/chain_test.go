package actionlog

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
	"testing"
)

var testRef = [16]byte{6: 0x40, 8: 0x80, 15: 1}

// 값은 docs/design/object-store.md에 있음. 바뀌면 이미 쌓인 연쇄를 검사할 수 없음.
func TestSum_Golden(t *testing.T) {
	first := Row{Seq: 1, Ref: testRef, Kind: "proposal:block_ip", Digest: sha256.Sum256([]byte("abc"))}
	first.Hash = first.Sum()
	if got := fmt.Sprintf("%x", first.Hash); got != "82aa5564f15a98a665bb0b6dff82e1891b3123f3787c1aff4ed54ce6e8f17719" {
		t.Errorf("첫 행 %s", got)
	}
	second := Row{Seq: 2, Ref: testRef, Kind: "erase", Prev: first.Hash}
	if got := fmt.Sprintf("%x", second.Sum()); got != "4bd36bf98765ee07f172a3439b83db4ffecbbf4b306967b8251613751bd3851b" {
		t.Errorf("둘째 행 %s", got)
	}
}

func chain(length int) []Row {
	rows := make([]Row, length)
	var prev Hash
	for i := range rows {
		rows[i] = Row{Seq: int64(i + 1), Ref: testRef, Kind: "outcome", Digest: Hash{byte(i)}, Prev: prev}
		rows[i].Hash = rows[i].Sum()
		prev = rows[i].Hash
	}
	return rows
}

func each(rows []Row) iter.Seq2[Row, error] {
	return func(yield func(Row, error) bool) {
		for _, row := range rows {
			if !yield(row, nil) {
				return
			}
		}
	}
}

func TestVerifyChain(t *testing.T) {
	good := chain(4)
	at := func(i int) Point { return Point{good[i-1].Seq, good[i-1].Hash} }
	for name, test := range map[string]struct {
		change  func(rows []Row) []Row
		start   Point
		anchors []Point
		want    []Break
	}{
		"그대로":        {anchors: []Point{{}, at(1), at(4)}},
		"행 없음":       {change: func([]Row) []Row { return nil }, anchors: []Point{{}}},
		"가운데부터":      {change: func(rows []Row) []Row { return rows[2:] }, start: at(2), anchors: []Point{at(2), at(3)}},
		"종류 변경":      {change: func(rows []Row) []Row { rows[1].Kind = "erase"; return rows }, want: []Break{{Code: HashMismatch, Seq: 2}}},
		"참조 변경":      {change: func(rows []Row) []Row { rows[1].Ref[0]++; return rows }, want: []Break{{Code: HashMismatch, Seq: 2}}},
		"본문 해시 변경":   {change: func(rows []Row) []Row { rows[3].Digest[31]++; return rows }, want: []Break{{Code: HashMismatch, Seq: 4}}},
		"해시까지 다시 계산": {change: func(rows []Row) []Row { rows[1].Kind = "erase"; rows[1].Hash = rows[1].Sum(); return rows }, want: []Break{{Code: PrevMismatch, Seq: 3}}},
		"앞 해시 변경":    {change: func(rows []Row) []Row { rows[2].Prev[0]++; rows[2].Hash = rows[2].Sum(); return rows }, want: []Break{{Code: PrevMismatch, Seq: 3}, {Code: PrevMismatch, Seq: 4}}},
		"첫 행 빠짐":     {change: func(rows []Row) []Row { return rows[1:] }, want: []Break{{Code: SeqGap, Seq: 2}}},
		"가운데 빠짐":     {change: func(rows []Row) []Row { return slices.Delete(rows, 1, 2) }, want: []Break{{Code: SeqGap, Seq: 3}}},
		"두 번 나옴":     {change: func(rows []Row) []Row { return slices.Insert(rows, 2, rows[1]) }, want: []Break{{Code: SeqGap, Seq: 2}}},
		"마지막 빠짐":     {change: func(rows []Row) []Row { return rows[:3] }, anchors: []Point{at(4)}, want: []Break{{Code: AnchorMissing, Seq: 4}}},
		"다른 앵커":      {anchors: []Point{at(2), {2, Hash{1}}, at(3)}, want: []Break{{Code: AnchorMismatch, Seq: 2}}},
		"다른 시작":      {change: func(rows []Row) []Row { return rows[2:] }, start: Point{2, Hash{1}}, want: []Break{{Code: PrevMismatch, Seq: 3}}},
	} {
		rows := slices.Clone(good)
		if test.change != nil {
			rows = test.change(rows)
		}
		head := test.start
		if len(rows) > 0 {
			last := rows[len(rows)-1]
			head = Point{last.Seq, last.Hash}
		}
		got, breaks, err := VerifyChain(each(rows), test.start, test.anchors...)
		if err != nil || got != head || !slices.Equal(breaks, test.want) {
			t.Errorf("%s: 마지막 행 %v, 어긋남 %v, 오류 %v. 원함 %v, %v", name, got, breaks, err, head, test.want)
		}
	}
}

func TestVerifyChain_ReadError(t *testing.T) {
	broken := errors.New("끊김")
	_, _, err := VerifyChain(func(yield func(Row, error) bool) {
		_ = yield(chain(1)[0], nil) && yield(Row{}, broken)
	}, Point{})
	if !errors.Is(err, broken) {
		t.Errorf("오류 %v", err)
	}
}

func TestParsePoint(t *testing.T) {
	hash := strings.Repeat("0a", 32)
	want := Point{Seq: 1204}
	for i := range want.Hash {
		want.Hash[i] = 0x0a
	}
	if got, err := ParsePoint("1204:" + hash); err != nil || got != want || got.String() != "1204:"+hash {
		t.Errorf("얻음 %v, 오류 %v", got, err)
	}
	for _, s := range []string{"", "1204", ":" + hash, "-1:" + hash, "x:" + hash, "1:", "1:" + hash[2:], "1:" + hash + "0a", "1:" + hash[1:], "1:zz" + hash[2:], "1:" + hash + ":"} {
		if got, err := ParsePoint(s); err == nil {
			t.Errorf("%q를 %v로 읽음", s, got)
		}
	}
}
