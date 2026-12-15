package main

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"math"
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
// Derived는 이름별 파생 속성의 값이다. count가 열과 -stat에 쓰는 파생 속성만 계산해 든다. 표와 -json에는 찍지 않는다.
type Instance struct {
	Key     string
	Values  []string
	Derived map[string]string
}

// value는 이름 하나의 값이다. column은 o의 key, 속성, 읽어 둔 파생 속성이어야 한다.
func (in Instance) value(o Object, column string) string {
	if i := slices.Index(o.Properties, column); i >= 0 {
		return in.Values[i]
	}
	if _, ok := o.derived(column); ok {
		return in.Derived[column]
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

// query는 where에 맞는 객체를 읽는다. extra는 속성 뒤에 더 읽을 식(파생 속성)이고 그 값이 Instance.Derived에 names의 같은 자리 이름으로 든다.
// args는 extra의 ?와 where의 ?에 차례로 묶는다.
func (st *Store) query(o Object, names, extra []string, where string, args ...any) ([]Instance, error) {
	q := selectSQL(o, where)
	if len(extra) > 0 {
		q = strings.Replace(q, " FROM ", ", "+strings.Join(extra, ", ")+" FROM ", 1)
	}
	rows, err := st.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }() // 오류는 rows.Err로 본다
	var out []Instance
	for rows.Next() {
		in := Instance{Values: make([]string, len(o.Properties))}
		raw := make([]any, len(o.Properties)+len(extra))
		dest := []any{&in.Key}
		for i := range raw {
			dest = append(dest, &raw[i])
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		for i, v := range raw[:len(o.Properties)] {
			in.Values[i] = format(v, slices.Contains(o.Times, o.Properties[i]))
		}
		if len(extra) > 0 {
			in.Derived = make(map[string]string, len(extra))
		}
		for i, v := range raw[len(o.Properties):] {
			in.Derived[names[i]] = format(v, false)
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
		if _, err := st.query(o, nil, nil, " WHERE 0"); err != nil {
			problems = append(problems, fmt.Errorf("객체 %s: %w", typ, err))
			continue
		}
		for _, d := range o.Derived {
			expr, args, err := st.schema.derivedSQL(typ, d, st.now)
			if err == nil {
				_, err = st.query(o, []string{d.Name}, []string{expr}, " WHERE 0", args...)
			}
			if err != nil {
				problems = append(problems, fmt.Errorf("객체 %s: 파생 속성 %s: %w", typ, d.Name, err))
			}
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

// Notices는 조회를 틀리게 하지는 않지만 스키마를 고칠 거리를 돌려준다.
// 스키마의 어느 객체도 읽지 않는 열과, 이름이 _at으로 끝나는 정수 열인데 times에 없는 속성이다.
// 읽는 열은 같은 표를 읽는 모든 객체의 key와 속성을 합친 것이다. 읽다가 실패한 객체의 표는 Check가 알리므로 여기서 뺀다.
func (st *Store) Notices() ([]string, error) {
	var notices, tables []string
	read := map[string][]string{}
	failed := map[string]bool{}
	for _, typ := range st.schema.Types() {
		o := st.schema.Objects[typ]
		if _, err := st.query(o, nil, nil, " WHERE 0"); err != nil {
			failed[o.Table] = true
			continue
		}
		if _, seen := read[o.Table]; !seen {
			tables = append(tables, o.Table)
		}
		read[o.Table] = append(read[o.Table], o.Columns()...)
		for _, p := range o.Properties {
			if !strings.HasSuffix(p, "_at") || slices.Contains(o.Times, p) {
				continue
			}
			var declared string
			if err := st.db.QueryRow("SELECT type FROM pragma_table_info(?) WHERE name = ?", o.Table, p).Scan(&declared); err != nil {
				return nil, fmt.Errorf("객체 %s: %s: %w", typ, p, err)
			}
			if strings.Contains(strings.ToUpper(declared), "INT") {
				notices = append(notices, fmt.Sprintf("객체 %s, 속성 %s: 이름이 _at으로 끝나는 정수 열인데 times에 없습니다", typ, p))
			}
		}
	}
	slices.Sort(tables)
	for _, table := range tables {
		if failed[table] {
			continue
		}
		columns, err := st.tableColumns(table)
		if err != nil {
			return nil, err
		}
		for _, c := range columns {
			if !slices.Contains(read[table], c) {
				notices = append(notices, fmt.Sprintf("표 %s, 열 %s: 어느 객체의 key나 속성도 아닙니다", table, c))
			}
		}
	}
	return notices, nil
}

// tableColumns는 표의 열 이름을 선언 순서로 돌려준다.
func (st *Store) tableColumns(table string) ([]string, error) {
	rows, err := st.db.Query("SELECT name FROM pragma_table_info(?) ORDER BY cid", table)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }() // 오류는 rows.Err로 본다
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// 조건의 연산자다. >=를 >로 읽지 않게 긴 것부터 맞춘다.
var operators = []string{">=", "<=", "!=", "=", ">", "<"}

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
// "4w"는 now에서 28일 전이 든 주의 월요일 0시다. 그때부터 지금까지가 온 주 넷과 이번 주다. "0w"는 이번 주 월요일 0시다.
func timeRange(value string, now time.Time) (from, to time.Time, err error) {
	// 16비트로 읽어 부호가 붙은 수와 AddDate가 넘치는 큰 수를 거른다. 저널의 시각은 밀리초라서 1밀리초가 한 순간이다.
	if days, ok := strings.CutSuffix(value, "d"); ok {
		if n, err := strconv.ParseUint(days, 10, 16); err == nil && n > 0 {
			from = now.AddDate(0, 0, -int(n))
			return from, from.Add(time.Millisecond), nil
		}
	}
	if weeks, ok := strings.CutSuffix(value, "w"); ok {
		if n, err := strconv.ParseUint(weeks, 10, 16); err == nil {
			y, m, d := now.Date()
			from = time.Date(y, m, d-7*int(n)-sinceMonday(now), 0, 0, 0, 0, now.Location())
			return from, from.Add(time.Millisecond), nil
		}
	}
	for _, l := range timeLayouts {
		if from, err = time.ParseInLocation(l.layout, value, time.Local); err == nil {
			return from, l.next(from), nil
		}
	}
	return from, to, fmt.Errorf("시각 %q를 읽을 수 없습니다 (2026-12-01, 2026-12-01T09:00, 2026-12-01T09:00:00, 2026-12-01T09:00:00+09:00, 7d 같은 날수, 또는 4w 같은 주의 수)", value)
}

// sinceMonday는 t의 날이 그 주의 월요일에서 며칠 뒤인지다. 주는 월요일에 시작한다.
func sinceMonday(t time.Time) int {
	return (int(t.Weekday()) + 6) % 7
}

// filter는 조건 하나를 WHERE에 넣을 식과 묶을 값으로 바꾼 것이다. args는 식의 ?에 차례로 묶는다.
type filter struct {
	expr string
	args []any
	// 시각 속성을 >= <= > <로 견준 조건이면 time이 그 속성이고 args[0]이 밀리초다. after면 그때부터, 아니면 그때 앞까지를 고른다.
	time  string
	after bool
}

// condition은 종류 typ의 "속성<연산자>값" 하나를 읽는다. SQL에는 스키마의 열 이름, 파생 속성의 식, operators의 연산자만 들어간다.
func (s Schema) condition(typ string, c string, now time.Time) (filter, error) {
	o := s.Objects[typ]
	i := strings.IndexAny(c, "!=<>")
	j := -1
	if i >= 0 {
		j = slices.IndexFunc(operators, func(op string) bool { return strings.HasPrefix(c[i:], op) })
	}
	if j >= 0 {
		if expr, ok := o.Durations[c[:i]]; ok {
			return durationFilter(o, c, expr, operators[j], c[i+len(operators[j]):])
		}
	}
	if j < 0 || !slices.Contains(o.fields(), c[:i]) {
		return filter{}, fmt.Errorf("조건 %q를 읽을 수 없습니다 (%s 뒤에 %s와 값)", c, strings.Join(o.fields(), ", "), strings.Join(operators, ", "))
	}
	name, op := c[:i], operators[j]
	value := c[i+len(op):]
	if d, ok := o.derived(name); ok {
		// 파생 속성은 정수다. =와 !=는 글자로, 나머지는 정수와 견준다.
		// 값 없이 쓴 =와 !=는 시각 속성처럼 표에 빈 칸으로 찍히는지(min, max에 이어진 객체가 없는지)를 본다.
		expr, args, err := s.derivedSQL(typ, d, now)
		if err != nil {
			return filter{}, err
		}
		switch {
		case value == "" && op == "=":
			return filter{expr: expr + " IS NULL", args: args}, nil
		case value == "" && op == "!=":
			return filter{expr: expr + " IS NOT NULL", args: args}, nil
		}
		switch op {
		case "=":
			return filter{expr: "CAST(" + expr + " AS TEXT) = ?", args: append(args, value)}, nil
		case "!=":
			return filter{expr: "CAST(" + expr + " AS TEXT) IS NOT ?", args: append(args, value)}, nil
		}
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return filter{}, fmt.Errorf("조건 %q: 수 %q를 읽을 수 없습니다 (3 같은 정수)", c, value)
		}
		return filter{expr: expr + " " + op + " ?", args: append(args, n)}, nil
	}
	// 시각 속성에 값 없이 쓴 =와 !=는 표에 빈 칸으로 찍히는지를 본다. 저널은 없는 시각을 NULL로도 0으로도 적는다.
	if value == "" && (op == "=" || op == "!=") && slices.Contains(o.Times, name) {
		if op == "=" {
			return filter{expr: "NULLIF(" + name + ", 0) IS NULL"}, nil
		}
		return filter{expr: "NULLIF(" + name + ", 0) IS NOT NULL"}, nil
	}
	switch op {
	case "=":
		return filter{expr: "CAST(" + name + " AS TEXT) = ?", args: []any{value}}, nil
	case "!=":
		// =의 여집합이다. IS NOT은 NULL도 값과 다르다고 보아, 값이 NULL인 객체가 =와 != 어느 쪽에서도 빠지지 않는다.
		return filter{expr: "CAST(" + name + " AS TEXT) IS NOT ?", args: []any{value}}, nil
	}
	// 견주는 뜻이 스키마에 적힌 속성만 받는다. 글자 속성은 "T-10"이 "T-2"보다 앞서서 받지 않는다.
	if slices.Contains(o.Numbers, name) {
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return filter{}, fmt.Errorf("조건 %q: 수 %q를 읽을 수 없습니다 (3 같은 정수)", c, value)
		}
		return filter{expr: name + " " + op + " ?", args: []any{n}}, nil
	}
	if !slices.Contains(o.Times, name) {
		return filter{}, fmt.Errorf("조건 %q: %s는 시각 속성과 숫자 속성(%s)에만 씁니다", c, op, strings.Join(slices.Concat(o.Times, o.Numbers), ", "))
	}
	from, to, err := timeRange(value, now)
	if err != nil {
		return filter{}, fmt.Errorf("조건 %q: %w", c, err)
	}
	// 값이 가리키는 구간을 통째로 넣거나 뺀다. <=는 구간의 끝까지, >는 구간이 끝난 뒤부터다.
	// 0으로 적힌 없는 시각은 NULL처럼 어느 쪽에도 맞지 않게 한다.
	column := "NULLIF(" + name + ", 0)"
	switch op {
	case ">=":
		return filter{expr: column + " >= ?", args: []any{from.UnixMilli()}, time: name, after: true}, nil
	case ">":
		return filter{expr: column + " >= ?", args: []any{to.UnixMilli()}, time: name, after: true}, nil
	case "<=":
		return filter{expr: column + " < ?", args: []any{to.UnixMilli()}, time: name}, nil
	default:
		return filter{expr: column + " < ?", args: []any{from.UnixMilli()}, time: name}, nil
	}
}

// filters는 종류 typ의 조건들을 읽는다. "run.outcome=escalated"처럼 이름 앞에 종류와 .을 붙인 조건은 링크로 이어진 그 종류의 객체에 건다.
// 같은 종류에 건 조건은 이어진 객체 하나가 모두 맞아야 하므로 식 하나로 묶는다. 링크 조건은 점이 없는 조건들 뒤에 온다.
// "@이름"은 그 종류의 조건 묶음을 펼친 조건들이다.
func (s Schema) filters(typ string, conditions []string, now time.Time) ([]filter, error) {
	var out []filter
	var others []string
	linked := map[string][]string{}
	expanded, err := s.Objects[typ].expand(typ, conditions)
	if err != nil {
		return nil, err
	}
	for _, c := range expanded {
		if other, _, ok := strings.Cut(conditionName(c), "."); ok {
			if _, seen := linked[other]; !seen {
				others = append(others, other)
			}
			linked[other] = append(linked[other], c)
			continue
		}
		f, err := s.condition(typ, c, now)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	for _, other := range others {
		f, err := s.linkFilter(typ, other, linked[other], now)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

// durationFilter는 계산 속성(두 시각의 차이)의 크기 비교 하나를 읽는다. 값은 정수나 소수다.
// 차이는 -stat처럼 표에 찍히는 초 단위로 뺀다. 저널의 밀리초 시각은 양수라 1000으로 정수 나눗셈한 것이 찍히는 초와 같다.
// 어느 한쪽 시각이 빈 객체는 어느 비교에도 맞지 않는다.
func durationFilter(o Object, c, expr, op, value string) (filter, error) {
	if op == "=" || op == "!=" {
		return filter{}, fmt.Errorf("조건 %q: 계산 속성은 >=, <=, >, <로만 견줍니다", c)
	}
	n, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return filter{}, fmt.Errorf("조건 %q: 수 %q를 읽을 수 없습니다 (48이나 1.5 같은 수)", c, value)
	}
	later, earlier, size, err := span(o, expr)
	if err != nil {
		return filter{}, err
	}
	diff := "(NULLIF(" + later + ", 0) / 1000 - NULLIF(" + earlier + ", 0) / 1000) / " + strconv.FormatFloat(size.Seconds(), 'f', 1, 64)
	return filter{expr: diff + " " + op + " ?", args: []any{n}}, nil
}

// expand는 조건 목록의 "@이름"을 그 묶음의 조건들로 바꾼다. 묶음 안에는 다른 묶음이 없다.
func (o Object) expand(typ string, conditions []string) ([]string, error) {
	var out []string
	for _, c := range conditions {
		name, ok := strings.CutPrefix(c, "@")
		if !ok {
			out = append(out, c)
			continue
		}
		segment, known := o.Segments[name]
		if !known {
			return nil, fmt.Errorf("조건 %q: %s의 조건 묶음이 아닙니다 (%s)", c, typ, strings.Join(slices.Sorted(maps.Keys(o.Segments)), ", "))
		}
		out = append(out, segment...)
	}
	return out, nil
}

// conditionName은 조건에서 연산자 앞의 이름이다. 값에도 .이 들 수 있어 링크는 이 이름에서만 찾는다.
func conditionName(c string) string {
	if i := strings.IndexAny(c, "!=<>"); i >= 0 {
		return c[:i]
	}
	return c
}

// linkFilter는 종류 other에 건 조건들(앞에 "other."가 붙은 채)을, 그 조건에 모두 맞는 이어진 other 객체가 있는지 보는 식으로 바꾼다.
// 링크는 한 번만 건넌다. 식은 상관없는 부분 질의라 안쪽 이름은 안쪽 표를 가리킨다.
// 이어진 객체의 시각 조건은 이 종류의 시각이 아니므로 time을 두지 않는다. count가 0을 채울 구간을 바꾸지 않는다.
func (s Schema) linkFilter(typ, other string, conditions []string, now time.Time) (filter, error) {
	var found []Link
	var near []string
	for _, l := range s.Links {
		switch {
		case l.From == typ:
			near = append(near, l.To)
		case l.To == typ:
			near = append(near, l.From)
		default:
			continue
		}
		if l.From == other || l.To == other {
			found = append(found, l)
		}
	}
	slices.Sort(near)
	if len(found) != 1 {
		reason := "링크로 이어진 종류가 아닙니다"
		if len(found) > 1 {
			reason = "링크가 둘 이상이라 어느 것인지 모릅니다"
		}
		return filter{}, fmt.Errorf("조건 %q: %s는 %s와 %s (%s)", conditions[0], other, typ, reason, strings.Join(slices.Compact(near), ", "))
	}
	target := s.Objects[other]
	var where []string
	var args []any
	for _, c := range conditions {
		inner := strings.TrimPrefix(c, other+".")
		if strings.Contains(conditionName(inner), ".") {
			return filter{}, fmt.Errorf("조건 %q: 링크는 한 번만 건넙니다", c)
		}
		f, err := s.condition(other, inner, now)
		if err != nil {
			return filter{}, fmt.Errorf("조건 %q: %s의 %w", c, other, err)
		}
		where = append(where, f.expr)
		args = append(args, f.args...)
	}
	l, clause := found[0], strings.Join(where, " AND ")
	if l.From == typ {
		// 이 객체의 열이 가리키는 객체의 key다.
		return filter{expr: l.Column + " IN (SELECT " + target.Key + " FROM " + target.Table + " WHERE " + clause + ")", args: args}, nil
	}
	// 이어진 객체의 열이 이 객체의 key를 가리킨다.
	o := s.Objects[typ]
	return filter{expr: o.Key + " IN (SELECT " + l.Column + " FROM " + target.Table + " WHERE " + clause + ")", args: args}, nil
}

// derivedSQL은 종류 typ의 파생 속성 d를 그 객체마다 값 하나를 내는 상관 부분 질의로 바꾼다.
// 안쪽은 링크 열이 바깥 객체를 가리키는 행을 of 종류의 key로 묶어 객체로 만든 표다. 속성마다 MAX로 selectSQL과 같은 값이다.
// 그 표에는 property와 where가 읽는 속성만 둔다. where와 집계는 그 객체의 값에 건다. key 하나에 행이 여럿인 종류도 행 대신 객체를 모은다.
// 안쪽 표는 별칭 d로 읽는다. task와 run처럼 바깥과 안쪽이 같은 표여도 바깥 표 이름이 바깥 행을 가리킨다.
func (s Schema) derivedSQL(typ string, d Derived, now time.Time) (string, []any, error) {
	o, target := s.Objects[typ], s.Objects[d.Of]
	l, err := s.inward(typ, d.Of)
	if err != nil {
		return "", nil, err
	}
	read := []string{d.Property}
	for _, c := range d.Where {
		name := conditionName(c)
		if expr, ok := target.Durations[name]; ok {
			later, earlier, _, _ := span(target, expr) // 스키마 확인이 읽어 본 식
			read = append(read, later, earlier)
		}
		read = append(read, name)
	}
	cols := []string{"d." + target.Key + " AS " + target.Key}
	for _, p := range target.Properties {
		if slices.Contains(read, p) {
			cols = append(cols, "MAX(d."+p+") AS "+p)
		}
	}
	objects := "SELECT " + strings.Join(cols, ", ") + " FROM " + target.Table + " AS d WHERE d." + l.Column + " = " + o.Table + "." + o.Key + " GROUP BY d." + target.Key
	column := target.Key
	if d.Property != "" {
		column = d.Property
	}
	var where []string
	var args []any
	for _, c := range d.Where {
		f, err := s.condition(d.Of, c, now)
		if err != nil {
			return "", nil, err
		}
		where = append(where, f.expr)
		args = append(args, f.args...)
	}
	clause := ""
	if len(where) > 0 {
		clause = " WHERE " + strings.Join(where, " AND ")
	}
	return "(SELECT " + fmt.Sprintf(aggregates[d.Agg], column) + " FROM (" + objects + ")" + clause + ")", args, nil
}

// List는 그 종류의 객체를 돌려준다. conditions는 "속성=값"이나 "속성>=값" 같은 비교이고, 모두 맞는 것만 고른다.
func (st *Store) List(typ string, conditions ...string) ([]Instance, error) {
	o, err := st.object(typ)
	if err != nil {
		return nil, err
	}
	items, _, err := st.list(typ, o, conditions, nil)
	return items, err
}

// list는 conditions에 맞는 객체와, 그 조건들을 읽은 것을 돌려준다. o는 종류 typ의 객체다.
// derived는 객체마다 계산해 Instance.Derived에 넣을 파생 속성의 이름이다. 조건의 파생 속성은 WHERE의 식이 따로 계산한다.
func (st *Store) list(typ string, o Object, conditions, derived []string) ([]Instance, []filter, error) {
	filters, err := st.schema.filters(typ, conditions, st.now)
	if err != nil {
		return nil, nil, err
	}
	// 식의 ?가 where의 ?보다 앞이다.
	var extra, where []string
	var args []any
	for _, name := range derived {
		d, _ := o.derived(name) // 부르는 쪽이 o의 파생 속성 이름만 넘긴다
		expr, dargs, err := st.schema.derivedSQL(typ, d, st.now)
		if err != nil {
			return nil, nil, err
		}
		extra = append(extra, expr)
		args = append(args, dargs...)
	}
	for _, f := range filters {
		where = append(where, f.expr)
		args = append(args, f.args...)
	}
	clause := ""
	if len(where) > 0 {
		clause = " WHERE " + strings.Join(where, " AND ")
	}
	items, err := st.query(o, derived, extra, clause, args...)
	return items, filters, err
}

// Tally는 열마다의 값 하나씩과, 그 값들을 가진 객체의 수다.
// Measures는 Measure로 셌을 때 그 객체들이 가진 요약할 값이다. 값이 빈 객체는 들지 않는다.
// Matches는 Ratio로 셌을 때 그 객체들 가운데 Ratio의 조건에도 맞는 수다.
type Tally struct {
	Values   []string
	Count    int
	Measures []float64
	Matches  int
}

// Summary는 Measures의 최소, 중앙값, 최대, 합이다. 값이 짝수 개면 중앙값은 가운데 둘의 평균이다.
// 넷 모두 소수 첫째 자리까지 반올림한다. 값이 없으면 ok가 거짓이다.
func (t Tally) Summary() (summary [4]float64, ok bool) {
	if len(t.Measures) == 0 {
		return summary, false
	}
	sorted := slices.Sorted(slices.Values(t.Measures))
	n := len(sorted)
	median := sorted[n/2]
	if n%2 == 0 {
		median = (sorted[n/2-1] + sorted[n/2]) / 2
	}
	total := 0.0
	for _, m := range sorted {
		total += m
	}
	summary = [4]float64{sorted[0], median, sorted[n-1], total}
	for i, v := range summary {
		// 0을 더해 -0을 0으로 찍는다.
		summary[i] = math.Round(v*10)/10 + 0
	}
	return summary, true
}

// periods는 시각 속성을 묶는 단위와, 묶음 하나의 길이인 달수와 날수다.
var periods = map[string]struct{ months, days int }{"day": {0, 1}, "week": {0, 7}, "month": {1, 0}}

// period는 t가 든 묶음의 첫날이다. 날은 그날, 주는 그 주의 월요일, 달은 그 달의 1일이다. 날짜는 표에 찍히는 것과 같은 이 기계의 시간대로 가른다.
// 달력의 날짜만 뜻하므로 UTC 0시로 돌려준다. 서머타임으로 하루의 길이가 달라도 날짜를 건너뛰거나 두 번 세지 않는다.
func period(t time.Time, unit string) time.Time {
	y, m, d := t.In(time.Local).Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	switch unit {
	case "week":
		return day.AddDate(0, 0, -sinceMonday(day))
	case "month":
		return day.AddDate(0, 0, 1-d)
	}
	return day
}

// Counted는 객체를 열들의 값별로 센 결과다.
type Counted struct {
	Columns []string // 명령에 적은 그대로의 열. "outcome", "started_at:week"
	tallies []Tally  // 값의 순서. 같은 값은 한 줄이다
	// 열 하나를 날, 주, 달로 묶었으면 unit이 그 단위, at이 그 열의 자리다.
	// from과 to는 수가 0이어도 줄을 내는 첫 묶음과 끝 묶음이다. 조건이 시작을 정하지 않았으면 from은 비어 있다.
	// first는 객체가 있는 가장 앞의 묶음이다.
	unit            string
	at              int
	from, to, first time.Time
}

// Count는 conditions에 맞는 객체를 columns의 값별로 센다. columns는 쉼표로 나눈 열들이고, 시각 속성 하나는 "started_at:week"처럼 날, 주, 달로 묶을 수 있다.
// List가 돌려주는 객체를 세므로 수의 합은 List의 길이와 같다.
func (st *Store) Count(typ, columns string, conditions ...string) (Counted, error) {
	return st.Measure(typ, columns, "", conditions...)
}

// Measure는 Count처럼 세면서 줄마다 그 객체들이 가진 stat의 값을 Tally.Measures에 모은다. stat이 비면 Count와 같다.
// stat은 숫자 속성 하나("attempts")이거나 두 시각 속성의 차이와 단위("settled_at-ended_at:h")다.
func (st *Store) Measure(typ, columns, stat string, conditions ...string) (Counted, error) {
	return st.tally(typ, columns, stat, "", conditions)
}

// Ratio는 Count처럼 세면서 줄마다 그 객체들 가운데 조건 match에도 맞는 수를 Tally.Matches에 센다.
// match는 조건 하나다. 조건 묶음(@이름)과 링크 조건도 된다. match의 시각 조건은 0을 채울 구간을 바꾸지 않는다.
func (st *Store) Ratio(typ, columns, match string, conditions ...string) (Counted, error) {
	return st.tally(typ, columns, "", match, conditions)
}

// tally는 Measure와 Ratio가 함께 쓰는 세기다. stat과 match는 비어 있을 수 있다.
func (st *Store) tally(typ, columns, stat, match string, conditions []string) (Counted, error) {
	o, err := st.object(typ)
	if err != nil {
		return Counted{}, err
	}
	var read func(Instance) (float64, bool, error)
	if stat != "" {
		if read, err = measure(o, stat); err != nil {
			return Counted{}, err
		}
	}
	c := Counted{Columns: strings.Split(columns, ",")}
	names := make([]string, len(c.Columns))
	for i, column := range c.Columns {
		name, unit, grouped := strings.Cut(column, ":")
		if !slices.Contains(o.fields(), name) {
			return Counted{}, fmt.Errorf("%s에 열 %q가 없습니다 (%s)", typ, name, strings.Join(o.fields(), ", "))
		}
		names[i] = name
		if !grouped {
			continue
		}
		if _, known := periods[unit]; !known || !slices.Contains(o.Times, name) {
			return Counted{}, fmt.Errorf("열 %q를 읽을 수 없습니다 (시각 속성(%s) 뒤에 :day, :week, :month)", column, strings.Join(o.Times, ", "))
		}
		if c.unit != "" {
			return Counted{}, fmt.Errorf("날, 주, 달로 묶는 열은 하나만 적습니다 (%s, %s)", c.Columns[c.at], column)
		}
		c.unit, c.at, c.to = unit, i, period(st.now, unit)
	}
	// 열과 -stat에 쓴 파생 속성만 계산한다.
	var derived []string
	for _, d := range o.Derived {
		if slices.Contains(names, d.Name) || d.Name == stat {
			derived = append(derived, d.Name)
		}
	}
	items, filters, err := st.list(typ, o, conditions, derived)
	if err != nil {
		return Counted{}, err
	}
	var matched map[string]bool
	if match != "" {
		both, _, err := st.list(typ, o, slices.Concat(conditions, []string{match}), nil)
		if err != nil {
			return Counted{}, err
		}
		matched = make(map[string]bool, len(both))
		for _, in := range both {
			matched[in.Key] = true
		}
	}
	// 묶은 속성에 건 시각 조건이 0을 채울 구간을 정한다. 끝을 정한 조건이 없으면 지금까지다.
	for _, f := range filters {
		if c.unit == "" || f.time != names[c.at] {
			continue
		}
		edge := time.UnixMilli(f.args[0].(int64))
		if f.after {
			if p := period(edge, c.unit); p.After(c.from) {
				c.from = p
			}
		} else if p := period(edge.Add(-time.Millisecond), c.unit); p.Before(c.to) {
			c.to = p
		}
	}
	for _, in := range items {
		values := make([]string, len(names))
		for i, name := range names {
			values[i] = in.value(o, name)
			if c.unit == "" || i != c.at || values[i] == "" {
				continue
			}
			// 속성 값은 표에 찍히는 글자다. 가리키는 때로 되돌려 묶는다.
			at, err := time.Parse(time.RFC3339, values[i])
			if err != nil {
				return Counted{}, fmt.Errorf("%s %s의 %s: %w", typ, in.Key, name, err)
			}
			p := period(at, c.unit)
			if c.first.IsZero() || p.Before(c.first) {
				c.first = p
			}
			values[i] = p.Format(time.DateOnly)
		}
		t := Tally{Values: values, Count: 1}
		if matched[in.Key] {
			t.Matches = 1
		}
		if read != nil {
			m, ok, err := read(in)
			if err != nil {
				return Counted{}, fmt.Errorf("%s %s의 %s: %w", typ, in.Key, stat, err)
			}
			if ok {
				t.Measures = []float64{m}
			}
		}
		c.tallies = append(c.tallies, t)
	}
	c.tallies = merge(c.tallies)
	return c, nil
}

// durations는 두 시각의 차이를 재는 단위다. d는 24시간이다. 기다린 길이는 흐른 시간이라 서머타임이 바뀐 날도 24시간으로 센다.
var durations = map[string]time.Duration{"s": time.Second, "m": time.Minute, "h": time.Hour, "d": 24 * time.Hour}

// span은 "<시각 속성>-<시각 속성>:<단위>"를 앞 시각, 뒤 시각, 단위의 길이로 나눈다. -stat과 스키마의 durations가 쓴다.
func span(o Object, expr string) (later, earlier string, size time.Duration, err error) {
	names, unit, _ := strings.Cut(expr, ":")
	later, earlier, between := strings.Cut(names, "-")
	if !between || !slices.Contains(o.Times, later) || !slices.Contains(o.Times, earlier) {
		return "", "", 0, fmt.Errorf("%q를 읽을 수 없습니다 (시각 속성(%s) 둘을 -로 잇고 뒤에 :s, :m, :h, :d)", expr, strings.Join(o.Times, ", "))
	}
	size, known := durations[unit]
	if !known {
		return "", "", 0, fmt.Errorf("%q: 단위를 :s, :m, :h, :d 가운데 하나로 적습니다", expr)
	}
	return later, earlier, size, nil
}

// measure는 -stat의 값을 객체에서 요약할 수를 읽는 함수로 바꾼다. 읽는 함수는 값이 빈 객체에 ok 거짓을 돌려준다.
func measure(o Object, stat string) (func(Instance) (float64, bool, error), error) {
	if slices.Contains(o.numeric(), stat) {
		// 숫자 속성은 check가 정수 열임을 확인한 열이다.
		return func(in Instance) (float64, bool, error) {
			v := in.value(o, stat)
			if v == "" {
				return 0, false, nil
			}
			m, err := strconv.ParseFloat(v, 64)
			return m, err == nil, err
		}, nil
	}
	if expr, ok := o.Durations[stat]; ok {
		stat = expr
	}
	if !strings.ContainsAny(stat, "-:") {
		return nil, fmt.Errorf("-stat은 숫자 속성(%s)에만 씁니다. 두 시각의 차이는 settled_at-ended_at:h처럼 적습니다", strings.Join(o.Numbers, ", "))
	}
	later, earlier, size, err := span(o, stat)
	if err != nil {
		return nil, fmt.Errorf("-stat %w", err)
	}
	// 속성 값은 표에 찍히는 초 단위의 글자다. 가리키는 때로 되돌려 뺀다. 어느 한쪽이 빈 객체는 요약에서 빠진다.
	return func(in Instance) (float64, bool, error) {
		a, b := in.value(o, later), in.value(o, earlier)
		if a == "" || b == "" {
			return 0, false, nil
		}
		from, err := time.Parse(time.RFC3339, b)
		if err != nil {
			return 0, false, err
		}
		to, err := time.Parse(time.RFC3339, a)
		if err != nil {
			return 0, false, err
		}
		return float64(to.Sub(from)) / float64(size), true, nil
	}, nil
}

// merge는 줄을 값의 순서로 늘어놓고 값이 같은 줄의 수를 더해 한 줄로 만든다.
func merge(rows []Tally) []Tally {
	slices.SortFunc(rows, func(a, b Tally) int { return slices.Compare(a.Values, b.Values) })
	out := rows[:0]
	for _, r := range rows {
		if n := len(out); n > 0 && slices.Equal(out[n-1].Values, r.Values) {
			out[n-1].Count += r.Count
			out[n-1].Matches += r.Matches
			// 새 배열로 이어 붙인다. 다른 Tally와 배열을 나눠 쓰지 않는다.
			out[n-1].Measures = slices.Concat(out[n-1].Measures, r.Measures)
			continue
		}
		out = append(out, r)
	}
	return out
}

// Add는 다른 저널에서 같은 명령으로 센 결과를 더한다.
func (c *Counted) Add(other Counted) {
	other.tallies = merge(append(c.tallies, other.tallies...))
	if other.first.IsZero() || (!c.first.IsZero() && c.first.Before(other.first)) {
		other.first = c.first
	}
	*c = other
}

// Tallies는 찍을 순서의 줄이다. 많은 값부터, 수가 같으면 값의 순서다.
// 날, 주, 달로 묶었으면 값의 순서 그대로이고, 구간 안에서 객체가 없는 묶음도 수 0으로 낸다.
func (c Counted) Tallies() []Tally {
	out := slices.Clone(c.tallies)
	if c.unit == "" {
		slices.SortStableFunc(out, func(a, b Tally) int { return cmp.Compare(b.Count, a.Count) })
		return out
	}
	// 조건이 시작을 정하지 않았으면 객체가 있는 첫 묶음부터 채운다.
	from := c.from
	if from.IsZero() {
		from = c.first
	}
	if from.IsZero() {
		return out
	}
	// 0인 줄은 결과에 나온 다른 열의 값들마다 낸다. 시각이 빈 객체는 어느 묶음에도 들지 않는다.
	var others []Tally
	for _, t := range c.tallies {
		if t.Values[c.at] != "" {
			rest := slices.Clone(t.Values)
			rest[c.at] = ""
			others = append(others, Tally{Values: rest})
		}
	}
	others = merge(others)
	if len(c.Columns) == 1 {
		// 다른 열이 없으면 객체가 하나도 없어도 묶음마다 한 줄이다.
		others = []Tally{{Values: []string{""}}}
	}
	for p, step := from, periods[c.unit]; !p.After(c.to); p = p.AddDate(0, step.months, step.days) {
		for _, t := range others {
			values := slices.Clone(t.Values)
			values[c.at] = p.Format(time.DateOnly)
			out = append(out, Tally{Values: values})
		}
	}
	return merge(out)
}

// Deltas는 Tallies가 돌려준 줄(rows)마다 앞 묶음의 수를 뺀 값을 같은 자리에 돌려준다.
// 앞 묶음은 묶은 열 밖의 값이 같고 묶음이 하나 앞인 줄이다. 그런 줄들은 rows에서 날짜 순서로 나온다.
// 구간의 첫 묶음과 묶은 칸이 빈 줄은 빈 글자다. 날, 주, 달로 묶지 않았으면 모두 빈 글자다.
func (c Counted) Deltas(rows []Tally) []string {
	out := make([]string, len(rows))
	if c.unit == "" {
		return out
	}
	prev := map[string]int{}
	for i, t := range rows {
		if t.Values[c.at] == "" {
			continue
		}
		rest := slices.Clone(t.Values)
		rest[c.at] = ""
		key := strings.Join(rest, "\x00")
		if n, seen := prev[key]; seen {
			out[i] = strconv.Itoa(t.Count - n)
		}
		prev[key] = t.Count
	}
	return out
}

// spreadCounts는 마지막 값을 뺀 나머지 값이 같은 줄들을 한 줄로 모으고, 줄마다 heads의 값별 수를 늘어놓는다.
// 짝이 없는 칸은 0이다. heads에는 tallies의 마지막 값이 모두 들어 있어야 한다. 줄은 나머지 값의 순서다.
func spreadCounts(tallies []Tally, heads []string) (rests [][]string, counts [][]int) {
	rest := func(t Tally) []string { return t.Values[:len(t.Values)-1] }
	sorted := slices.Clone(tallies)
	slices.SortStableFunc(sorted, func(a, b Tally) int { return slices.Compare(rest(a), rest(b)) })
	for i, t := range sorted {
		if i == 0 || !slices.Equal(rest(sorted[i-1]), rest(t)) {
			rests = append(rests, rest(t))
			counts = append(counts, make([]int, len(heads)))
		}
		counts[len(counts)-1][slices.Index(heads, t.Values[len(t.Values)-1])] = t.Count
	}
	return rests, counts
}

// spread는 spreadCounts의 줄마다 나머지 값 뒤에 수를 칸으로 늘어놓는다.
func spread(tallies []Tally, heads []string) [][]string {
	rests, counts := spreadCounts(tallies, heads)
	lines := make([][]string, len(rests))
	for i, rest := range rests {
		lines[i] = slices.Clone(rest)
		for _, n := range counts[i] {
			lines[i] = append(lines[i], strconv.Itoa(n))
		}
	}
	return lines
}

// shares는 spreadCounts의 줄마다 나머지 값 뒤에 그 줄의 합을, 그 뒤에 칸마다 합에 대한 백분율을 정수로 반올림해 늘어놓는다.
// 합이 0인 줄의 백분율 칸은 빈 칸이다. 반올림 때문에 한 줄의 백분율을 더해도 100이 아닐 수 있다.
func shares(tallies []Tally, heads []string) [][]string {
	rests, counts := spreadCounts(tallies, heads)
	lines := make([][]string, len(rests))
	for i, rest := range rests {
		total := 0
		for _, n := range counts[i] {
			total += n
		}
		lines[i] = append(slices.Clone(rest), strconv.Itoa(total))
		for _, n := range counts[i] {
			cell := ""
			if total > 0 {
				cell = strconv.Itoa(int(math.Round(100*float64(n)/float64(total)))) + "%"
			}
			lines[i] = append(lines[i], cell)
		}
	}
	return lines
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
	found, err := st.query(o, nil, nil, " WHERE "+o.Key+" = ?", key)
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
			pointing, err := st.query(from, nil, nil, " WHERE "+l.Column+" = ?", key)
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
