package main

import (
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
		if !ok || (name != o.Key && !slices.Contains(o.Properties, name)) {
			return nil, fmt.Errorf("조건 %q를 읽을 수 없습니다 (%s=값)", c, strings.Join(append([]string{o.Key}, o.Properties...), ", "))
		}
		where = append(where, "CAST("+name+" AS TEXT) = ?")
		args = append(args, value)
	}
	if len(where) == 0 {
		return st.query(o, "")
	}
	return st.query(o, " WHERE "+strings.Join(where, " AND "), args...)
}

// Related는 객체에서 링크 하나를 따라간 결과다. Out이면 이 객체가 가리키는 쪽이고, 아니면 이 객체를 가리키는 쪽이다.
type Related struct {
	Link string
	Out  bool
	Type string
	Keys []string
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
			target := key
			if i := slices.Index(o.Properties, l.Column); i >= 0 {
				target = found[0].Values[i]
			}
			related = append(related, Related{Link: l.Name, Out: true, Type: l.To, Keys: []string{target}})
		}
		if l.To == typ {
			from := st.schema.Objects[l.From]
			pointing, err := st.query(from, " WHERE "+l.Column+" = ?", key)
			if err != nil {
				return Instance{}, nil, err
			}
			r := Related{Link: l.Name, Type: l.From}
			for _, p := range pointing {
				r.Keys = append(r.Keys, p.Key)
			}
			related = append(related, r)
		}
	}
	return found[0], related, nil
}
