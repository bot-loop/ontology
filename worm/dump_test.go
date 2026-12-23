package worm

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"testing"
	"time"

	"ontology/actionlog"
)

// chain은 after 다음에 이어지는 행을 만듦.
func chain(after actionlog.Point, kinds ...string) []actionlog.Row {
	var rows []actionlog.Row
	for _, kind := range kinds {
		row := actionlog.Row{Seq: after.Seq + 1, Ref: [16]byte{byte(after.Seq + 1)}, Kind: kind, Digest: actionlog.Hash{0xd1}, Prev: after.Hash}
		row.Hash = row.Sum()
		after = actionlog.Point{Seq: row.Seq, Hash: row.Hash}
		rows = append(rows, row)
	}
	return rows
}

func encoded(t *testing.T, d dump) []byte {
	t.Helper()
	content, err := d.encode()
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func linkTo(date string, content []byte) *link {
	sum := sha256.Sum256(content)
	return &link{date, hex.EncodeToString(sum[:])}
}

// 저장소에 5년 남는 형식이라 바이트가 달라지면 실패해야 함.
func TestEncode_Golden(t *testing.T) {
	d := dump{Date: "2026-12-25", Prev: &link{"2026-12-24", strings.Repeat("ab", 32)}, Rows: chain(actionlog.Point{}, "proposal:block_ip")}
	zero := strings.Repeat("0", 64)
	hash := hex.EncodeToString(d.Rows[0].Hash[:])
	want := `{"format":"bot-loop/action-log-dump/v1","date":"2026-12-25","prev":{"date":"2026-12-24","sha256":"` + strings.Repeat("ab", 32) +
		`"},"after":"0:` + zero + `","head":"1:` + hash + `","rows":1}
{"seq":1,"ref":"01` + strings.Repeat("0", 30) + `","kind":"proposal:block_ip","digest":"d1` + strings.Repeat("0", 62) + `","prev_hash":"` + zero + `","hash":"` + hash + `"}
`
	if got := string(encoded(t, d)); got != want {
		t.Errorf("덤프\n%s원함\n%s", got, want)
	}
}

func TestDecode(t *testing.T) {
	content := string(encoded(t, dump{Date: "2026-12-24", Rows: chain(actionlog.Point{}, "proposal:block_ip", "erase")}))
	if d, err := decode([]byte(content)); err != nil || len(d.Rows) != 2 || d.head().Seq != 2 {
		t.Errorf("덤프 %+v, 오류 %v", d, err)
	}
	lines := strings.SplitAfter(content, "\n")
	for name, bad := range map[string]string{
		"빈 파일":     "",
		"다른 형식":    strings.Replace(content, "/v1", "/v2", 1),
		"잘린 행":     lines[0] + lines[1],
		"잘린 줄":     content[:len(content)-2],
		"더 붙은 행":   content + lines[2],
		"더 붙은 필드":  strings.Replace(content, `"kind"`, `"reason":"x","kind"`, 1),
		"틀린 머리":    strings.Replace(content, `"head":"2:`, `"head":"3:`, 1),
		"음수인 행 수":  strings.Replace(content, `"rows":2`, `"rows":-1`, 1),
		"짧은 참조 ID": strings.Replace(content, `"ref":"01`, `"ref":"`, 1),
		"긴 해시":     strings.Replace(content, `"digest":"d1`, `"digest":"d1d1`, 1),
		"16진이 아님":  strings.Replace(content, `"digest":"d1`, `"digest":"zz`, 1),
	} {
		if bad == content {
			t.Fatalf("%s: 바꾼 것이 없음", name)
		}
		if _, err := decode([]byte(bad)); err == nil {
			t.Errorf("%s: 받아들임", name)
		}
	}
}

func TestAudit(t *testing.T) {
	first := dump{Date: "2026-12-24", Rows: chain(actionlog.Point{}, "proposal:block_ip", "approval:block_ip")}
	second := dump{Date: "2026-12-25", Prev: linkTo(first.Date, encoded(t, first)), After: first.head()}
	third := dump{Date: "2026-12-27", Prev: linkTo(second.Date, encoded(t, second)), After: second.head(), Rows: chain(second.head(), "erase")}
	type file struct {
		date    string
		content []byte
	}
	files := func(dumps ...dump) (all []file) {
		for _, d := range dumps {
			all = append(all, file{d.Date, encoded(t, d)})
		}
		return all
	}
	edit := func(d dump, change func(*dump)) dump {
		d.Rows = slices.Clone(d.Rows)
		change(&d)
		return d
	}
	now := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	for name, test := range map[string]struct {
		files []file
		now   time.Time
		want  []actionlog.Break
	}{
		"정상": {files(first, second, third), now, nil},
		"앞 덤프가 바뀜": {files(edit(first, func(d *dump) { d.Rows[0].Kind = "proposal:open_pr"; d.Rows[0].Hash = d.Rows[0].Sum() }), second, third), now,
			[]actionlog.Break{{Code: actionlog.PrevMismatch, Seq: 2, Record: first.Date}, {Code: DumpPrevMismatch, Seq: 2, Record: second.Date}}},
		"가운데가 없음":    {files(first, third), now, []actionlog.Break{{Code: DumpMissing, Seq: 2, Record: third.Date}}},
		"처음이 없음":     {files(second, third), now, []actionlog.Break{{Code: DumpMissing, Seq: 2, Record: second.Date}}},
		"처음이 만료됨":    {files(second, third), time.Date(2031, 12, 25, 0, 0, 0, 0, time.UTC), nil},
		"만료되기 직전":    {files(second, third), time.Date(2031, 12, 24, 23, 59, 59, 0, time.UTC), []actionlog.Break{{Code: DumpMissing, Seq: 2, Record: second.Date}}},
		"앞이 없다고 적음":  {files(first, edit(second, func(d *dump) { d.Prev = nil })), now, []actionlog.Break{{Code: DumpMissing, Seq: 2, Record: second.Date}}},
		"첫 덤프가 중간부터": {files(edit(second, func(d *dump) { d.Prev = nil })), now, []actionlog.Break{{Code: DumpGap, Seq: 2, Record: second.Date}}},
		"행을 건너뜀": {files(first, edit(second, func(d *dump) { d.After = actionlog.Point{Seq: 3} })), now,
			[]actionlog.Break{{Code: DumpGap, Seq: 3, Record: second.Date}}},
		"행이 바뀜": {files(first, second, edit(third, func(d *dump) { d.Rows[0].Digest = actionlog.Hash{1} })), now,
			[]actionlog.Break{{Code: actionlog.HashMismatch, Seq: 3, Record: third.Date}}},
		"읽을 수 없음":    {append(files(first), file{second.Date, []byte("{}\n")}), now, []actionlog.Break{{Code: DumpMalformed, Record: second.Date}}},
		"이름과 날짜가 다름": {[]file{{"2026-12-23", encoded(t, first)}}, now, []actionlog.Break{{Code: DumpMalformed, Record: "2026-12-23"}}},
	} {
		check := audit{now: test.now}
		for _, f := range test.files {
			if _, err := check.next(f.date, f.content); err != nil {
				t.Fatal(err)
			}
		}
		if !slices.Equal(check.report.Breaks, test.want) {
			t.Errorf("%s: 어긋남 %v, 원함 %v", name, check.report.Breaks, test.want)
		}
	}

	check := audit{now: now}
	for _, f := range files(first, second, third) {
		if _, err := check.next(f.date, f.content); err != nil {
			t.Fatal(err)
		}
	}
	if r := check.report; r.Rows != 3 || r.Erased != 1 || r.Head != third.head() {
		t.Errorf("결과 %+v", r)
	}
}

func TestRetainUntil(t *testing.T) {
	for date, want := range map[string]string{"2026-12-24": "2031-12-25", "2028-02-29": "2033-03-02", "2026-12-31": "2032-01-01"} {
		if got, err := retainUntil(date); err != nil || got.Format(time.DateOnly) != want {
			t.Errorf("%s: %v, 오류 %v. 원함 %s", date, got, err, want)
		}
	}
}
