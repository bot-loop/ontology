package main

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Store는 스키마대로 저장소를 읽는다. 쓰지 않는다.
type Store struct {
	db     *sql.DB
	schema Schema
	now    time.Time // 조건의 상대 시각("7d")을 세는 기준
}

// OpenStore는 SQLite 파일을 읽기 전용으로 연다. now는 조건의 상대 시각을 세는 기준이다.
func OpenStore(path string, s Schema, now time.Time) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?mode=ro")
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		return nil, errors.Join(fmt.Errorf("%s: %w", path, err), db.Close())
	}
	return &Store{db: db, schema: s, now: now}, nil
}

func (st *Store) Close() error { return st.db.Close() }

// Instance는 객체 하나다. Values는 스키마의 properties 순서다.
type Instance struct {
	Key    string
	Values []string
}

// value는 열 하나의 값이다. column은 o의 key나 속성이어야 한다.
func (in Instance) value(o Object, column string) string {
	if i := slices.Index(o.Properties, column); i >= 0 {
		return in.Values[i]
	}
	return in.Key
}

// selectSQL은 key로 묶은 객체를 읽는 문장이다. 같은 key의 행이 여럿이면 속성마다 가장 큰 값을 쓴다.
func selectSQL(o Object, where string) string {
	cols := []string{"CAST(" + o.Key + " AS TEXT)"}
	for _, p := range o.Properties {
		cols = append(cols, "MAX("+p+")")
	}
	return "SELECT " + strings.Join(cols, ", ") + " FROM " + o.Table + where + " GROUP BY " + o.Key + " ORDER BY " + o.Key
}

