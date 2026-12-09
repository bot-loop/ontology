package main

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Store는 스키마대로 저장소를 읽는다. 쓰지 않는다.
type Store struct {
	db     *sql.DB
	schema Schema
}

// OpenStore는 SQLite 파일을 읽기 전용으로 연다.
func OpenStore(path string, s Schema) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?mode=ro")
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		return nil, errors.Join(fmt.Errorf("%s: %w", path, err), db.Close())
	}
	return &Store{db: db, schema: s}, nil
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
		if isTime {
			return time.UnixMilli(x).Format(time.RFC3339)
		}
		return fmt.Sprint(x)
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

// Check는 스키마에 적힌 표와 열이 저장소에 실제로 있는지 본다.
func (st *Store) Check() error {
	var problems []error
	for _, typ := range st.schema.Types() {
		if _, err := st.query(st.schema.Objects[typ], " WHERE 0"); err != nil {
			problems = append(problems, fmt.Errorf("객체 %s: %w", typ, err))
		}
	}
	return errors.Join(problems...)
}

// List는 그 종류의 객체를 돌려준다. conditions는 "속성=값"이고, 모두 맞는 것만 고른다.
func (st *Store) List(typ string, conditions ...string) ([]Instance, error) {
	o, err := st.object(typ)
	if err != nil {
		return nil, err
	}
	var where []string
	var args []any
	for _, c := range conditions {
		name, value, ok := strings.Cut(c, "=")
		if !ok || !slices.Contains(o.Columns(), name) {
			return nil, fmt.Errorf("조건 %q를 읽을 수 없습니다 (%s=값)", c, strings.Join(o.Columns(), ", "))
		}
		where = append(where, "CAST("+name+" AS TEXT) = ?")
		args = append(args, value)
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
// 많은 값부터, 수가 같으면 값의 순서로 돌려준다.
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
	out := make([]Tally, 0, len(counts))
	for v, n := range counts {
		out = append(out, Tally{Value: v, Count: n})
	}
	slices.SortFunc(out, func(a, b Tally) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Value, b.Value))
	})
	return out, nil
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
