// Package worm은 액션 기록의 연쇄를 고치거나 지울 수 없는 저장소에 날마다 내보내고, 본문을 지울 수 있는 저장소에 백업함.
// 규칙은 docs/design/worm-export.md에 있음.
package worm

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"ontology/actionlog"
)

const format = "bot-loop/action-log-dump/v1"

// link는 앞 덤프를 가리킴.
type link struct {
	Date   string `json:"date"`
	SHA256 string `json:"sha256"`
}

// dump는 하루에 하나인 덤프. 앞 덤프의 머리 다음 행부터 담음.
type dump struct {
	Date  string // UTC 날짜
	Prev  *link  // 첫 덤프는 nil
	After actionlog.Point
	Rows  []actionlog.Row
}

func (d dump) head() actionlog.Point {
	if len(d.Rows) == 0 {
		return d.After
	}
	last := d.Rows[len(d.Rows)-1]
	return actionlog.Point{Seq: last.Seq, Hash: last.Hash}
}

// 파일의 첫 줄과 나머지 줄.
type (
	header struct {
		Format string `json:"format"`
		Date   string `json:"date"`
		Prev   *link  `json:"prev"`
		After  string `json:"after"`
		Head   string `json:"head"`
		Rows   int    `json:"rows"`
	}
	line struct {
		Seq    int64  `json:"seq"`
		Ref    string `json:"ref"`
		Kind   string `json:"kind"`
		Digest string `json:"digest"`
		Prev   string `json:"prev_hash"`
		Hash   string `json:"hash"`
	}
)

func (d dump) encode() ([]byte, error) {
	var out bytes.Buffer
	lines := json.NewEncoder(&out)
	err := lines.Encode(header{format, d.Date, d.Prev, d.After.String(), d.head().String(), len(d.Rows)})
	for _, r := range d.Rows {
		err = errors.Join(err, lines.Encode(line{r.Seq, hex.EncodeToString(r.Ref[:]), r.Kind,
			hex.EncodeToString(r.Digest[:]), hex.EncodeToString(r.Prev[:]), hex.EncodeToString(r.Hash[:])}))
	}
	return out.Bytes(), err
}

// decode는 encode가 만든 글만 받음. 다시 만든 글과 비교하므로 잘린 파일, 더 붙은 필드, 틀린 머리가 모두 오류임.
func decode(content []byte) (dump, error) {
	lines := json.NewDecoder(bytes.NewReader(content))
	var h header
	if err := lines.Decode(&h); err != nil {
		return dump{}, err
	}
	if h.Format != format {
		return dump{}, fmt.Errorf("모르는 형식 %q", h.Format)
	}
	d := dump{Date: h.Date, Prev: h.Prev}
	var err error
	if d.After, err = actionlog.ParsePoint(h.After); err != nil {
		return dump{}, err
	}
	for range h.Rows {
		var l line
		if err := lines.Decode(&l); err != nil {
			return dump{}, err
		}
		row := actionlog.Row{Seq: l.Seq, Kind: l.Kind}
		for _, field := range []struct {
			to   []byte
			text string
		}{{row.Ref[:], l.Ref}, {row.Digest[:], l.Digest}, {row.Prev[:], l.Prev}, {row.Hash[:], l.Hash}} {
			b, err := hex.DecodeString(field.text)
			if err != nil || copy(field.to, b) != len(b) {
				return dump{}, fmt.Errorf("%d번 행의 16진이 틀림", l.Seq)
			}
		}
		d.Rows = append(d.Rows, row)
	}
	again, err := d.encode()
	if err != nil {
		return dump{}, err
	}
	if !bytes.Equal(again, content) {
		return dump{}, errors.New("정한 모양과 다름")
	}
	return d, nil
}

// 덤프의 어긋남. 연쇄의 코드는 actionlog에 있음.
const (
	DumpMalformed    = "dump_malformed"     // 정한 모양이 아님
	DumpMissing      = "dump_missing"       // 보관 기간이 남은 앞 덤프가 없음
	DumpPrevMismatch = "dump_prev_mismatch" // 앞 덤프의 해시와 다름
	DumpGap          = "dump_gap"           // 앞 덤프의 머리 다음부터가 아님
	DumpStale        = "dump_stale"         // 마지막 덤프가 어제보다 이름
	LockMissing      = "lock_missing"       // compliance 잠금이 없거나 정한 날짜보다 일찍 풀림
	UnexpectedObject = "unexpected_object"  // 덮어쓴 버전, 삭제 표시, 이름이 다른 객체
)

// retainUntil은 그 날짜의 덤프를 지울 수 없는 마지막 시각. 덤프한 날이 끝나고 5년.
func retainUntil(date string) (time.Time, error) {
	day, err := time.Parse(time.DateOnly, date)
	return day.AddDate(5, 0, 1), err
}

// audit는 날짜 순서로 받은 덤프를 앞 덤프와 맞춰 봄.
type audit struct {
	now    time.Time
	report actionlog.Report
	prev   *link // 앞서 본 덤프
	intact bool  // 앞서 본 덤프를 읽어 머리를 앎
}

func (a *audit) add(code, date string, seq int64) {
	a.report.Breaks = append(a.report.Breaks, actionlog.Break{Code: code, Seq: seq, Record: date})
}

// next는 덤프 하나를 보고 그 행을 돌려줌.
func (a *audit) next(date string, content []byte) ([]actionlog.Row, error) {
	sum := sha256.Sum256(content)
	prev, intact := a.prev, a.intact
	a.prev = &link{date, hex.EncodeToString(sum[:])}
	d, err := decode(content)
	a.intact = err == nil && d.Date == date
	if !a.intact {
		a.add(DumpMalformed, date, 0)
		return nil, nil
	}
	switch {
	case d.Prev != nil && prev != nil && d.Prev.Date == prev.Date:
		if d.Prev.SHA256 != prev.SHA256 {
			a.add(DumpPrevMismatch, date, d.After.Seq)
		}
		if intact && d.After != a.report.Head {
			a.add(DumpGap, date, d.After.Seq)
		}
	case d.Prev != nil:
		until, err := retainUntil(d.Prev.Date)
		if err != nil || until.After(a.now) {
			a.add(DumpMissing, date, d.After.Seq)
		}
	case prev != nil:
		a.add(DumpMissing, date, d.After.Seq)
	case d.After != actionlog.Point{}:
		a.add(DumpGap, date, d.After.Seq)
	}
	head, breaks, err := actionlog.VerifyChain(func(yield func(actionlog.Row, error) bool) {
		for _, row := range d.Rows {
			if !yield(row, nil) {
				return
			}
		}
	}, d.After)
	if err != nil {
		return nil, err
	}
	for _, b := range breaks {
		a.add(b.Code, date, b.Seq)
	}
	a.report.Head = head
	a.report.Rows += int64(len(d.Rows))
	for _, row := range d.Rows {
		if row.Kind == "erase" {
			a.report.Erased++
		}
	}
	return d.Rows, nil
}