func (st *Store) query(o Object, where string, args ...any) ([]Instance, error) {
	rows, err := st.db.Query(selectSQL(o, where), args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }() // 오류는 rows.Err로 본다
	var out []Instance
	for rows.Next() {
		in := Instance{Values: make([]string, len(o.Properties))}
		raw := make([]any, len(o.Properties))
		dest := []any{&in.Key}
		for i := range raw {
			dest = append(dest, &raw[i])
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		for i, v := range raw {
			in.Values[i] = format(v, slices.Contains(o.Times, o.Properties[i]))
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

func format(v any, isTime bool) string {
	switch x := v.(type) {
	case nil:
		return ""
	case int64:
		if !isTime {
			return fmt.Sprint(x)
		}
		// 저널은 없는 시각을 0으로도 적는다 (알린 적 없는 실행의 reminded_at).
		if x == 0 {
			return ""
		}
		return time.UnixMilli(x).Format(time.RFC3339)
	case []byte:
		return string(x)
	default:
		return fmt.Sprint(x)
	}
}

func (st *Store) object(typ string) (Object, error) {
	o, ok := st.schema.Objects[typ]
	if !ok {
		return o, fmt.Errorf("객체 종류 %q를 모릅니다 (%s)", typ, strings.Join(st.schema.Types(), ", "))
	}
	return o, nil
}

// Check는 스키마에 적힌 표와 열이 저장소에 실제로 있는지, 시각 속성과 숫자 속성이 정수로 선언된 열인지 본다.
func (st *Store) Check() error {
	var problems []error
	for _, typ := range st.schema.Types() {
		o := st.schema.Objects[typ]
		if _, err := st.query(o, " WHERE 0"); err != nil {
			problems = append(problems, fmt.Errorf("객체 %s: %w", typ, err))
			continue
		}
		for _, list := range []struct {
			name, use string
			columns   []string
		}{
			{"times", "시각으로 읽습니다", o.Times},
			{"numbers", "숫자로 견줍니다", o.Numbers},
		} {
			for _, c := range list.columns {
				var declared string
				if err := st.db.QueryRow("SELECT type FROM pragma_table_info(?) WHERE name = ?", o.Table, c).Scan(&declared); err != nil {
					problems = append(problems, fmt.Errorf("객체 %s: %s의 %s: %w", typ, list.name, c, err))
					continue
				}
				// SQLite는 선언에 INT가 든 열만 정수로 견준다. 글자 열은 "10"이 "9"보다 앞서고, 어떤 밀리초 수보다도 뒤다.
				if !strings.Contains(strings.ToUpper(declared), "INT") {
					problems = append(problems, fmt.Errorf("객체 %s: %s의 %s는 저널에서 %q 열입니다 (정수 열만 %s)", typ, list.name, c, declared, list.use))
				}
			}
		}
	}
	return errors.Join(problems...)
}

// 조건의 연산자다. >=를 >로 읽지 않게 긴 것부터 맞춘다.
var operators = []string{">=", "<=", "=", ">", "<"}

// timeLayouts는 시각 열과 견줄 값의 형식과 그 값이 가리키는 구간의 길이다. 시간대를 적지 않은 값은 표에 찍히는 것과 같은 이 기계의 시간대로 읽는다.
var timeLayouts = []struct {
	layout string
	next   func(time.Time) time.Time
}{
	{time.DateOnly, func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }},
	{"2006-01-02T15:04", func(t time.Time) time.Time { return t.Add(time.Minute) }},
	{"2006-01-02T15:04:05", func(t time.Time) time.Time { return t.Add(time.Second) }},
	{time.RFC3339, func(t time.Time) time.Time { return t.Add(time.Second) }},
}

// timeRange는 value가 가리키는 구간 [from, to)다. 날짜만 적으면 그날 하루, 분까지 적으면 그 1분, 초까지 적으면 그 1초다.
// "7d"는 now에서 달력으로 7일 전의 그 순간이다. software-factory의 stats -since와 같은 표기이고 같은 때를 가리킨다.
func timeRange(value string, now time.Time) (from, to time.Time, err error) {
	if days, ok := strings.CutSuffix(value, "d"); ok {
		// 16비트로 읽어 부호가 붙은 수와 AddDate가 넘치는 큰 수를 거른다.
		if n, err := strconv.ParseUint(days, 10, 16); err == nil && n > 0 {
			from = now.AddDate(0, 0, -int(n))
			// 저널의 시각은 밀리초라서 1밀리초가 한 순간이다.
			return from, from.Add(time.Millisecond), nil
		}
	}
	for _, l := range timeLayouts {
		if from, err = time.ParseInLocation(l.layout, value, time.Local); err == nil {
			return from, l.next(from), nil
		}
	}
	return from, to, fmt.Errorf("시각 %q를 읽을 수 없습니다 (2026-12-01, 2026-12-01T09:00, 2026-12-01T09:00:00, 2026-12-01T09:00:00+09:00, 또는 7d 같은 날수)", value)
}

// condition은 "속성<연산자>값" 하나를 WHERE에 넣을 식과 묶을 값으로 바꾼다. SQL에는 o의 열 이름과 operators의 연산자만 들어간다.
func condition(o Object, c string, now time.Time) (string, any, error) {
	i := strings.IndexAny(c, "=<>")
	if i < 0 || !slices.Contains(o.Columns(), c[:i]) {
		return "", nil, fmt.Errorf("조건 %q를 읽을 수 없습니다 (%s 뒤에 %s와 값)", c, strings.Join(o.Columns(), ", "), strings.Join(operators, ", "))
	}
	name := c[:i]
	op := operators[slices.IndexFunc(operators, func(op string) bool { return strings.HasPrefix(c[i:], op) })]
	value := c[i+len(op):]
	if op == "=" {
		return "CAST(" + name + " AS TEXT) = ?", value, nil
	}
	// 견주는 뜻이 스키마에 적힌 속성만 받는다. 글자 속성은 "T-10"이 "T-2"보다 앞서서 받지 않는다.
	if slices.Contains(o.Numbers, name) {
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return "", nil, fmt.Errorf("조건 %q: 수 %q를 읽을 수 없습니다 (3 같은 정수)", c, value)
		}
		return name + " " + op + " ?", n, nil
	}
	if !slices.Contains(o.Times, name) {
		return "", nil, fmt.Errorf("조건 %q: %s는 시각 속성과 숫자 속성(%s)에만 씁니다", c, op, strings.Join(slices.Concat(o.Times, o.Numbers), ", "))
	}
	from, to, err := timeRange(value, now)
	if err != nil {
		return "", nil, fmt.Errorf("조건 %q: %w", c, err)
	}
	// 값이 가리키는 구간을 통째로 넣거나 뺀다. <=는 구간의 끝까지, >는 구간이 끝난 뒤부터다.
	// 0으로 적힌 없는 시각은 NULL처럼 어느 쪽에도 맞지 않게 한다.
	column := "NULLIF(" + name + ", 0)"
	switch op {
	case ">=":
		return column + " >= ?", from.UnixMilli(), nil
	case ">":
		return column + " >= ?", to.UnixMilli(), nil
	case "<=":
		return column + " < ?", to.UnixMilli(), nil
	default:
		return column + " < ?", from.UnixMilli(), nil
	}
}

// List는 그 종류의 객체를 돌려준다. conditions는 "속성=값"이나 "속성>=값" 같은 비교이고, 모두 맞는 것만 고른다.
func (st *Store) List(typ string, conditions ...string) ([]Instance, error) {
	o, err := st.object(typ)
	if err != nil {
		return nil, err
	}
	var where []string
	var args []any
	for _, c := range conditions {
		expr, arg, err := condition(o, c, st.now)
		if err != nil {
			return nil, err
		}
		where = append(where, expr)
		args = append(args, arg)
	}
	if len(where) == 0 {
		return st.query(o, "")
	}
	return st.query(o, " WHERE "+strings.Join(where, " AND "), args...)
}

// Tally는 값 하나와 그 값을 가진 객체의 수다.
type Tally struct {
	Value string
	Count int
}

// Count는 conditions에 맞는 객체를 column의 값별로 센다. List가 돌려주는 객체를 세므로 수의 합은 List의 길이와 같다.
func (st *Store) Count(typ, column string, conditions ...string) ([]Tally, error) {
	o, err := st.object(typ)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(o.Columns(), column) {
		return nil, fmt.Errorf("%s에 열 %q가 없습니다 (%s)", typ, column, strings.Join(o.Columns(), ", "))
	}
	items, err := st.List(typ, conditions...)
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	for _, in := range items {
		counts[in.value(o, column)]++
	}
	return tallies(counts), nil
}

// tallies는 값별 수를 많은 값부터, 수가 같으면 값의 순서로 늘어놓는다.
func tallies(counts map[string]int) []Tally {
	out := make([]Tally, 0, len(counts))
	for v, n := range counts {
		out = append(out, Tally{Value: v, Count: n})
	}
	slices.SortFunc(out, func(a, b Tally) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Value, b.Value))
	})
	return out
}

