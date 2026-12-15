package main

import (
	"database/sql"
	"fmt"
	"os"
	"slices"
	"testing"
)

// factoryDDL은 software-factory가 실제로 만든 저널의 표 정의다. 만든 커밋과 방법은 파일 머리 주석에 있다.
func factoryDDL(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/factory-journal.sql")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// tableColumns는 저널 파일 path의 표마다 열 이름과 선언 형("이름 형")을 표의 순서대로 돌려준다.
func tableColumns(t *testing.T, path string) map[string][]string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.Query(`SELECT m.name, p.name, p.type FROM sqlite_master m, pragma_table_info(m.name) p WHERE m.type = 'table' ORDER BY m.name, p.cid`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]string{}
	for rows.Next() {
		var table, column, decl string
		if err := rows.Scan(&table, &column, &decl); err != nil {
			t.Fatal(err)
		}
		out[table] = append(out[table], column+" "+decl)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// 팩토리가 만든 표 정의 위에서 check가 통과하고, schema.yaml의 객체마다 key와 속성이 그 표의 열에 있다.
func TestFactoryJournalMatchesSchema(t *testing.T) {
	path := newJournal(t, factoryDDL(t))
	schema, err := LoadSchema("schema.yaml")
	if err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(path, schema, testNow)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if err := store.Check(); err != nil {
		t.Errorf("check: %v", err)
	}

	tables := tableColumns(t, path)
	for _, typ := range schema.Types() {
		o := schema.Objects[typ]
		var names []string
		for _, c := range tables[o.Table] {
			var name string
			_, _ = fmt.Sscan(c, &name)
			names = append(names, name)
		}
		for _, c := range o.Columns() {
			if !slices.Contains(names, c) {
				t.Errorf("객체 %s의 %s: 팩토리 저널의 표 %s에 없습니다", typ, c, o.Table)
			}
		}
	}
}

// 테스트가 손으로 옮긴 표 정의(journalDDL)는 팩토리가 만든 표 정의와 표마다 열 이름과 선언 형이 같다.
func TestFactoryJournalMatchesTestDDL(t *testing.T) {
	want := tableColumns(t, newJournal(t, factoryDDL(t)))
	got := tableColumns(t, newJournal(t, journalDDL))
	for table, columns := range want {
		if !slices.Equal(got[table], columns) {
			t.Errorf("표 %s: journalDDL = %v, 팩토리 = %v", table, got[table], columns)
		}
	}
	for table := range got {
		if _, ok := want[table]; !ok {
			t.Errorf("표 %s: journalDDL에만 있습니다", table)
		}
	}
}