// Related는 객체에서 링크 하나를 따라간 결과다. Out이면 이 객체가 가리키는 쪽이고, 아니면 이 객체를 가리키는 쪽이다.
type Related struct {
	Link string   `json:"link"`
	Out  bool     `json:"out"`
	Type string   `json:"type"`
	Keys []string `json:"keys"`
}

// Show는 객체 하나와, 링크로 이어진 객체의 key를 돌려준다.
func (st *Store) Show(typ, key string) (Instance, []Related, error) {
	o, err := st.object(typ)
	if err != nil {
		return Instance{}, nil, err
	}
	found, err := st.query(o, " WHERE "+o.Key+" = ?", key)
	if err != nil {
		return Instance{}, nil, err
	}
	if len(found) == 0 {
		return Instance{}, nil, fmt.Errorf("%s %q가 없습니다", typ, key)
	}
	var related []Related
	for _, l := range st.schema.Links {
		if l.From == typ {
			related = append(related, Related{Link: l.Name, Out: true, Type: l.To, Keys: []string{found[0].value(o, l.Column)}})
		}
		if l.To == typ {
			from := st.schema.Objects[l.From]
			pointing, err := st.query(from, " WHERE "+l.Column+" = ?", key)
			if err != nil {
				return Instance{}, nil, err
			}
			r := Related{Link: l.Name, Type: l.From, Keys: make([]string, 0, len(pointing))}
			for _, p := range pointing {
				r.Keys = append(r.Keys, p.Key)
			}
			related = append(related, r)
		}
	}
	return found[0], related, nil
}
