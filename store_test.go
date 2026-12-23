package main

import (
	"bytes"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// software-factory의 internal/journal/journal.go에 있는 표 정의와 같아야 한다.
const journalDDL = `
CREATE TABLE runs (id INTEGER PRIMARY KEY, task_id TEXT NOT NULL, title TEXT NOT NULL, started_at INTEGER NOT NULL,
	ended_at INTEGER, outcome TEXT NOT NULL DEFAULT '', attempts INTEGER NOT NULL DEFAULT 0, url TEXT NOT NULL DEFAULT '', detail TEXT NOT NULL DEFAULT '',
	bug INTEGER NOT NULL DEFAULT 0, settled TEXT NOT NULL DEFAULT '', reminded_at INTEGER NOT NULL DEFAULT 0,
	settled_at INTEGER NOT NULL DEFAULT 0, cost_micros INTEGER NOT NULL DEFAULT 0, pushed_sha TEXT NOT NULL DEFAULT '',
	merged_head TEXT NOT NULL DEFAULT '', cause TEXT NOT NULL DEFAULT '', base_sha TEXT NOT NULL DEFAULT '',
	ci_sha TEXT NOT NULL DEFAULT '', merge_sha TEXT NOT NULL DEFAULT '', reverted_at INTEGER NOT NULL DEFAULT 0,
	merged_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE steps (id INTEGER PRIMARY KEY, run_id INTEGER NOT NULL REFERENCES runs(id), attempt INTEGER NOT NULL, name TEXT NOT NULL,
	ok INTEGER NOT NULL, detail TEXT NOT NULL, started_at INTEGER NOT NULL, ended_at INTEGER NOT NULL,
	cost_micros INTEGER NOT NULL DEFAULT 0, turns INTEGER NOT NULL DEFAULT 0, model TEXT NOT NULL DEFAULT '',
	prompt_sha TEXT NOT NULL DEFAULT '');
CREATE TABLE checks (name TEXT PRIMARY KEY, task_id TEXT NOT NULL, created_at INTEGER NOT NULL);
CREATE TABLE context_pages (id INTEGER PRIMARY KEY, run_id INTEGER NOT NULL REFERENCES runs(id), page TEXT NOT NULL,
	dropped INTEGER NOT NULL DEFAULT 0, started_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE shadow_merges (run_id INTEGER PRIMARY KEY REFERENCES runs(id), risk TEXT NOT NULL, would_merge INTEGER NOT NULL,
	reason TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL);
INSERT INTO checks (name, task_id, created_at) VALUES ('테스트', 'T-2', 6000);
INSERT INTO runs (id, task_id, title, started_at, ended_at, outcome, attempts, url) VALUES
	(1, 'T-1', 'hello 추가', 1000, 2000, 'escalated', 3, ''),
	(2, 'T-1', 'hello 추가', 3000, 4000, 'published', 1, 'https://example.test/pull/1'),
	(3, 'T-2', '다른 일감', 5000, NULL, '', 0, '');
INSERT INTO steps (id, run_id, attempt, name, ok, detail, started_at, ended_at) VALUES
	(1, 2, 1, 'agent', 1, '', 3000, 3100),
	(2, 2, 1, 'verify', 1, '', 3100, 3200),
	(3, 3, 1, 'agent', 0, '실패', 5000, 5100);
`

// testNow는 테스트가 지금으로 삼는 때다. 상대 시각("7d")은 여기서부터 센다.
var testNow = time.Date(2026, 12, 9, 15, 30, 0, 0, time.Local)

func newJournal(t *testing.T, ddl string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "저널 파일.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func open(t *testing.T, ddl string) *Store {
	t.Helper()
	schema, err := LoadSchema("schema.yaml")
	if err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(newJournal(t, ddl), schema, testNow)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestSchemaMatchesJournal(t *testing.T) {
	if err := open(t, journalDDL).Check(); err != nil {
		t.Fatal(err)
	}
}

func TestCheckReportsMissingColumn(t *testing.T) {
	store := open(t, journalDDL+"ALTER TABLE runs DROP COLUMN outcome;")
	err := store.Check()
	if err == nil || !strings.Contains(err.Error(), "객체 run") || strings.Contains(err.Error(), "객체 step") {
		t.Fatalf("오류 = %v", err)
	}
}

// software-factory가 reminded_at을 더하기 전에 만든 저널이면 run만 어긋난다.
func TestCheckReportsJournalWithoutRemindedAt(t *testing.T) {
	store := open(t, journalDDL+"ALTER TABLE runs DROP COLUMN reminded_at;")
	err := store.Check()
	if err == nil || !strings.Contains(err.Error(), "객체 run") || !strings.Contains(err.Error(), "reminded_at") ||
		strings.Contains(err.Error(), "객체 task") || strings.Contains(err.Error(), "객체 step") {
		t.Fatalf("오류 = %v", err)
	}
}

// 스키마가 숫자 속성이라고 적은 열이 저널에서 글자 열이면 check가 알린다.
func TestCheckReportsNumberDeclaredAsText(t *testing.T) {
	store := open(t, strings.Replace(journalDDL, "attempts INTEGER", "attempts TEXT", 1))
	err := store.Check()
	if err == nil || !strings.Contains(err.Error(), "객체 run: numbers의 attempts") || strings.Contains(err.Error(), "객체 step") {
		t.Fatalf("오류 = %v", err)
	}
}

// 스키마가 시각 속성이라고 적은 열이 저널에서 글자 열이면 check가 알린다. 시각 조건이 오류 없이 틀린 답을 내는 스키마다.
func TestCheckReportsTimeDeclaredAsText(t *testing.T) {
	store := open(t, strings.Replace(journalDDL, "started_at INTEGER NOT NULL,\n", "started_at TEXT NOT NULL,\n", 1))
	err := store.Check()
	if err == nil || !strings.Contains(err.Error(), `객체 run: times의 started_at는 저널에서 "TEXT" 열입니다`) ||
		strings.Contains(err.Error(), "객체 step") || strings.Contains(err.Error(), "numbers") {
		t.Fatalf("오류 = %v", err)
	}
}

func TestRemindedAtIsEmptyUntilReminded(t *testing.T) {
	store := open(t, journalDDL+"UPDATE runs SET reminded_at = 4500 WHERE id = 2;")
	o := store.schema.Objects["run"]

	runs, err := store.List("run")
	if err != nil || len(runs) != 3 || runs[0].value(o, "reminded_at") != "" ||
		runs[1].value(o, "reminded_at") != time.UnixMilli(4500).Format(time.RFC3339) {
		t.Fatalf("실행 = %+v, 오류 = %v", runs, err)
	}
	// 알린 적 없는 실행은 저널에 0으로 적혀 있지만 어느 쪽으로 견줘도 맞지 않는다.
	for _, c := range []string{"reminded_at<1970-01-02T00:00:00Z", "reminded_at>=1970-01-01T00:00:04Z", "reminded_at<=1970-01-01T00:00:04Z"} {
		got, err := store.List("run", c)
		if err != nil || !slices.Equal(keys(got), []string{"2"}) {
			t.Errorf("list run %s = %v, 오류 = %v", c, keys(got), err)
		}
	}
	never, err := store.List("run", "reminded_at=0")
	if err != nil || !slices.Equal(keys(never), []string{"1", "3"}) {
		t.Errorf("알린 적 없는 실행 = %v, 오류 = %v", keys(never), err)
	}
}

func TestListGroupsRowsIntoOneTask(t *testing.T) {
	tasks, err := open(t, journalDDL).List("task")
	if err != nil || len(tasks) != 2 || tasks[0].Key != "T-1" || tasks[0].Values[0] != "hello 추가" {
		t.Fatalf("일감 = %+v, 오류 = %v", tasks, err)
	}
}

func TestShowFollowsLinksBothWays(t *testing.T) {
	store := open(t, journalDDL)

	run, related, err := store.Show("run", "2")
	if err != nil || run.Values[1] != "published" {
		t.Fatalf("실행 = %+v, 오류 = %v", run, err)
	}
	want := []Related{
		{Link: "task", Out: true, Type: "task", Keys: []string{"T-1"}},
		{Link: "run", Type: "step", Keys: []string{"1", "2"}},
		{Link: "run", Type: "context"},
		{Link: "run", Type: "shadow_merge"},
	}
	if !slices.EqualFunc(related, want, same) {
		t.Errorf("이어진 것 = %+v", related)
	}

	_, related, err = store.Show("task", "T-1")
	if err != nil || len(related) != 2 || !same(related[0], Related{Link: "task", Type: "check"}) ||
		!same(related[1], Related{Link: "task", Type: "run", Keys: []string{"1", "2"}}) {
		t.Errorf("일감에서 이어진 것 = %+v, 오류 = %v", related, err)
	}
	if _, _, err := store.Show("task", "없음"); err == nil {
		t.Error("없는 객체인데 오류가 없음")
	}
}

func same(a, b Related) bool {
	return a.Link == b.Link && a.Out == b.Out && a.Type == b.Type && slices.Equal(a.Keys, b.Keys)
}

func TestTimesAreFormattedAndNullIsEmpty(t *testing.T) {
	run, _, err := open(t, journalDDL).Show("run", "3")
	if err != nil {
		t.Fatal(err)
	}
	n := len(run.Values) // 시각 둘은 속성 목록의 끝에 있다
	started, ended := run.Values[n-2], run.Values[n-1]
	if millis(t, started) != 5000 || ended != "" {
		t.Errorf("시작 = %q, 끝 = %q", started, ended)
	}
}

// millis는 표와 -json에 찍힌 시각이 가리키는 때를 저널의 값(밀리초)으로 돌려준다.
// 찍히는 글자는 기계의 시간대마다 달라서 가리키는 때로 견준다.
func millis(t *testing.T, printed string) int64 {
	t.Helper()
	at, err := time.Parse(time.RFC3339, printed)
	if err != nil {
		t.Fatalf("찍힌 시각 %q: %v", printed, err)
	}
	return at.UnixMilli()
}

func TestStoreIsReadOnly(t *testing.T) {
	store := open(t, journalDDL)
	if _, err := store.db.Exec("DELETE FROM steps"); err == nil {
		t.Error("읽기 전용으로 열었는데 지워짐")
	}
}

func TestLoadSchemaRejectsBadNames(t *testing.T) {
	for name, text := range map[string]string{
		"SQL이 섞인 표 이름": "objects:\n  a: {table: \"runs; DROP TABLE runs\", key: id}\n",
		"없는 객체로 가는 링크": "objects:\n  a: {table: runs, key: id}\nlinks:\n  - {name: x, from: a, column: id, to: b}\n",
		"속성에 없는 링크 열":  "objects:\n  a: {table: runs, key: id}\nlinks:\n  - {name: x, from: a, column: other, to: a}\n",
		"속성에 없는 시각 이름": "objects:\n  a: {table: runs, key: id, times: [started_at]}\n",
		"속성에 없는 숫자 이름": "objects:\n  a: {table: runs, key: id, numbers: [attempts]}\n",
		"시각이면서 숫자":     "objects:\n  a: {table: runs, key: id, properties: [started_at], times: [started_at], numbers: [started_at]}\n",
		"모르는 항목":       "objects:\n  a: {table: runs, key: id, extra: 1}\n",
		"객체가 하나도 없음":   "links: []\n",
	} {
		path := filepath.Join(t.TempDir(), "schema.yaml")
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadSchema(path); err == nil {
			t.Errorf("%s: 오류가 없음", name)
		}
	}
}

func TestListFiltersByConditions(t *testing.T) {
	store := open(t, journalDDL)

	runs, err := store.List("run", "task_id=T-1", "outcome=published")
	if err != nil || len(runs) != 1 || runs[0].Key != "2" {
		t.Fatalf("실행 = %+v, 오류 = %v", runs, err)
	}
	failed, err := store.List("step", "ok=0")
	if err != nil || len(failed) != 1 || failed[0].Key != "3" {
		t.Fatalf("실패한 단계 = %+v, 오류 = %v", failed, err)
	}
	for _, bad := range []string{"outcome", "nope=1", "1=1; DROP TABLE runs"} {
		if _, err := store.List("run", bad); err == nil {
			t.Errorf("조건 %q인데 오류가 없음", bad)
		}
	}
}

// 속성!=값은 속성=값이 고르지 않는 객체를 빠짐없이 고른다. 값이 NULL인 객체도 든다.
func TestListFiltersByNotEqual(t *testing.T) {
	store := open(t, journalDDL)

	for _, c := range []struct {
		condition string
		want      []string
	}{
		{"outcome!=escalated", []string{"2", "3"}},
		{"outcome!=", []string{"1", "2"}},
		{"ended_at!=4000", []string{"1", "3"}}, // 끝이 NULL인 실행 3도 든다
		{"attempts!=3", []string{"2", "3"}},
		{"task_id!=T-1", []string{"3"}},
	} {
		got, err := store.List("run", c.condition)
		if err != nil || !slices.Equal(keys(got), c.want) {
			t.Errorf("list run %s = %v, 오류 = %v", c.condition, keys(got), err)
		}
		// =와 !=로 고른 것을 합치면 모든 실행이고 겹치지 않는다.
		same, err := store.List("run", strings.Replace(c.condition, "!=", "=", 1))
		if err != nil || len(same)+len(got) != 3 || slices.ContainsFunc(same, func(in Instance) bool { return slices.Contains(keys(got), in.Key) }) {
			t.Errorf("%s의 = 쪽 = %v, 오류 = %v", c.condition, keys(same), err)
		}
	}
	both, err := store.List("run", "task_id=T-1", "outcome!=published")
	if err != nil || !slices.Equal(keys(both), []string{"1"}) {
		t.Errorf("list run task_id=T-1 outcome!=published = %v, 오류 = %v", keys(both), err)
	}

	steps := newJournal(t, journalDDL)
	root := newProjects(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-d", steps, "-wide", "count", "step", "name,ok", "name!=verify"}, "name\t0\t1\nagent\t1\t1\n"},
		{[]string{"-d", steps, "count", "step", "name", "ok!=1"}, "name\tcount\nagent\t1\n"},
		{[]string{"-C", root, "count", "run", "outcome", "outcome!=escalated"}, "project\toutcome\tcount\nalpha\t\t1\nalpha\tpublished\t1\nbeta\t\t1\nbeta\tpublished\t1\n"},
		{[]string{"-C", root, "-sum", "count", "run", "outcome", "outcome!="}, "outcome\tcount\nescalated\t2\npublished\t2\n"},
	} {
		if got := table(t, c.args...); got != c.want {
			t.Errorf("%v = %q", c.args, got)
		}
	}
	var counted []tallyJSON
	runJSON(t, &counted, "-C", root, "count", "run", "outcome", "outcome!=published")
	if want := []tallyJSON{{"alpha", "", 1}, {"alpha", "escalated", 1}, {"beta", "", 1}, {"beta", "escalated", 1}}; !slices.Equal(counted, want) {
		t.Errorf("-json count = %+v", counted)
	}

	for _, bad := range []string{"nope!=1", "!=x", "outcome!x", "outcome!"} {
		_, err := store.List("run", bad)
		if err == nil || !strings.Contains(err.Error(), "읽을 수 없습니다") || !strings.Contains(err.Error(), ">=, <=, !=, =, >, <") {
			t.Errorf("조건 %q의 오류 = %v", bad, err)
		}
	}
}

func keys(items []Instance) []string {
	var out []string
	for _, in := range items {
		out = append(out, in.Key)
	}
	return out
}

func TestListComparesTimes(t *testing.T) {
	store := open(t, journalDDL)

	for _, c := range []struct {
		typ        string
		conditions []string
		want       []string
	}{
		// 실행은 1000, 3000, 5000ms에 시작했다.
		{"run", []string{"started_at>=1970-01-01T00:00:03Z"}, []string{"2", "3"}},
		{"run", []string{"started_at>1970-01-01T00:00:03Z"}, []string{"3"}},
		{"run", []string{"started_at<1970-01-01T00:00:03Z"}, []string{"1"}},
		{"run", []string{"started_at<=1970-01-01T00:00:03Z"}, []string{"1", "2"}},
		{"run", []string{"started_at>=1970-01-01T09:00:03+09:00", "started_at<=1970-01-01T09:00:03+09:00"}, []string{"2"}},
		// 단계 2는 3100ms에 시작했다. 초까지 적은 값은 그 1초를 통째로 가리킨다.
		{"step", []string{"started_at<=1970-01-01T00:00:03Z"}, []string{"1", "2"}},
		{"step", []string{"started_at>1970-01-01T00:00:03Z"}, []string{"3"}},
		// 끝나지 않은 실행 3은 ended_at이 비어 어느 쪽 비교에도 맞지 않는다.
		{"run", []string{"ended_at>=1970-01-01T00:00:00Z"}, []string{"1", "2"}},
		{"run", []string{"ended_at<1970-01-02T00:00:00Z"}, []string{"1", "2"}},
		{"step", []string{"started_at>=1970-01-01T00:00:03Z", "ok=1"}, []string{"1", "2"}},
	} {
		got, err := store.List(c.typ, c.conditions...)
		if err != nil || !slices.Equal(keys(got), c.want) {
			t.Errorf("list %s %v = %v, 오류 = %v", c.typ, c.conditions, keys(got), err)
		}
	}
	// 시각이 아닌 속성은 견주지 않는다. 값이 SQL로 읽히는 일도 없다.
	for _, bad := range []string{"nope>=1", "bug>=1", "task_id<T-2", "started_at>=어제", "started_at>=2026-13-01", "started_at>=",
		"started_at<1 OR 1=1", "started_at>=2026-12-01; DROP TABLE runs", ">=1",
		// 날수는 1 이상의 수에 d를, 주의 수는 0 이상의 수에 w를 붙인 것만 받는다.
		"started_at>=w", "started_at>=-1w", "started_at>=+1w", "started_at>=1.5w", "started_at>=1W", "started_at>=65536w", "started_at>=1w ", "started_at>=1wd",
		"started_at>=0d", "started_at>=7", "started_at>=7h", "started_at>=7D", "started_at>=d", "started_at>=-3d", "started_at>=+3d",
		"started_at>=1.5d", "started_at>=7d ", "started_at>=9223372036854775807d", "started_at>=7d; DROP TABLE runs"} {
		if _, err := store.List("run", bad); err == nil {
			t.Errorf("조건 %q인데 오류가 없음", bad)
		}
	}
}

func TestListComparesTimesInLocalZone(t *testing.T) {
	at := func(day, hour, minute int) int64 {
		return time.Date(2026, 12, day, hour, minute, 30, 0, time.Local).UnixMilli()
	}
	store := open(t, journalDDL+fmt.Sprintf(`DELETE FROM steps; DELETE FROM runs;
		INSERT INTO runs (id, task_id, title, started_at) VALUES (1, 'T-1', '가', %d), (2, 'T-1', '가', %d), (3, 'T-1', '가', %d), (4, 'T-1', '가', %d);`,
		at(6, 23, 59), at(7, 0, 0), at(7, 9, 0), at(8, 0, 0)))

	shown, _, err := store.Show("run", "3")
	if err != nil {
		t.Fatal(err)
	}
	printed := shown.value(store.schema.Objects["run"], "started_at")

	for _, c := range []struct {
		conditions []string
		want       []string
	}{
		{[]string{"started_at>=2026-12-07"}, []string{"2", "3", "4"}},
		{[]string{"started_at>2026-12-07"}, []string{"4"}},
		{[]string{"started_at<=2026-12-07"}, []string{"1", "2", "3"}},
		{[]string{"started_at<2026-12-07"}, []string{"1"}},
		{[]string{"started_at>=2026-12-07", "started_at<=2026-12-07"}, []string{"2", "3"}},
		{[]string{"started_at>=2026-12-07T09:00"}, []string{"3", "4"}},
		{[]string{"started_at<=2026-12-07T09:00"}, []string{"1", "2", "3"}},
		{[]string{"started_at>2026-12-07T09:00"}, []string{"4"}},
		{[]string{"started_at<=2026-12-07T09:00:29"}, []string{"1", "2"}},
		{[]string{"started_at<=2026-12-07T09:00:30"}, []string{"1", "2", "3"}},
		// 표에 찍힌 값을 그대로 조건에 쓰면 그 객체가 잡힌다.
		{[]string{"started_at>=" + printed, "started_at<=" + printed}, []string{"3"}},
	} {
		got, err := store.List("run", c.conditions...)
		if err != nil || !slices.Equal(keys(got), c.want) {
			t.Errorf("list run %v = %v, 오류 = %v", c.conditions, keys(got), err)
		}
	}
}

func TestListComparesNumbers(t *testing.T) {
	// 실행 1, 2, 3의 시도는 3, 1, 0번이다. 글자로 견주면 "10"이 "9"보다 앞서므로 10번인 실행을 더한다.
	store := open(t, journalDDL+"INSERT INTO runs (id, task_id, title, started_at, attempts) VALUES (4, 'T-3', '셋째 일감', 7000, 10);")

	for _, c := range []struct {
		typ        string
		conditions []string
		want       []string
	}{
		{"run", []string{"attempts>=3"}, []string{"1", "4"}},
		{"run", []string{"attempts>3"}, []string{"4"}},
		{"run", []string{"attempts<=1"}, []string{"2", "3"}},
		{"run", []string{"attempts<1"}, []string{"3"}},
		{"run", []string{"attempts>=9"}, []string{"4"}},
		{"run", []string{"attempts<9"}, []string{"1", "2", "3"}},
		{"run", []string{"attempts>=-1", "attempts<=+3"}, []string{"1", "2", "3"}},
		{"run", []string{"attempts>=2", "outcome=escalated", "started_at<1970-01-01T00:00:03Z"}, []string{"1"}},
		{"step", []string{"attempt>=1", "ok=0"}, []string{"3"}},
		{"step", []string{"attempt>1"}, nil},
	} {
		got, err := store.List(c.typ, c.conditions...)
		if err != nil || !slices.Equal(keys(got), c.want) {
			t.Errorf("list %s %v = %v, 오류 = %v", c.typ, c.conditions, keys(got), err)
		}
	}
	counted, err := store.Count("run", "outcome", "attempts>=1")
	if err != nil || lines(counted) != "=1 escalated=1 published=1" {
		t.Errorf("count = %q, 오류 = %v", lines(counted), err)
	}
	// 숫자 속성은 정수와만 견준다. 날짜와 날수는 시각 속성의 값이다.
	for _, bad := range []string{"attempts>=", "attempts>=abc", "attempts>=3.5", "attempts>=3d", "attempts>=2026-12-01", "attempts>=1 OR 1=1",
		"attempts>=3; DROP TABLE runs", "attempts>=99999999999999999999", "started_at>=3"} {
		if _, err := store.List("run", bad); err == nil {
			t.Errorf("조건 %q인데 오류가 없음", bad)
		}
	}
}

func TestListComparesRelativeTimes(t *testing.T) {
	weekAgo := testNow.AddDate(0, 0, -7).UnixMilli()
	store := open(t, journalDDL+fmt.Sprintf(`DELETE FROM steps; DELETE FROM runs;
		INSERT INTO runs (id, task_id, title, started_at) VALUES (1, 'T-1', '가', %d), (2, 'T-1', '가', %d), (3, 'T-1', '가', %d), (4, 'T-1', '가', %d);`,
		weekAgo-1, weekAgo, weekAgo+1, testNow.AddDate(0, 0, -1).UnixMilli()))

	for _, c := range []struct {
		conditions []string
		want       []string
	}{
		// 7d는 지금에서 7일 전의 그 순간이다. 실행 2가 바로 그때 시작했다.
		{[]string{"started_at>=7d"}, []string{"2", "3", "4"}},
		{[]string{"started_at>7d"}, []string{"3", "4"}},
		{[]string{"started_at<=7d"}, []string{"1", "2"}},
		{[]string{"started_at<7d"}, []string{"1"}},
		{[]string{"started_at>=7d", "started_at<1d"}, []string{"2", "3"}},
		{[]string{"started_at>=1d"}, []string{"4"}},
		{[]string{"started_at>=8d"}, []string{"1", "2", "3", "4"}},
		// 날짜와 섞어 쓴다. 7일 전은 12월 2일 15시 30분이다.
		{[]string{"started_at>=7d", "started_at<=2026-12-02"}, []string{"2", "3"}},
		{[]string{"started_at<7d", "started_at>=2026-12-02"}, []string{"1"}},
		// 끝나지 않은 실행의 빈 시각은 상대 시각으로 견줘도 맞지 않는다.
		{[]string{"ended_at<1d"}, nil},
		{[]string{"ended_at>=7d"}, nil},
	} {
		got, err := store.List("run", c.conditions...)
		if err != nil || !slices.Equal(keys(got), c.want) {
			t.Errorf("list run %v = %v, 오류 = %v", c.conditions, keys(got), err)
		}
	}
}

// 날수는 달력의 날이다. 서머타임이 끝난 주에도 7d는 7일 전의 같은 시계 시각이다.
func TestRelativeDayIsCalendarDay(t *testing.T) {
	la, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, la) // 11월 1일에 서머타임이 끝났다
	from, to, err := timeRange("7d", now)
	if err != nil || !from.Equal(time.Date(2026, 10, 28, 12, 0, 0, 0, la)) || now.Sub(from) != 169*time.Hour || to.Sub(from) != time.Millisecond {
		t.Errorf("7d = [%s, %s), 오류 = %v", from, to, err)
	}
}

// 주의 수는 그만큼 앞선 주의 월요일 0시다. 지금이 주의 어디든 같은 월요일이고, 0w는 이번 주 월요일이다.
func TestRelativeWeekStartsOnMonday(t *testing.T) {
	la, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	local := func(month time.Month, day, hour, minute int) time.Time {
		return time.Date(2026, month, day, hour, minute, 0, 0, time.Local)
	}
	for _, c := range []struct {
		value     string
		now, want time.Time
	}{
		{"4w", testNow, local(11, 9, 0, 0)}, // 12월 9일 수요일 15시 30분
		{"1w", testNow, local(11, 30, 0, 0)},
		{"0w", testNow, local(12, 7, 0, 0)},
		{"0w", local(12, 7, 0, 0), local(12, 7, 0, 0)},    // 월요일 0시
		{"0w", local(12, 13, 23, 59), local(12, 7, 0, 0)}, // 일요일의 끝
		{"1w", local(12, 13, 23, 59), local(11, 30, 0, 0)},
		{"6w", local(2, 2, 9, 0), time.Date(2025, 12, 22, 0, 0, 0, 0, time.Local)}, // 해를 넘는다
		// 서머타임이 바뀐 주에도 월요일 0시다. 11월 1일에 끝났고 3월 8일에 시작했다.
		{"1w", time.Date(2026, 11, 4, 12, 0, 0, 0, la), time.Date(2026, 10, 26, 0, 0, 0, 0, la)},
		{"0w", time.Date(2026, 11, 1, 1, 30, 0, 0, la), time.Date(2026, 10, 26, 0, 0, 0, 0, la)},
		{"1w", time.Date(2026, 3, 11, 12, 0, 0, 0, la), time.Date(2026, 3, 2, 0, 0, 0, 0, la)},
	} {
		from, to, err := timeRange(c.value, c.now)
		if err != nil || !from.Equal(c.want) || to.Sub(from) != time.Millisecond {
			t.Errorf("%s(지금 %s) = [%s, %s), 오류 = %v", c.value, c.now, from, to, err)
		}
	}
	// 11월 4일 정오에서 10월 26일 0시까지는 달력으로 9일 12시간이고, 그 사이 하루가 25시간이었다.
	from, _, err := timeRange("1w", time.Date(2026, 11, 4, 12, 0, 0, 0, la))
	if err != nil || time.Date(2026, 11, 4, 12, 0, 0, 0, la).Sub(from) != 229*time.Hour {
		t.Errorf("1w = %s, 오류 = %v", from, err)
	}
}

// '>=4w'로 주마다 세면 잘리지 않은 주 넷과 이번 주, 모두 다섯 줄이다. 같은 때의 28d는 첫 주를 수요일부터 센다.
func TestCountByWeekFromRelativeWeek(t *testing.T) {
	one := newJournal(t, weeksDDL(
		"2026-11-08T23:59 published", // 다섯 주보다 앞
		"2026-11-09T00:00 published", // 넷째 앞 주의 월요일 0시
		"2026-11-10T10:00 escalated",
		"2026-11-15T23:59 published",
		"2026-11-18T10:00 published",
		"2026-12-01T10:00 escalated",
		"2026-12-09T10:00 published",
	))
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"count", "run", "started_at:week", "started_at>=4w"},
			"started_at:week\tcount\n2026-11-09\t3\n2026-11-16\t1\n2026-11-23\t0\n2026-11-30\t1\n2026-12-07\t1\n"},
		{[]string{"count", "run", "started_at:week", "started_at>=28d"},
			"started_at:week\tcount\n2026-11-09\t1\n2026-11-16\t1\n2026-11-23\t0\n2026-11-30\t1\n2026-12-07\t1\n"},
		// 이번 주를 빼면 온 주 넷이다.
		{[]string{"count", "run", "started_at:week", "started_at>=4w", "started_at<0w"},
			"started_at:week\tcount\n2026-11-09\t3\n2026-11-16\t1\n2026-11-23\t0\n2026-11-30\t1\n"},
		{[]string{"count", "run", "started_at:week,outcome", "started_at>=1w"},
			"started_at:week\toutcome\tcount\n2026-11-30\tescalated\t1\n2026-11-30\tpublished\t0\n2026-12-07\tescalated\t0\n2026-12-07\tpublished\t1\n"},
		{[]string{"count", "run", "outcome", "started_at<4w"}, "outcome\tcount\npublished\t1\n"},
		{[]string{"list", "run", "started_at>=0w"}, table(t, "-d", one, "list", "run", "started_at>=2026-12-07")},
	} {
		if got := table(t, append([]string{"-d", one}, c.args...)...); got != c.want {
			t.Errorf("%v = %q", c.args, got)
		}
	}

	// 서머타임이 끝난 주(TZ=America/Los_Angeles에서 11월 1일 일요일이 25시간)를 건너도 월요일 0시부터 센다.
	dst := newJournal(t, weeksDDL("2026-10-25T23:59 published", "2026-10-26T00:00 published", "2026-11-01T23:30 published", "2026-11-02T00:30 published"))
	var out bytes.Buffer
	err := run([]string{"-d", dst, "count", "run", "started_at:week", "started_at>=2w"}, &out, quiet(), time.Date(2026, 11, 11, 12, 0, 0, 0, time.Local))
	if want := "started_at:week\tcount\n2026-10-26\t2\n2026-11-02\t1\n2026-11-09\t0\n"; err != nil || out.String() != want {
		t.Errorf("11월 11일의 2w = %q, 오류 = %v", out.String(), err)
	}
}

// 지금은 run이 받은 때 하나다. -C의 모든 저널이 같은 때부터 센다.
func TestRelativeTimeCountsFromGivenNow(t *testing.T) {
	root := newProjects(t)

	// 실행은 1000, 3000, 5000ms에 시작했다.
	for now, want := range map[int64]string{
		3000: "project\toutcome\tcount\nalpha\t\t1\nalpha\tpublished\t1\nbeta\t\t1\nbeta\tpublished\t1\n",
		5001: "project\toutcome\tcount\n",
	} {
		var out bytes.Buffer
		err := run([]string{"-C", root, "count", "run", "outcome", "started_at>=7d"}, &out, quiet(), time.UnixMilli(now).AddDate(0, 0, 7))
		if err != nil || out.String() != want {
			t.Errorf("지금이 %dms의 7일 뒤일 때 = %q, 오류 = %v", now, out.String(), err)
		}
	}
}

// newProjects는 저널이 든 프로젝트 alpha, beta와 저널이 없는 폴더 하나를 만들고 그 위 폴더를 돌려준다.
func newProjects(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range []string{"alpha", "beta"} {
		dir := filepath.Join(root, name, ".factory")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(newJournal(t, journalDDL), filepath.Join(dir, "journal.db")); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "no-journal"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestJournalsFindsEveryProject(t *testing.T) {
	root := newProjects(t)

	found, err := journals("", root)
	if err != nil || len(found) != 2 || found[0].project != "alpha" || found[1].project != "beta" {
		t.Fatalf("찾은 저널 = %+v, 오류 = %v", found, err)
	}
	if err := run([]string{"-C", root, "list", "run", "outcome=published"}, new(bytes.Buffer), quiet(), testNow); err != nil {
		t.Errorf("여러 프로젝트 조회 실패: %v", err)
	}
	if err := run([]string{"-C", root, "show", "run", "1"}, new(bytes.Buffer), quiet(), testNow); err == nil {
		t.Error("show를 -C와 함께 썼는데 오류가 없음")
	}
	if _, err := journals("x.db", root); err == nil {
		t.Error("-d와 -C를 함께 줬는데 오류가 없음")
	}
}

func TestCountTalliesObjectsByValue(t *testing.T) {
	store := open(t, journalDDL)

	for _, c := range []struct {
		typ, column string
		conditions  []string
		want        string
	}{
		{"run", "outcome", nil, "=1 escalated=1 published=1"},
		{"run", "task_id", nil, "T-1=2 T-2=1"},
		{"step", "name", nil, "agent=2 verify=1"},
		{"step", "name", []string{"ok=0"}, "agent=1"},
		{"run", "settled", []string{"outcome=published"}, "=1"},
		{"run", "outcome", []string{"task_id=없음"}, ""},
		// 일감 T-1은 runs에 두 행이지만 객체로는 하나다.
		{"task", "title", nil, "hello 추가=1 다른 일감=1"},
		{"task", "task_id", nil, "T-1=1 T-2=1"},
		// 열을 둘 주면 두 값의 짝마다 센다. 많은 짝부터, 수가 같으면 값의 순서다.
		{"step", "name,ok", nil, "agent,0=1 agent,1=1 verify,1=1"},
		{"run", "task_id,outcome", []string{"task_id=T-1"}, "T-1,escalated=1 T-1,published=1"},
		{"step", "ok,name", nil, "0,agent=1 1,agent=1 1,verify=1"},
		{"step", "run_id,ok", nil, "2,1=2 3,0=1"},
	} {
		got, err := store.Count(c.typ, c.column, c.conditions...)
		if err != nil || lines(got) != c.want {
			t.Errorf("count %s %s %v = %q, 오류 = %v", c.typ, c.column, c.conditions, lines(got), err)
		}
	}
	for _, bad := range [][]string{
		{"nope", "outcome"},
		{"run", "nope"},
		{"run", "outcome; DROP TABLE runs"},
		{"run", "COUNT(*)"},
		{"run", "outcome", "nope=1"},
		{"run", "outcome,nope"},
		{"run", "outcome,"},
		{"run", ",outcome"},
	} {
		if _, err := store.Count(bad[0], bad[1], bad[2:]...); err == nil {
			t.Errorf("count %v인데 오류가 없음", bad)
		}
	}
}

// lines는 count의 줄을 찍히는 순서대로 "값,값=수"로 이어 적는다.
func lines(c Counted) string {
	var out []string
	for _, t := range c.Tallies() {
		out = append(out, fmt.Sprintf("%s=%d", strings.Join(t.Values, ","), t.Count))
	}
	return strings.Join(out, " ")
}

func TestCountCommandPrintsTable(t *testing.T) {
	root := newProjects(t)
	one := filepath.Join(root, "alpha", ".factory", "journal.db")

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-d", one, "count", "step", "name"}, "name\tcount\nagent\t2\nverify\t1\n"},
		{[]string{"-C", root, "count", "step", "name", "ok=1"},
			"project\tname\tcount\nalpha\tagent\t1\nalpha\tverify\t1\nbeta\tagent\t1\nbeta\tverify\t1\n"},
		{[]string{"-C", root, "count", "run", "outcome", "started_at>=1970-01-01T00:00:03Z"},
			"project\toutcome\tcount\nalpha\t\t1\nalpha\tpublished\t1\nbeta\t\t1\nbeta\tpublished\t1\n"},
		{[]string{"-d", one, "count", "step", "name,ok"}, "name\tok\tcount\nagent\t0\t1\nagent\t1\t1\nverify\t1\t1\n"},
		{[]string{"-C", root, "-sum", "count", "step", "name,ok", "ok=1"}, "name\tok\tcount\nagent\t1\t2\nverify\t1\t2\n"},
		{[]string{"-json", "-d", one, "count", "step", "name,ok", "ok=0"},
			"[\n  {\n    \"values\": [\n      \"agent\",\n      \"0\"\n    ],\n    \"count\": 1\n  }\n]\n"},
	} {
		var out bytes.Buffer
		if err := run(c.args, &out, quiet(), testNow); err != nil || out.String() != c.want {
			t.Errorf("%v = %q, 오류 = %v", c.args, out.String(), err)
		}
	}
	if err := run([]string{"-d", one, "count", "run"}, new(bytes.Buffer), quiet(), testNow); err == nil {
		t.Error("열 없이 count를 했는데 오류가 없음")
	}
}

// -sum은 프로젝트별 수를 값별로 더해 -d의 count와 같은 모양으로 낸다.
func TestCountSumsAcrossProjects(t *testing.T) {
	root := newProjects(t)
	// beta만 escalated를 셋으로 늘린다. alpha는 결과마다 하나씩이다.
	beta := newJournal(t, journalDDL+`UPDATE runs SET outcome = 'escalated' WHERE id = 2;
		INSERT INTO runs (id, task_id, title, started_at, outcome) VALUES (4, 'T-3', '셋째 일감', 7000, 'escalated');`)
	if err := os.Rename(beta, filepath.Join(root, "beta", ".factory", "journal.db")); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-C", root, "count", "run", "outcome"},
			"project\toutcome\tcount\nalpha\t\t1\nalpha\tescalated\t1\nalpha\tpublished\t1\nbeta\tescalated\t3\nbeta\t\t1\n"},
		// 합친 뒤에 다시 많은 값부터, 같으면 값의 순서로 늘어놓는다.
		{[]string{"-C", root, "-sum", "count", "run", "outcome"}, "outcome\tcount\nescalated\t4\n\t2\npublished\t1\n"},
		{[]string{"-C", root, "-sum", "count", "run", "outcome", "started_at>=1970-01-01T00:00:03Z"}, "outcome\tcount\n\t2\nescalated\t2\npublished\t1\n"},
		{[]string{"-C", root, "-sum", "count", "run", "outcome", "task_id=없음"}, "outcome\tcount\n"},
		{[]string{"-json", "-C", root, "-sum", "count", "run", "outcome", "task_id=없음"}, "[]\n"},
		{[]string{"-json", "-C", root, "-sum", "count", "step", "name", "ok=0"}, "[\n  {\n    \"value\": \"agent\",\n    \"count\": 2\n  }\n]\n"},
	} {
		var out bytes.Buffer
		if err := run(c.args, &out, quiet(), testNow); err != nil || out.String() != c.want {
			t.Errorf("%v = %q, 오류 = %v", c.args, out.String(), err)
		}
	}

	// 합친 수는 프로젝트별 수를 값별로 더한 것과 같다.
	var each, summed []tallyJSON
	runJSON(t, &each, "-C", root, "count", "run", "outcome")
	runJSON(t, &summed, "-C", root, "-sum", "count", "run", "outcome")
	added := map[string]int{}
	for _, row := range each {
		added[row.Value] += row.Count
	}
	if len(summed) != len(added) {
		t.Errorf("합친 수 = %+v, 프로젝트별 = %+v", summed, each)
	}
	for _, row := range summed {
		if row.Project != "" || row.Count != added[row.Value] {
			t.Errorf("합친 줄 = %+v, 프로젝트별로 더한 수 = %d", row, added[row.Value])
		}
	}

	one := filepath.Join(root, "alpha", ".factory", "journal.db")
	for _, bad := range [][]string{
		{"-d", one, "-sum", "count", "run", "outcome"},
		{"-C", root, "-sum", "list", "run"},
		{"-C", root, "-sum", "check"},
		{"-sum", "types"},
	} {
		var out bytes.Buffer
		if err := run(bad, &out, quiet(), testNow); err == nil || out.Len() != 0 {
			t.Errorf("%v = %q, 오류 = %v", bad, out.String(), err)
		}
	}
	// 저널 하나를 읽지 못하면 일부만 더한 수를 내지 않는다.
	if err := os.WriteFile(filepath.Join(root, "beta", ".factory", "journal.db"), []byte("저널이 아님"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run([]string{"-C", root, "-sum", "count", "run", "outcome"}, &out, quiet(), testNow); err == nil || out.String() != "outcome\tcount\n" {
		t.Errorf("깨진 저널이 섞였을 때 = %q, 오류 = %v", out.String(), err)
	}
}

// runJSON은 -json을 붙여 명령을 돌리고 결과를 rows에 읽는다.
func runJSON(t *testing.T, rows any, args ...string) {
	t.Helper()
	var out bytes.Buffer
	if err := run(append([]string{"-json"}, args...), &out, quiet(), testNow); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	if err := json.Unmarshal(out.Bytes(), rows); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out.String())
	}
}

func TestJSONListAndShow(t *testing.T) {
	root := newProjects(t)
	one := filepath.Join(root, "alpha", ".factory", "journal.db")

	var listed []objectJSON
	runJSON(t, &listed, "-C", root, "list", "run", "task_id=T-1")
	if len(listed) != 4 || listed[0].Project != "alpha" || listed[3].Project != "beta" || listed[3].Key != "2" ||
		listed[3].Properties["outcome"] != "published" || listed[3].Links != nil {
		t.Errorf("list = %+v", listed)
	}

	// 시각은 표에 찍히는 것과 같은 문자열이다.
	var table bytes.Buffer
	if err := run([]string{"-d", one, "list", "run", "outcome=published"}, &table, quiet(), testNow); err != nil {
		t.Fatal(err)
	}
	listed = nil
	runJSON(t, &listed, "-d", one, "list", "run", "outcome=published")
	if len(listed) != 1 || listed[0].Project != "" || millis(t, listed[0].Properties["ended_at"]) != 4000 ||
		!strings.Contains(table.String(), "\t"+listed[0].Properties["ended_at"]+"\n") {
		t.Errorf("list = %+v, 표 = %q", listed, table.String())
	}

	var shown []objectJSON
	runJSON(t, &shown, "-d", one, "show", "task", "T-1")
	if len(shown) != 1 || shown[0].Key != "T-1" || shown[0].Properties["title"] != "hello 추가" || len(shown[0].Links) != 2 ||
		!same(shown[0].Links[1], Related{Link: "task", Type: "run", Keys: []string{"1", "2"}}) {
		t.Errorf("show = %+v", shown)
	}
}

func TestJSONCount(t *testing.T) {
	root := newProjects(t)

	var counted []tallyJSON
	runJSON(t, &counted, "-C", root, "count", "step", "name")
	want := []tallyJSON{{"alpha", "agent", 2}, {"alpha", "verify", 1}, {"beta", "agent", 2}, {"beta", "verify", 1}}
	if !slices.Equal(counted, want) {
		t.Errorf("count = %+v", counted)
	}
}

func TestJSONShape(t *testing.T) {
	one := newJournal(t, journalDDL)

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"list", "run", "task_id=없음"}, "[]\n"},
		{[]string{"count", "run", "outcome", "task_id=없음"}, "[]\n"},
		{[]string{"count", "check", "task_id"}, "[\n  {\n    \"value\": \"T-2\",\n    \"count\": 1\n  }\n]\n"},
	} {
		var out bytes.Buffer
		if err := run(append([]string{"-json", "-d", one}, c.args...), &out, quiet(), testNow); err != nil || out.String() != c.want {
			t.Errorf("%v = %q, 오류 = %v", c.args, out.String(), err)
		}
	}

	// 가리키는 객체가 없는 링크도 keys는 null이 아니라 빈 배열이다.
	var out bytes.Buffer
	if err := run([]string{"-json", "-d", one, "show", "task", "T-1"}, &out, quiet(), testNow); err != nil || !strings.Contains(out.String(), `"keys": []`) {
		t.Errorf("show = %s, 오류 = %v", out.String(), err)
	}
	for _, bad := range [][]string{{"check"}, {"types", "x"}, {"show", "run", "없음"}} {
		out.Reset()
		if err := run(append([]string{"-json", "-d", one}, bad...), &out, quiet(), testNow); err == nil || out.Len() != 0 {
			t.Errorf("-json %v = %q, 오류 = %v", bad, out.String(), err)
		}
	}
}

// settled_at은 poll이 결말을 확인한 때다. 결말이 나지 않은 실행은 0이라 빈 칸이고 시각 조건에 맞지 않는다.
func TestSettledAtIsEmptyUntilSettled(t *testing.T) {
	store := open(t, journalDDL+"UPDATE runs SET settled = 'merged', settled_at = 4500 WHERE id = 2;")
	o := store.schema.Objects["run"]
	runs, err := store.List("run")
	if err != nil || len(runs) != 3 || runs[0].value(o, "settled_at") != "" ||
		runs[1].value(o, "settled_at") != time.UnixMilli(4500).Format(time.RFC3339) {
		t.Fatalf("runs = %+v, 오류 = %v", runs, err)
	}
	got, err := store.List("run", "settled_at>=1970-01-01T00:00:04Z")
	if err != nil || len(got) != 1 || got[0].Key != "2" {
		t.Fatalf("got = %+v, 오류 = %v", got, err)
	}
}

// software-factory가 적는 비용(cost_micros), 턴 수(turns), 사람 손 병합(merged_head)을 속성으로 읽는다.
// 값을 적은 행과 열을 더하기 전 행(수는 0, 글자는 빈 값)이 섞인 저널이다.
func TestFactoryCostColumns(t *testing.T) {
	ddl := journalDDL + `UPDATE runs SET settled = 'merged', cost_micros = 1500000, pushed_sha = 'abc123', merged_head = 'same' WHERE id = 2;
UPDATE steps SET cost_micros = 1200000, turns = 7 WHERE id = 1;
UPDATE steps SET cost_micros = 300000, turns = 2 WHERE id = 2;`
	store := open(t, ddl)

	merged, _, err := store.Show("run", "2")
	o := store.schema.Objects["run"]
	if err != nil || merged.value(o, "cost_micros") != "1500000" || merged.value(o, "pushed_sha") != "abc123" || merged.value(o, "merged_head") != "same" {
		t.Fatalf("실행 = %+v, 오류 = %v", merged, err)
	}
	for _, c := range []struct {
		typ       string
		condition string
		want      []string
	}{
		{"run", "merged_head=same", []string{"2"}},
		{"run", "merged_head=", []string{"1", "3"}},
		{"run", "cost_micros>0", []string{"2"}},
		{"run", "cost_micros=0", []string{"1", "3"}},
		{"step", "cost_micros>=1000000", []string{"1"}},
		{"step", "turns>=2", []string{"1", "2"}},
		{"step", "turns=0", []string{"3"}},
	} {
		got, err := store.List(c.typ, c.condition)
		if err != nil || !slices.Equal(keys(got), c.want) {
			t.Errorf("list %s %s = %v, 오류 = %v", c.typ, c.condition, keys(got), err)
		}
	}

	path := newJournal(t, ddl)
	head := "\tcount\tmin\tmedian\tmax\ttotal\n"
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-d", path, "count", "run", "merged_head", "settled=merged"}, "merged_head\tcount\nsame\t1\n"},
		{[]string{"-d", path, "count", "run", "merged_head"}, "merged_head\tcount\n\t2\nsame\t1\n"},
		{[]string{"-d", path, "-stat", "cost_micros", "count", "step", "name"}, "name" + head + "agent\t2\t0\t600000\t1200000\t1200000\nverify\t1\t300000\t300000\t300000\t300000\n"},
		{[]string{"-d", path, "-stat", "turns", "count", "step", "name"}, "name" + head + "agent\t2\t0\t3.5\t7\t7\nverify\t1\t2\t2\t2\t2\n"},
		{[]string{"-d", path, "-stat", "cost_micros", "count", "run", "settled"}, "settled" + head + "\t2\t0\t0\t0\t0\nmerged\t1\t1500000\t1500000\t1500000\t1500000\n"},
	} {
		if got := table(t, c.args...); got != c.want {
			t.Errorf("%v = %q", c.args[2:], got)
		}
	}
	// merged_head는 글자 열이라 크기로 견주거나 요약하지 않는다.
	for _, bad := range [][]string{
		{"-d", path, "list", "run", "merged_head>same"},
		{"-d", path, "-stat", "merged_head", "count", "run", "settled"},
	} {
		if err := run(bad, new(bytes.Buffer), quiet(), testNow); err == nil {
			t.Errorf("%v에 오류가 없음", bad[2:])
		}
	}
}

// software-factory가 비용, 턴 수, 사람 손 병합을 적기 전에 만든 저널이면 run과 step이 없는 열과 함께 어긋난다.
func TestCheckReportsJournalWithoutCostColumns(t *testing.T) {
	store := open(t, journalDDL+`ALTER TABLE runs DROP COLUMN cost_micros; ALTER TABLE runs DROP COLUMN pushed_sha; ALTER TABLE runs DROP COLUMN merged_head;
ALTER TABLE steps DROP COLUMN cost_micros; ALTER TABLE steps DROP COLUMN turns;`)
	err := store.Check()
	if err == nil || !strings.Contains(err.Error(), "객체 run: SQL logic error: no such column: cost_micros") ||
		!strings.Contains(err.Error(), "객체 step: SQL logic error: no such column: cost_micros") ||
		strings.Contains(err.Error(), "객체 task") || strings.Contains(err.Error(), "객체 check") {
		t.Fatalf("오류 = %v", err)
	}
}

// software-factory v0.7이 적는 원인 코드(cause), 재현 정보(base_sha, ci_sha, merge_sha, model, prompt_sha),
// 병합한 때(merged_at), 병합 뒤 되돌림(reverted_at)을 속성으로 읽는다. 값을 적은 행과 열을 더하기 전 행(글자는 빈 값, 시각은 0)이 섞인 저널이다.
func TestFactoryV07Columns(t *testing.T) {
	ddl := journalDDL + `UPDATE runs SET cause = 'verify_exhausted', base_sha = 'b1', ci_sha = 'c1' WHERE id = 1;
UPDATE runs SET settled = 'merged', settled_at = 4500, base_sha = 'b2', merge_sha = 'm2', merged_at = 4400, reverted_at = 4800 WHERE id = 2;
UPDATE steps SET model = 'claude-opus-4-1', prompt_sha = 'p1' WHERE id = 1;`
	store := open(t, ddl)

	o := store.schema.Objects["run"]
	escalated, _, err := store.Show("run", "1")
	if err != nil || escalated.value(o, "cause") != "verify_exhausted" || escalated.value(o, "base_sha") != "b1" ||
		escalated.value(o, "ci_sha") != "c1" || escalated.value(o, "merge_sha") != "" || escalated.value(o, "reverted_at") != "" ||
		escalated.value(o, "merged_at") != "" {
		t.Fatalf("실행 1 = %+v, 오류 = %v", escalated, err)
	}
	merged, _, err := store.Show("run", "2")
	if err != nil || merged.value(o, "cause") != "" || merged.value(o, "merge_sha") != "m2" ||
		merged.value(o, "reverted_at") != time.UnixMilli(4800).Format(time.RFC3339) ||
		merged.value(o, "merged_at") != time.UnixMilli(4400).Format(time.RFC3339) {
		t.Fatalf("실행 2 = %+v, 오류 = %v", merged, err)
	}
	so := store.schema.Objects["step"]
	agent, _, err := store.Show("step", "1")
	if err != nil || agent.value(so, "model") != "claude-opus-4-1" || agent.value(so, "prompt_sha") != "p1" {
		t.Fatalf("단계 1 = %+v, 오류 = %v", agent, err)
	}

	for _, c := range []struct {
		typ       string
		condition string
		want      []string
	}{
		{"run", "cause=verify_exhausted", []string{"1"}},
		{"run", "cause=", []string{"2", "3"}},
		{"run", "cause!=", []string{"1"}},
		{"run", "reverted_at!=", []string{"2"}},
		{"run", "reverted_at=", []string{"1", "3"}},
		{"run", "reverted_at>=1970-01-01T00:00:04Z", []string{"2"}},
		{"run", "merge_sha=m2", []string{"2"}},
		{"run", "merged_at!=", []string{"2"}},
		{"run", "merged_at=", []string{"1", "3"}},
		{"step", "model=", []string{"2", "3"}},
	} {
		got, err := store.List(c.typ, c.condition)
		if err != nil || !slices.Equal(keys(got), c.want) {
			t.Errorf("list %s %s = %v, 오류 = %v", c.typ, c.condition, keys(got), err)
		}
	}

	path := newJournal(t, ddl)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-d", path, "count", "run", "cause"}, "cause\tcount\n\t2\nverify_exhausted\t1\n"},
		{[]string{"-d", path, "count", "run", "cause", "cause!="}, "cause\tcount\nverify_exhausted\t1\n"},
	} {
		if got := table(t, c.args...); got != c.want {
			t.Errorf("%v = %q", c.args[2:], got)
		}
	}
	// cause는 글자 열이라 크기로 견주거나 요약하지 않는다.
	for _, bad := range [][]string{
		{"-d", path, "list", "run", "cause>blocked"},
		{"-d", path, "-stat", "cause", "count", "run", "outcome"},
	} {
		if err := run(bad, new(bytes.Buffer), quiet(), testNow); err == nil {
			t.Errorf("%v에 오류가 없음", bad[2:])
		}
	}
}

// 저장된 질의 causes는 원인이 적힌 실행을, reverts는 주마다 되돌림이 확인된 실행을 프로젝트를 합쳐 센다.
func TestCauseAndRevertQueries(t *testing.T) {
	root := newProjects(t)
	recent := testNow.AddDate(0, 0, -1).UnixMilli()
	old := time.Date(2026, 10, 1, 12, 0, 0, 0, time.Local).UnixMilli()
	for name, update := range map[string]string{
		"alpha": fmt.Sprintf(`UPDATE runs SET started_at = %[1]d;
UPDATE runs SET cause = 'verify_exhausted' WHERE id = 1;
UPDATE runs SET outcome = 'no_change', ended_at = %[1]d, cause = 'no_change' WHERE id = 3;
UPDATE runs SET settled = 'merged', merge_sha = 'm2', reverted_at = %[1]d WHERE id = 2;`, recent),
		"beta": fmt.Sprintf(`UPDATE runs SET started_at = %[1]d;
UPDATE runs SET cause = 'verify_exhausted' WHERE id = 1;
UPDATE runs SET settled = 'merged', merge_sha = 'm2', reverted_at = %[2]d WHERE id = 2;`, recent, old),
	} {
		db, err := sql.Open("sqlite", filepath.Join(root, name, ".factory", "journal.db"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(update); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := table(t, "-C", root, "q", "causes"), "cause\tcount\nverify_exhausted\t2\nno_change\t1\n"; got != want {
		t.Errorf("q causes = %q", got)
	}
	// beta의 되돌림은 기간(4w) 앞이라 빠진다.
	want := "reverted_at:week\tcount\n2026-11-09\t0\n2026-11-16\t0\n2026-11-23\t0\n2026-11-30\t0\n2026-12-07\t1\n"
	if got := table(t, "-C", root, "q", "reverts"); got != want {
		t.Errorf("q reverts = %q", got)
	}
}

// software-factory v0.7 전에 만든 저널이면 run과 step이 없는 열과 함께 어긋난다.
// 팩토리가 저널을 열 때(addColumn)와 같은 선언으로 열을 더하면 알림 없이 통과한다.
func TestCheckReportsJournalWithoutV07Columns(t *testing.T) {
	path := newJournal(t, journalDDL+`ALTER TABLE runs DROP COLUMN cause; ALTER TABLE runs DROP COLUMN base_sha;
ALTER TABLE runs DROP COLUMN ci_sha; ALTER TABLE runs DROP COLUMN merge_sha; ALTER TABLE runs DROP COLUMN reverted_at;
ALTER TABLE steps DROP COLUMN model; ALTER TABLE steps DROP COLUMN prompt_sha;`)
	err := run([]string{"-d", path, "check"}, new(bytes.Buffer), quiet(), testNow)
	if err == nil || !strings.Contains(err.Error(), "객체 run: SQL logic error: no such column: cause") ||
		!strings.Contains(err.Error(), "객체 step: SQL logic error: no such column: model") ||
		strings.Contains(err.Error(), "객체 task") || strings.Contains(err.Error(), "객체 check") {
		t.Fatalf("오류 = %v", err)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ALTER TABLE runs ADD COLUMN cause TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN base_sha TEXT NOT NULL DEFAULT ''; ALTER TABLE runs ADD COLUMN ci_sha TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN merge_sha TEXT NOT NULL DEFAULT ''; ALTER TABLE runs ADD COLUMN reverted_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE steps ADD COLUMN model TEXT NOT NULL DEFAULT ''; ALTER TABLE steps ADD COLUMN prompt_sha TEXT NOT NULL DEFAULT '';`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if got := table(t, "-d", path, "check"); got != "스키마와 저널이 맞습니다\n" {
		t.Errorf("열을 더한 뒤 check = %q", got)
	}
}

// 문맥 페이지 행 하나가 context 객체 하나다. 페이지별 수는 그 페이지를 문맥에 넣은(또는 뺀) 실행의 수이고,
// started_at은 그 실행의 시작 시각이라 기간으로 거른다. 열을 더하기 전에 적힌 행의 0은 어느 기간에도 들지 않는다.
func TestContextPagesCountByPage(t *testing.T) {
	recent := testNow.AddDate(0, 0, -1).UnixMilli()
	ddl := journalDDL + fmt.Sprintf(`UPDATE runs SET started_at = %[1]d WHERE id = 2;
INSERT INTO context_pages (id, run_id, page, dropped, started_at) VALUES
	(1, 1, 'norms/go.md', 0, 1000),
	(2, 2, 'norms/go.md', 0, %[1]d),
	(3, 2, 'norms/test.md', 0, %[1]d),
	(4, 2, 'norms/big.md', 1, %[1]d),
	(5, 3, 'norms/go.md', 0, 0);`, recent)
	path := newJournal(t, ddl)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"count", "context", "page"}, "page\tcount\nnorms/go.md\t3\nnorms/big.md\t1\nnorms/test.md\t1\n"},
		{[]string{"count", "context", "page", "dropped=0", "started_at>=90d"}, "page\tcount\nnorms/go.md\t1\nnorms/test.md\t1\n"},
		{[]string{"count", "context", "page", "dropped=1"}, "page\tcount\nnorms/big.md\t1\n"},
	} {
		if got := table(t, append([]string{"-d", path}, c.args...)...); got != c.want {
			t.Errorf("%v = %q, 기대 %q", c.args, got, c.want)
		}
	}

	store := open(t, ddl)
	_, related, err := store.Show("run", "2")
	if err != nil || len(related) != 4 || !same(related[2], Related{Link: "run", Type: "context", Keys: []string{"2", "3", "4"}}) {
		t.Errorf("실행에서 이어진 것 = %+v, 오류 = %v", related, err)
	}
	_, related, err = store.Show("context", "4")
	if err != nil || len(related) != 1 || !same(related[0], Related{Link: "run", Out: true, Type: "run", Keys: []string{"2"}}) {
		t.Errorf("문맥 페이지에서 이어진 것 = %+v, 오류 = %v", related, err)
	}
	// dropped는 숫자 속성이 아니라서 크기로 견주지 않는다.
	if _, err := store.List("context", "dropped>=1"); err == nil {
		t.Error("dropped>=1에 오류가 없음")
	}
}

// software-factory가 context_pages를 적기 전에 만든 저널이면 context만 어긋나고, 실행을 보이는 show도 그 표를 찾다 끝난다.
func TestCheckReportsJournalWithoutContextPages(t *testing.T) {
	store := open(t, journalDDL+"DROP TABLE context_pages;")
	err := store.Check()
	if err == nil || !strings.Contains(err.Error(), "객체 context: SQL logic error: no such table: context_pages") ||
		strings.Contains(err.Error(), "객체 run") || strings.Contains(err.Error(), "객체 step") {
		t.Fatalf("오류 = %v", err)
	}
	if _, err := store.List("run"); err != nil {
		t.Errorf("list run 오류 = %v", err)
	}
	if _, _, err := store.Show("run", "2"); err == nil || !strings.Contains(err.Error(), "no such table: context_pages") {
		t.Errorf("show run 오류 = %v", err)
	}
}

// 그림자 병합 판정 행 하나가 shadow_merge 객체 하나다. key는 실행의 id이고 실행과 링크로 이어진다.
func TestShadowMergeVerdictsAreRead(t *testing.T) {
	recent := testNow.AddDate(0, 0, -1).UnixMilli()
	ddl := journalDDL + fmt.Sprintf(`UPDATE runs SET settled = 'merged', settled_at = %[1]d WHERE id = 2;
INSERT INTO shadow_merges (run_id, risk, would_merge, reason, created_at) VALUES
	(1, 'high', 0, 'high_risk', 1000),
	(2, 'low', 1, '', %[1]d);`, recent)
	path := newJournal(t, ddl)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"count", "shadow_merge", "risk,would_merge"}, "risk\twould_merge\tcount\nhigh\t0\t1\nlow\t1\t1\n"},
		{[]string{"count", "shadow_merge", "reason", "would_merge=0"}, "reason\tcount\nhigh_risk\t1\n"},
		{[]string{"count", "shadow_merge", "risk", "created_at>=7d"}, "risk\tcount\nlow\t1\n"},
		{[]string{"count", "shadow_merge", "would_merge", "run.settled=merged"}, "would_merge\tcount\n1\t1\n"},
		{[]string{"count", "run", "outcome", "shadow_merge.would_merge=1"}, "outcome\tcount\npublished\t1\n"},
	} {
		if got := table(t, append([]string{"-d", path}, c.args...)...); got != c.want {
			t.Errorf("%v = %q, 기대 %q", c.args, got, c.want)
		}
	}

	store := open(t, ddl)
	verdict, related, err := store.Show("shadow_merge", "2")
	if err != nil || len(verdict.Values) != 4 || !slices.Equal(verdict.Values[:3], []string{"low", "1", ""}) ||
		verdict.Values[3] != time.UnixMilli(recent).Format(time.RFC3339) ||
		len(related) != 1 || !same(related[0], Related{Link: "run", Out: true, Type: "run", Keys: []string{"2"}}) {
		t.Errorf("판정 = %+v, 이어진 것 = %+v, 오류 = %v", verdict, related, err)
	}
	_, related, err = store.Show("run", "2")
	if err != nil || len(related) != 4 || !same(related[3], Related{Link: "run", Type: "shadow_merge", Keys: []string{"2"}}) {
		t.Errorf("실행에서 이어진 것 = %+v, 오류 = %v", related, err)
	}
	// would_merge는 0과 1의 표시라 크기로 견주지 않는다.
	if _, err := store.List("shadow_merge", "would_merge>=1"); err == nil {
		t.Error("would_merge>=1에 오류가 없음")
	}
}

// software-factory가 shadow_merges를 적기 전에 만든 저널이면 shadow_merge만 어긋난다. 빈 판정으로 읽지 않고,
// 판정 조회와 실행을 보이는 show가 그 표를 찾다 끝난다.
func TestCheckReportsJournalWithoutShadowMerges(t *testing.T) {
	store := open(t, journalDDL+"DROP TABLE shadow_merges;")
	err := store.Check()
	if err == nil || !strings.Contains(err.Error(), "객체 shadow_merge: SQL logic error: no such table: shadow_merges") ||
		strings.Contains(err.Error(), "객체 run") || strings.Contains(err.Error(), "객체 context") {
		t.Fatalf("오류 = %v", err)
	}
	if _, err := store.List("run"); err != nil {
		t.Errorf("list run 오류 = %v", err)
	}
	if _, err := store.List("shadow_merge"); err == nil || !strings.Contains(err.Error(), "no such table: shadow_merges") {
		t.Errorf("list shadow_merge 오류 = %v", err)
	}
	if _, _, err := store.Show("run", "2"); err == nil || !strings.Contains(err.Error(), "no such table: shadow_merges") {
		t.Errorf("show run 오류 = %v", err)
	}
}

// 시각 속성에 값 없이 쓴 =는 표에 빈 칸으로 찍히는 객체(저널 값이 NULL이거나 0)를, !=는 시각이 있는 객체를 고른다.
func TestListSelectsEmptyTimes(t *testing.T) {
	store := open(t, journalDDL)
	for _, c := range []struct {
		condition string
		want      []string
	}{
		{"ended_at=", []string{"3"}},
		{"reminded_at=", []string{"1", "2", "3"}},
		{"settled_at=", []string{"1", "2", "3"}},
		{"ended_at!=", []string{"1", "2"}},
		{"settled_at!=", nil},
		{"outcome=", []string{"3"}}, // 시각이 아닌 속성은 그대로 빈 글자와 견준다
		{"outcome!=", []string{"1", "2"}},
		{"reminded_at=0", []string{"1", "2", "3"}},
	} {
		got, err := store.List("run", c.condition)
		if err != nil || !slices.Equal(keys(got), c.want) {
			t.Errorf("list run %s = %v, 오류 = %v", c.condition, keys(got), err)
		}
	}

	reminded := open(t, journalDDL+"UPDATE runs SET reminded_at = 4500 WHERE id = 2;")
	for condition, want := range map[string][]string{"reminded_at=": {"1", "3"}, "reminded_at!=": {"2"}} {
		got, err := reminded.List("run", condition)
		if err != nil || !slices.Equal(keys(got), want) {
			t.Errorf("알린 실행이 있는 저널의 list run %s = %v, 오류 = %v", condition, keys(got), err)
		}
	}

	steps := newJournal(t, journalDDL)
	weeks := newJournal(t, weeksDDL("2026-11-24T10:00 published", "2026-12-08T10:00 escalated", "2026-12-09T09:00 "))
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-d", steps, "count", "run", "outcome", "ended_at!="}, "outcome\tcount\nescalated\t1\npublished\t1\n"},
		{[]string{"-d", weeks, "count", "run", "started_at:week", "ended_at=", "started_at>=2w"}, "started_at:week\tcount\n2026-11-23\t0\n2026-11-30\t0\n2026-12-07\t1\n"},
		{[]string{"-d", weeks, "count", "run", "ended_at:week", "ended_at!="}, "ended_at:week\tcount\n2026-11-23\t1\n2026-11-30\t0\n2026-12-07\t1\n"},
		{[]string{"-d", weeks, "-wide", "count", "run", "started_at:week,outcome", "ended_at!=", "started_at>=1w"}, "started_at:week\tescalated\n2026-11-30\t0\n2026-12-07\t1\n"},
	} {
		if got := table(t, c.args...); got != c.want {
			t.Errorf("%v = %q", c.args, got)
		}
	}
}

// weeksDDL은 실행의 시작을 testNow(12월 9일 수요일) 앞의 여러 주에 흩어 놓는다. 시각은 이 기계의 시간대로 적는다.
func weeksDDL(runs ...string) string {
	ddl := journalDDL + "DELETE FROM steps; DELETE FROM runs;\n"
	for i, r := range runs {
		started, outcome, _ := strings.Cut(r, " ")
		at, err := time.ParseInLocation("2006-01-02T15:04", started, time.Local)
		if err != nil {
			panic(err)
		}
		ended := fmt.Sprint(at.Add(time.Minute).UnixMilli())
		if outcome == "" {
			ended = "NULL" // 결과가 없는 실행은 아직 돌고 있다
		}
		ddl += fmt.Sprintf("INSERT INTO runs (id, task_id, title, started_at, ended_at, outcome) VALUES (%d, 'T-%d', '가', %d, %s, '%s');\n",
			i+1, i+1, at.UnixMilli(), ended, outcome)
	}
	return ddl
}

// quiet는 사용법과 플래그 파서의 오류 줄을 버리는 표준 오류다. run의 결과와 오류만 보는 테스트가 쓴다.
func quiet() *errOut { return &errOut{w: io.Discard} }

// table은 명령을 돌려 찍힌 표를 돌려준다.
func table(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := run(args, &out, quiet(), testNow); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return out.String()
}

func TestCountGroupsByWeekAndDay(t *testing.T) {
	one := newJournal(t, weeksDDL(
		"2026-10-20T10:00 published",
		"2026-11-15T23:59 published", // 일요일의 끝은 11월 9일 주
		"2026-11-16T00:00 escalated", // 월요일의 처음은 11월 16일 주
		"2026-11-18T10:00 published",
		"2026-12-01T10:00 escalated",
		"2026-12-07T09:00 published",
		"2026-12-09T10:00 ", // 결과 없이 돌고 있는 실행. ended_at이 비어 있다
	))

	for _, c := range []struct {
		args []string
		want string
	}{
		// 28일 전은 11월 11일 수요일이다. 그날이 든 주부터 지금이 든 주까지, 실행이 없는 11월 23일 주도 0으로 나온다.
		{[]string{"run", "started_at:week", "started_at>=28d"},
			"started_at:week\tcount\n2026-11-09\t1\n2026-11-16\t2\n2026-11-23\t0\n2026-11-30\t1\n2026-12-07\t2\n"},
		// 다른 열과 함께 주면 결과에 나온 그 열의 값마다 주를 채운다. 주의 순서, 그 안에서 값의 순서다.
		{[]string{"run", "started_at:week,outcome", "started_at>=2026-11-16", "started_at<=2026-12-06"},
			"started_at:week\toutcome\tcount\n2026-11-16\tescalated\t1\n2026-11-16\tpublished\t1\n2026-11-23\tescalated\t0\n2026-11-23\tpublished\t0\n" +
				"2026-11-30\tescalated\t1\n2026-11-30\tpublished\t0\n"},
		{[]string{"run", "outcome,started_at:week", "outcome=published", "started_at>=2026-11-30"},
			"outcome\tstarted_at:week\tcount\npublished\t2026-11-30\t0\npublished\t2026-12-07\t1\n"},
		// 시작을 정한 조건이 없으면 실행이 있는 첫 주부터, 끝을 정한 조건이 없으면 지금이 든 주까지다.
		{[]string{"run", "started_at:week", "outcome=escalated"},
			"started_at:week\tcount\n2026-11-16\t1\n2026-11-23\t0\n2026-11-30\t1\n2026-12-07\t0\n"},
		{[]string{"run", "started_at:week", "started_at<2026-11-09"},
			"started_at:week\tcount\n2026-10-19\t1\n2026-10-26\t0\n2026-11-02\t0\n"},
		{[]string{"run", "started_at:week", "started_at>2026-11-22", "started_at<=2026-11-29"}, "started_at:week\tcount\n2026-11-23\t0\n"},
		// 다른 열의 값을 알 수 없으면 채울 줄이 없다.
		{[]string{"run", "started_at:week,outcome", "started_at>2026-11-22", "started_at<=2026-11-29"}, "started_at:week\toutcome\tcount\n"},
		{[]string{"run", "started_at:week", "outcome=없음"}, "started_at:week\tcount\n"},
		{[]string{"run", "started_at:day", "started_at>=2026-11-15", "started_at<=2026-11-18"},
			"started_at:day\tcount\n2026-11-15\t1\n2026-11-16\t1\n2026-11-17\t0\n2026-11-18\t1\n"},
		// 빈 시각은 빈 칸 한 줄로 세고 어느 주에도 넣지 않는다. 다른 속성에 건 시각 조건은 채울 구간을 정하지 않는다.
		{[]string{"run", "ended_at:week", "started_at>=2026-11-30"}, "ended_at:week\tcount\n\t1\n2026-11-30\t1\n2026-12-07\t1\n"},
		{[]string{"run", "ended_at:week,outcome", "started_at>=2026-12-07"}, "ended_at:week\toutcome\tcount\n\t\t1\n2026-12-07\tpublished\t1\n"},
		// 단위를 적지 않은 시각 속성은 전처럼 찍히는 값 그대로 센다.
		{[]string{"run", "started_at", "started_at>=2026-12-08"},
			"started_at\tcount\n" + time.Date(2026, 12, 9, 10, 0, 0, 0, time.Local).Format(time.RFC3339) + "\t1\n"},
	} {
		if got := table(t, append([]string{"-d", one, "count"}, c.args...)...); got != c.want {
			t.Errorf("count %v = %q", c.args, got)
		}
	}

	// 묶어 센 수의 합은 같은 조건의 list가 보여 주는 객체 수와 같다.
	var listed []objectJSON
	runJSON(t, &listed, "-d", one, "list", "run", "started_at>=28d")
	var counted []talliesJSON
	runJSON(t, &counted, "-d", one, "count", "run", "started_at:week,outcome", "started_at>=28d")
	total := 0
	for _, row := range counted {
		total += row.Count
	}
	if total != len(listed) || len(counted) != 15 || !slices.Equal(counted[0].Values, []string{"2026-11-09", ""}) {
		t.Errorf("합 = %d, list = %d줄, count = %+v", total, len(listed), counted)
	}

	for _, bad := range [][]string{
		{"run", "outcome:week"},
		{"run", "attempts:day"},
		{"run", "started_at:year"},
		{"run", "started_at:months"},
		{"run", "outcome:month"},
		{"run", "started_at:month,ended_at:day"},
		{"run", "started_at:"},
		{"run", "started_at:week:day"},
		{"run", "started_at:week,ended_at:day"},
		{"run", "nope:week"},
		{"task", "title:week"},
	} {
		var out bytes.Buffer
		if err := run(append([]string{"-json", "-d", one, "count"}, bad...), &out, quiet(), testNow); err == nil || out.Len() != 0 {
			t.Errorf("count %v = %q, 오류 = %v", bad, out.String(), err)
		}
	}
}

// -C는 프로젝트마다 따로 채우고, -sum은 합친 뒤에 채운다.
func TestCountGroupsAcrossProjects(t *testing.T) {
	root := newProjects(t)
	for name, ddl := range map[string]string{
		"alpha": weeksDDL("2026-11-24T10:00 published", "2026-12-08T10:00 published"),
		"beta":  weeksDDL("2026-11-17T10:00 escalated", "2026-12-08T10:00 escalated"),
	} {
		if err := os.Rename(newJournal(t, ddl), filepath.Join(root, name, ".factory", "journal.db")); err != nil {
			t.Fatal(err)
		}
	}
	summed := "started_at:week\toutcome\tcount\n2026-11-16\tescalated\t1\n2026-11-16\tpublished\t0\n2026-11-23\tescalated\t0\n2026-11-23\tpublished\t1\n" +
		"2026-11-30\tescalated\t0\n2026-11-30\tpublished\t0\n2026-12-07\tescalated\t1\n2026-12-07\tpublished\t1\n"

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-C", root, "count", "run", "started_at:week,outcome", "started_at>=2026-11-16"},
			"project\tstarted_at:week\toutcome\tcount\n" +
				"alpha\t2026-11-16\tpublished\t0\nalpha\t2026-11-23\tpublished\t1\nalpha\t2026-11-30\tpublished\t0\nalpha\t2026-12-07\tpublished\t1\n" +
				"beta\t2026-11-16\tescalated\t1\nbeta\t2026-11-23\tescalated\t0\nbeta\t2026-11-30\tescalated\t0\nbeta\t2026-12-07\tescalated\t1\n"},
		// 조건이 시작을 정하지 않으면 프로젝트마다 자기 첫 주부터다.
		{[]string{"-C", root, "count", "run", "started_at:week"},
			"project\tstarted_at:week\tcount\nalpha\t2026-11-23\t1\nalpha\t2026-11-30\t0\nalpha\t2026-12-07\t1\n" +
				"beta\t2026-11-16\t1\nbeta\t2026-11-23\t0\nbeta\t2026-11-30\t0\nbeta\t2026-12-07\t1\n"},
		// 합치면 모든 프로젝트에서 가장 앞선 주부터, 어느 프로젝트에든 나온 값마다 채운다.
		{[]string{"-C", root, "-sum", "count", "run", "started_at:week,outcome", "started_at>=2026-11-16"}, summed},
		{[]string{"-C", root, "-sum", "count", "run", "started_at:week,outcome"}, summed},
		{[]string{"-C", root, "-sum", "count", "run", "started_at:week", "started_at>=2026-11-30"}, "started_at:week\tcount\n2026-11-30\t0\n2026-12-07\t2\n"},
		{[]string{"-json", "-C", root, "-sum", "count", "run", "started_at:week", "started_at>=2026-11-30"},
			"[\n  {\n    \"value\": \"2026-11-30\",\n    \"count\": 0\n  },\n  {\n    \"value\": \"2026-12-07\",\n    \"count\": 2\n  }\n]\n"},
		{[]string{"-json", "-C", root, "count", "run", "started_at:day,outcome", "started_at>=2026-12-08", "started_at<=2026-12-08"},
			"[\n  {\n    \"project\": \"alpha\",\n    \"values\": [\n      \"2026-12-08\",\n      \"published\"\n    ],\n    \"count\": 1\n  },\n" +
				"  {\n    \"project\": \"beta\",\n    \"values\": [\n      \"2026-12-08\",\n      \"escalated\"\n    ],\n    \"count\": 1\n  }\n]\n"},
	} {
		if got := table(t, c.args...); got != c.want {
			t.Errorf("%v = %q", c.args, got)
		}
	}
}

// 날과 주는 달력의 날짜로 가른다. 서머타임이 바뀌는 날은 하루가 23시간이나 25시간이다 (TZ=America/Los_Angeles에서 2026년 3월 8일과 11월 1일).
func TestCountGroupsByCalendarDate(t *testing.T) {
	one := newJournal(t, weeksDDL("2026-03-08T00:30 published", "2026-03-08T23:30 published", "2026-03-09T00:30 published",
		"2026-10-31T12:00 published", "2026-11-01T00:30 published", "2026-11-01T23:30 published", "2026-11-02T00:30 published"))

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"started_at:day", "started_at>=2026-03-07", "started_at<=2026-03-10"},
			"started_at:day\tcount\n2026-03-07\t0\n2026-03-08\t2\n2026-03-09\t1\n2026-03-10\t0\n"},
		{[]string{"started_at:day", "started_at>=2026-10-31", "started_at<=2026-11-03"},
			"started_at:day\tcount\n2026-10-31\t1\n2026-11-01\t2\n2026-11-02\t1\n2026-11-03\t0\n"},
		{[]string{"started_at:week", "started_at>=2026-03-01", "started_at<=2026-03-15"},
			"started_at:week\tcount\n2026-02-23\t0\n2026-03-02\t2\n2026-03-09\t1\n"},
		{[]string{"started_at:week", "started_at>=2026-10-26", "started_at<=2026-11-08"}, "started_at:week\tcount\n2026-10-26\t3\n2026-11-02\t1\n"},
	} {
		if got := table(t, append([]string{"-d", one, "count", "run"}, c.args...)...); got != c.want {
			t.Errorf("count run %v = %q", c.args, got)
		}
	}
}

// 달은 길이가 달라도 1일에서 다음 1일까지다. 찍는 값은 그 달 1일의 날짜다.
func TestCountGroupsByMonth(t *testing.T) {
	one := newJournal(t, weeksDDL(
		"2025-12-31T23:59 published",
		"2026-01-01T00:00 published",
		"2026-01-31T23:59 escalated",
		"2026-02-28T23:59 published",
		"2026-03-01T00:00 published",
		"2026-04-30T23:59 escalated",
		"2026-06-01T00:00 published",
		"2026-12-09T10:00 ", // 결과 없이 돌고 있는 실행
	))

	for _, c := range []struct {
		args []string
		want string
	}{
		// 실행이 없는 5월도 0으로 나온다. 조건의 가운데 날짜는 그 날이 든 달부터 채운다.
		{[]string{"count", "run", "started_at:month", "started_at>=2025-12-15", "started_at<=2026-06-30"},
			"started_at:month\tcount\n2025-12-01\t1\n2026-01-01\t2\n2026-02-01\t1\n2026-03-01\t1\n2026-04-01\t1\n2026-05-01\t0\n2026-06-01\t1\n"},
		{[]string{"count", "run", "started_at:month", "started_at>=2026-02-01", "started_at<2026-03-01"}, "started_at:month\tcount\n2026-02-01\t1\n"},
		// 끝을 정한 조건이 없으면 지금(12월 9일)이 든 달까지다.
		{[]string{"count", "run", "started_at:month", "started_at>=2026-09-01"},
			"started_at:month\tcount\n2026-09-01\t0\n2026-10-01\t0\n2026-11-01\t0\n2026-12-01\t1\n"},
		{[]string{"count", "run", "started_at:month,outcome", "started_at>=2026-01-01", "started_at<=2026-03-31"},
			"started_at:month\toutcome\tcount\n2026-01-01\tescalated\t1\n2026-01-01\tpublished\t1\n2026-02-01\tescalated\t0\n2026-02-01\tpublished\t1\n" +
				"2026-03-01\tescalated\t0\n2026-03-01\tpublished\t1\n"},
		// 빈 시각은 빈 칸 한 줄이다. 다른 속성에 건 조건은 구간을 정하지 않아 ended_at의 첫 달부터 지금이 든 달까지다.
		{[]string{"count", "run", "ended_at:month", "started_at>=2026-10-01"}, "ended_at:month\tcount\n\t1\n"},
		{[]string{"count", "run", "ended_at:month", "started_at>=2026-06-01", "ended_at<=2026-07-31"}, "ended_at:month\tcount\n2026-06-01\t1\n2026-07-01\t0\n"},
		// 주의 수와 함께 쓰면 그 월요일(11월 9일)이 든 달부터다.
		{[]string{"count", "run", "started_at:month", "started_at>=4w"}, "started_at:month\tcount\n2026-11-01\t0\n2026-12-01\t1\n"},
		// 찍힌 값을 조건에 그대로 쓰면 그 달의 객체가 나온다.
		{[]string{"count", "run", "outcome", "started_at>=2026-01-01", "started_at<2026-02-01"}, "outcome\tcount\nescalated\t1\npublished\t1\n"},
	} {
		if got := table(t, append([]string{"-d", one}, c.args...)...); got != c.want {
			t.Errorf("%v = %q", c.args, got)
		}
	}

	// 조건 없이 세면 첫 달부터 지금이 든 달까지 열세 줄이고 수의 합은 실행의 수다.
	var counted []tallyJSON
	runJSON(t, &counted, "-d", one, "count", "run", "started_at:month")
	total := 0
	for _, row := range counted {
		total += row.Count
	}
	if len(counted) != 13 || counted[0].Value != "2025-12-01" || counted[12].Value != "2026-12-01" || total != 8 {
		t.Errorf("달마다 = %+v", counted)
	}

	// -sum은 프로젝트를 합친 뒤에 달을 채운다.
	root := newProjects(t)
	for name, ddl := range map[string]string{
		"alpha": weeksDDL("2026-10-31T23:59 published"),
		"beta":  weeksDDL("2026-08-01T00:00 escalated", "2026-12-01T00:00 escalated"),
	} {
		if err := os.Rename(newJournal(t, ddl), filepath.Join(root, name, ".factory", "journal.db")); err != nil {
			t.Fatal(err)
		}
	}
	want := "started_at:month\tcount\n2026-08-01\t1\n2026-09-01\t0\n2026-10-01\t1\n2026-11-01\t0\n2026-12-01\t1\n"
	if got := table(t, "-C", root, "-sum", "count", "run", "started_at:month"); got != want {
		t.Errorf("-sum = %q", got)
	}
}

// -wide는 마지막 열의 값을 칸으로 펼친다. 수는 펼치지 않은 count와 같다.
func TestCountWide(t *testing.T) {
	root := newProjects(t)
	for name, ddl := range map[string]string{
		"alpha": weeksDDL("2026-11-24T10:00 published", "2026-12-08T10:00 published", "2026-12-09T09:00 published"),
		"beta":  weeksDDL("2026-11-17T10:00 escalated", "2026-12-08T10:00 published", "2026-12-09T10:00 "),
	} {
		if err := os.Rename(newJournal(t, ddl), filepath.Join(root, name, ".factory", "journal.db")); err != nil {
			t.Fatal(err)
		}
	}
	beta := filepath.Join(root, "beta", ".factory", "journal.db")
	steps := newJournal(t, journalDDL)

	for _, c := range []struct {
		args []string
		want string
	}{
		// 주마다 한 줄이다. 짝이 없는 칸은 0이고 칸은 값의 순서다. 값이 빈 글자면 머리줄의 그 칸도 비어 있다.
		{[]string{"-C", root, "-sum", "-wide", "count", "run", "started_at:week,outcome", "started_at>=2w"},
			"started_at:week\t\tpublished\n2026-11-23\t0\t1\n2026-11-30\t0\t0\n2026-12-07\t1\t3\n"},
		{[]string{"-C", root, "-sum", "-wide", "count", "run", "started_at:week,outcome", "started_at>=4w", "started_at<0w"},
			"started_at:week\tescalated\tpublished\n2026-11-09\t0\t0\n2026-11-16\t1\t0\n2026-11-23\t0\t1\n2026-11-30\t0\t0\n"},
		// -C는 프로젝트마다 줄을 내고 칸은 모든 프로젝트에 나온 값이다.
		{[]string{"-C", root, "-wide", "count", "run", "started_at:week,outcome", "started_at>=1w", "started_at<=2026-12-08"},
			"project\tstarted_at:week\tpublished\nalpha\t2026-11-30\t0\nalpha\t2026-12-07\t1\nbeta\t2026-11-30\t0\nbeta\t2026-12-07\t1\n"},
		{[]string{"-C", root, "-wide", "count", "run", "started_at:week,outcome", "started_at>=3w", "started_at<1w"},
			"project\tstarted_at:week\tescalated\tpublished\nalpha\t2026-11-16\t0\t0\nalpha\t2026-11-23\t0\t1\nbeta\t2026-11-16\t1\t0\nbeta\t2026-11-23\t0\t0\n"},
		{[]string{"-d", beta, "-wide", "count", "run", "started_at:month,outcome"}, "started_at:month\t\tescalated\tpublished\n2026-11-01\t0\t1\t0\n2026-12-01\t1\t0\t1\n"},
		// 앞에 쓴 열이 줄이 된다. 결과마다 한 줄에 주별 칸이다.
		{[]string{"-d", beta, "-wide", "count", "run", "outcome,started_at:week", "started_at>=2026-11-16", "started_at<=2026-11-29"},
			"outcome\t2026-11-16\t2026-11-23\nescalated\t1\t0\n"},
		// 묶지 않은 열도 펼친다. 줄은 나머지 값의 순서다.
		{[]string{"-d", steps, "-wide", "count", "step", "name,ok"}, "name\t0\t1\nagent\t1\t1\nverify\t0\t1\n"},
		{[]string{"-d", steps, "-wide", "count", "step", "run_id,name,ok"}, "run_id\tname\t0\t1\n2\tagent\t0\t1\n2\tverify\t0\t1\n3\tagent\t1\t0\n"},
		// 맞는 객체가 없으면 칸이 없다.
		{[]string{"-d", steps, "-wide", "count", "step", "name,ok", "name=없음"}, "name\n"},
	} {
		if got := table(t, c.args...); got != c.want {
			t.Errorf("%v = %q", c.args, got)
		}
	}

	// 펼친 표의 칸마다 수는 같은 명령의 펼치지 않은 count와 같다. 그 프로젝트에 나오지 않은 값의 칸만 더 있고 모두 0이다.
	var long []talliesJSON
	runJSON(t, &long, "-C", root, "count", "run", "started_at:week,outcome")
	lines := strings.Split(strings.TrimSuffix(table(t, "-C", root, "-wide", "count", "run", "started_at:week,outcome"), "\n"), "\n")
	heads := strings.Split(lines[0], "\t")[2:]
	cells := map[string]string{}
	for _, line := range lines[1:] {
		f := strings.Split(line, "\t")
		for i, head := range heads {
			cells[f[0]+" "+f[1]+" "+head] = f[2+i]
		}
	}
	if len(long) != 15 || len(cells) != 21 {
		t.Errorf("펼친 칸 %d개, 펼치지 않은 줄 %d개", len(cells), len(long))
	}
	for _, row := range long {
		cell := row.Project + " " + row.Values[0] + " " + row.Values[1]
		if cells[cell] != fmt.Sprint(row.Count) {
			t.Errorf("%+v의 칸 = %q", row, cells[cell])
		}
		delete(cells, cell)
	}
	for cell, count := range cells {
		if count != "0" {
			t.Errorf("펼치지 않은 count에 없는 칸 %q = %s", cell, count)
		}
	}

	for _, bad := range [][]string{
		{"-d", steps, "-wide", "count", "step", "name"},
		{"-json", "-d", steps, "-wide", "count", "step", "name,ok"},
		{"-d", steps, "-wide", "list", "step"},
		{"-d", steps, "-wide", "show", "run", "1"},
		{"-d", steps, "-wide", "check"},
		{"-wide", "types"},
		{"-d", steps, "-wide", "count", "step", "name,nope"},
	} {
		var out bytes.Buffer
		if err := run(bad, &out, quiet(), testNow); err == nil || out.Len() != 0 {
			t.Errorf("%v = %q, 오류 = %v", bad, out.String(), err)
		}
	}
}

// -share는 펼친 표의 칸을 그 줄의 합에 대한 백분율로 낸다. 합은 total 칸이고 나머지 열 바로 뒤에 온다.
func TestCountShare(t *testing.T) {
	root := newProjects(t)
	for name, ddl := range map[string]string{
		"alpha": weeksDDL("2026-11-24T10:00 published", "2026-12-08T10:00 published", "2026-12-09T09:00 published"),
		"beta":  weeksDDL("2026-11-17T10:00 escalated", "2026-12-08T10:00 published", "2026-12-09T10:00 escalated", "2026-12-09T11:00 "),
	} {
		if err := os.Rename(newJournal(t, ddl), filepath.Join(root, name, ".factory", "journal.db")); err != nil {
			t.Fatal(err)
		}
	}
	steps := newJournal(t, journalDDL)
	weeks := newJournal(t, weeksDDL("2026-11-24T10:00 published", "2026-12-08T10:00 escalated", "2026-12-09T09:00 published"))

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-d", steps, "-share", "count", "step", "name,ok"}, "name\ttotal\t0\t1\nagent\t2\t50%\t50%\nverify\t1\t0%\t100%\n"},
		// 합이 0인 줄은 total이 0이고 백분율 칸은 빈 칸이다. 줄은 빠지지 않는다.
		{[]string{"-d", weeks, "-share", "count", "run", "started_at:week,outcome", "started_at>=2w"},
			"started_at:week\ttotal\tescalated\tpublished\n2026-11-23\t1\t0%\t100%\n2026-11-30\t0\t\t\n2026-12-07\t2\t50%\t50%\n"},
		// 백분율은 정수로 반올림한다. 한 줄의 합이 100이 아닐 수 있다.
		{[]string{"-d", filepath.Join(root, "beta", ".factory", "journal.db"), "-share", "count", "run", "task_id,outcome"},
			"task_id\ttotal\t\tescalated\tpublished\nT-1\t1\t0%\t100%\t0%\nT-2\t1\t0%\t0%\t100%\nT-3\t1\t0%\t100%\t0%\nT-4\t1\t100%\t0%\t0%\n"},
		{[]string{"-C", root, "-sum", "-share", "count", "run", "started_at:week,outcome", "started_at>=0w"},
			"started_at:week\ttotal\t\tescalated\tpublished\n2026-12-07\t5\t20%\t20%\t60%\n"},
		{[]string{"-C", root, "-share", "count", "run", "started_at:week,outcome", "started_at>=0w"},
			"project\tstarted_at:week\ttotal\t\tescalated\tpublished\nalpha\t2026-12-07\t2\t0%\t0%\t100%\nbeta\t2026-12-07\t3\t33%\t33%\t33%\n"},
	} {
		if got := table(t, c.args...); got != c.want {
			t.Errorf("%v = %q", c.args, got)
		}
	}

	// 칸마다 total × 백분율은 같은 명령의 -wide 칸과 반올림 범위 안에서 같다.
	for _, args := range [][]string{
		{"-C", root, "count", "run", "started_at:week,outcome"},
		{"-C", root, "-sum", "count", "run", "started_at:week,outcome"},
		{"-C", root, "-sum", "count", "run", "outcome,started_at:week"},
	} {
		lead := 1
		if args[2] != "-sum" {
			lead = 2
		}
		wide := strings.Split(strings.TrimSuffix(table(t, append([]string{"-wide"}, args...)...), "\n"), "\n")
		share := strings.Split(strings.TrimSuffix(table(t, append([]string{"-share"}, args...)...), "\n"), "\n")
		if len(wide) != len(share) || len(wide) < 3 {
			t.Fatalf("%v: -wide %d줄, -share %d줄", args, len(wide), len(share))
		}
		for i := range wide {
			w, s := strings.Split(wide[i], "\t"), strings.Split(share[i], "\t")
			if !slices.Equal(w[:lead], s[:lead]) || len(s) != len(w)+1 {
				t.Fatalf("%v의 %d줄: -wide %q, -share %q", args, i, wide[i], share[i])
			}
			if i == 0 {
				if s[lead] != "total" || !slices.Equal(w[lead:], s[lead+1:]) {
					t.Errorf("%v의 머리줄: -wide %q, -share %q", args, wide[i], share[i])
				}
				continue
			}
			total, err := strconv.Atoi(s[lead])
			if err != nil {
				t.Fatalf("%v의 %d줄: %v", args, i, err)
			}
			sum := 0
			for j, cell := range w[lead:] {
				n, err := strconv.Atoi(cell)
				if err != nil {
					t.Fatalf("%v의 %d줄: %v", args, i, err)
				}
				sum += n
				if total == 0 {
					if s[lead+1+j] != "" {
						t.Errorf("%v의 %d줄: 합이 0인데 칸 %q", args, i, s[lead+1+j])
					}
					continue
				}
				pct, err := strconv.Atoi(strings.TrimSuffix(s[lead+1+j], "%"))
				if err != nil || !strings.HasSuffix(s[lead+1+j], "%") || 200*n < total*(2*pct-1) || 200*n > total*(2*pct+1) {
					t.Errorf("%v의 %d줄: 수 %d, 합 %d, 칸 %q", args, i, n, total, s[lead+1+j])
				}
			}
			if sum != total {
				t.Errorf("%v의 %d줄: -wide 칸의 합 %d, total %d", args, i, sum, total)
			}
		}
	}

	for _, bad := range [][]string{
		{"-d", steps, "-share", "count", "step", "name"},
		{"-json", "-d", steps, "-share", "count", "step", "name,ok"},
		{"-d", steps, "-share", "-wide", "count", "step", "name,ok"},
		{"-d", steps, "-share", "list", "step"},
		{"-d", steps, "-share", "show", "run", "1"},
		{"-d", steps, "-share", "check"},
		{"-share", "types"},
		{"-d", steps, "-share", "count", "step", "name,nope"},
	} {
		var out bytes.Buffer
		if err := run(bad, &out, quiet(), testNow); err == nil || out.Len() != 0 {
			t.Errorf("%v = %q, 오류 = %v", bad, out.String(), err)
		}
	}
}

// -stat은 줄마다 count 뒤에 숫자 속성의 최소, 중앙값, 최대, 합을 낸다.
func TestCountStat(t *testing.T) {
	one := newJournal(t, journalDDL)
	even := newJournal(t, journalDDL+"UPDATE runs SET attempts = 2 WHERE id = 1;")
	weeks := newJournal(t, weeksDDL("2026-11-24T10:00 published", "2026-12-08T10:00 published"))
	root := newProjects(t)
	head := "\tcount\tmin\tmedian\tmax\ttotal\n"

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-d", one, "-stat", "attempts", "count", "run", "task_id"}, "task_id" + head + "T-1\t2\t1\t2\t3\t4\nT-2\t1\t0\t0\t0\t0\n"},
		// 값이 짝수 개면 중앙값은 가운데 둘의 평균이다.
		{[]string{"-d", even, "-stat", "attempts", "count", "run", "task_id"}, "task_id" + head + "T-1\t2\t1\t1.5\t2\t3\nT-2\t1\t0\t0\t0\t0\n"},
		// 객체가 없는 묶음은 count가 0이고 네 칸은 빈 칸이다.
		{[]string{"-d", weeks, "-stat", "attempts", "count", "run", "started_at:week", "started_at>=2w"},
			"started_at:week" + head + "2026-11-23\t1\t0\t0\t0\t0\n2026-11-30\t0\t\t\t\t\n2026-12-07\t1\t0\t0\t0\t0\n"},
		// -sum은 모든 프로젝트의 값을 모은 뒤에 요약한다.
		{[]string{"-C", root, "-sum", "-stat", "attempts", "count", "run", "task_id"}, "task_id" + head + "T-1\t4\t1\t2\t3\t8\nT-2\t2\t0\t0\t0\t0\n"},
		{[]string{"-C", root, "-stat", "attempts", "count", "run", "task_id", "outcome!="},
			"project\ttask_id" + head + "alpha\tT-1\t2\t1\t2\t3\t4\nbeta\tT-1\t2\t1\t2\t3\t4\n"},
		{[]string{"-d", one, "-stat", "attempt", "count", "step", "run_id,name"}, "run_id\tname" + head + "2\tagent\t1\t1\t1\t1\t1\n2\tverify\t1\t1\t1\t1\t1\n3\tagent\t1\t1\t1\t1\t1\n"},
	} {
		if got := table(t, c.args...); got != c.want {
			t.Errorf("%v = %q", c.args, got)
		}
	}

	// -json은 원소에 네 값을 숫자로 더한다. 값이 없는 묶음은 null이다.
	var out bytes.Buffer
	if err := run([]string{"-json", "-d", weeks, "-stat", "attempts", "count", "run", "started_at:week", "started_at>=2w"}, &out, quiet(), testNow); err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 3 {
		t.Fatalf("-json = %s, 오류 = %v", out.String(), err)
	}
	for i, want := range []any{0.0, nil, 0.0} {
		for _, k := range []string{"min", "median", "max", "total"} {
			if v, ok := rows[i][k]; !ok || v != want {
				t.Errorf("%d번째 원소의 %s = %v (%v)", i, k, v, ok)
			}
		}
	}
	out.Reset()
	if err := run([]string{"-json", "-d", even, "-stat", "attempts", "count", "run", "task_id,outcome"}, &out, quiet(), testNow); err != nil {
		t.Fatal(err)
	}
	rows = nil
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 3 || rows[0]["median"] != 2.0 || rows[0]["total"] != 2.0 {
		t.Errorf("-json = %s, 오류 = %v", out.String(), err)
	}
	// -stat을 주지 않은 -json에는 네 키가 없다.
	out.Reset()
	if err := run([]string{"-json", "-d", one, "count", "run", "task_id"}, &out, quiet(), testNow); err != nil || strings.Contains(out.String(), "median") {
		t.Errorf("-stat 없는 -json = %s, 오류 = %v", out.String(), err)
	}

	for _, bad := range [][]string{
		{"-d", one, "-stat", "bug", "count", "run", "outcome"},
		{"-d", one, "-stat", "nope", "count", "run", "outcome"},
		{"-d", one, "-stat", "attempts", "list", "run"},
		{"-d", one, "-stat", "attempts", "show", "run", "1"},
		{"-d", one, "-stat", "attempts", "-wide", "count", "run", "task_id,outcome"},
		{"-d", one, "-stat", "attempts", "-share", "count", "run", "task_id,outcome"},
		{"-d", one, "-stat", "attempt", "count", "run", "outcome"},
	} {
		if err := run(bad, new(bytes.Buffer), quiet(), testNow); err == nil {
			t.Errorf("%v에 오류가 없음", bad)
		}
	}
	err := run([]string{"-d", one, "-stat", "bug", "count", "run", "outcome"}, new(bytes.Buffer), quiet(), testNow)
	if err == nil || !strings.Contains(err.Error(), "-stat은 숫자 속성(attempts, cost_micros)에만 씁니다") {
		t.Errorf("숫자 속성이 아닌 -stat의 오류 = %v", err)
	}
}

// -stat <시각 속성>-<시각 속성>:<단위>는 앞 시각에서 뒤 시각을 뺀 길이를 그 단위로 요약한다. 어느 한쪽이 빈 객체는 count에만 든다.
func TestCountStatBetweenTimes(t *testing.T) {
	one := newJournal(t, journalDDL)
	settled := newJournal(t, journalDDL+"UPDATE runs SET settled = 'merged', settled_at = 5404000 WHERE id = 2;")
	weeks := newJournal(t, weeksDDL("2026-11-24T10:00 published", "2026-12-08T10:00 escalated", "2026-12-09T09:00 "))
	root := newProjects(t)
	head := "\tcount\tmin\tmedian\tmax\ttotal\n"

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-d", one, "-stat", "ended_at-started_at:s", "count", "run", "outcome"},
			"outcome" + head + "\t1\t\t\t\t\nescalated\t1\t1\t1\t1\t1\npublished\t1\t1\t1\t1\t1\n"},
		// 소수는 첫째 자리까지다. 결말이 빈 실행은 settled_at이 비어 요약에서 빠진다.
		{[]string{"-d", settled, "-stat", "settled_at-ended_at:h", "count", "run", "settled"},
			"settled" + head + "\t2\t\t\t\t\nmerged\t1\t1.5\t1.5\t1.5\t1.5\n"},
		{[]string{"-d", settled, "-stat", "settled_at-started_at:m", "count", "run", "settled"},
			"settled" + head + "\t2\t\t\t\t\nmerged\t1\t90\t90\t90\t90\n"},
		{[]string{"-d", settled, "-stat", "settled_at-ended_at:d", "count", "run", "settled", "settled=merged"},
			"settled" + head + "merged\t1\t0.1\t0.1\t0.1\t0.1\n"},
		// 음수도 그대로 둔다.
		{[]string{"-d", one, "-stat", "started_at-ended_at:s", "count", "run", "task_id"},
			"task_id" + head + "T-1\t2\t-1\t-1\t-1\t-2\nT-2\t1\t\t\t\t\n"},
		// 묶은 열과 조건, -C, -sum과 함께 쓴다.
		{[]string{"-d", weeks, "-stat", "ended_at-started_at:m", "count", "run", "started_at:week", "started_at>=2w"},
			"started_at:week" + head + "2026-11-23\t1\t1\t1\t1\t1\n2026-11-30\t0\t\t\t\t\n2026-12-07\t2\t1\t1\t1\t1\n"},
		{[]string{"-C", root, "-stat", "ended_at-started_at:s", "count", "run", "outcome", "outcome!="},
			"project\toutcome" + head + "alpha\tescalated\t1\t1\t1\t1\t1\nalpha\tpublished\t1\t1\t1\t1\t1\nbeta\tescalated\t1\t1\t1\t1\t1\nbeta\tpublished\t1\t1\t1\t1\t1\n"},
		{[]string{"-C", root, "-sum", "-stat", "ended_at-started_at:s", "count", "run", "outcome"},
			"outcome" + head + "\t2\t\t\t\t\nescalated\t2\t1\t1\t1\t2\npublished\t2\t1\t1\t1\t2\n"},
	} {
		if got := table(t, c.args...); got != c.want {
			t.Errorf("%v = %q", c.args, got)
		}
	}

	var rows []map[string]any
	runJSON(t, &rows, "-d", settled, "-stat", "settled_at-ended_at:h", "count", "run", "settled")
	if len(rows) != 2 || rows[0]["median"] != nil || rows[1]["value"] != "merged" || rows[1]["median"] != 1.5 || rows[1]["total"] != 1.5 {
		t.Errorf("-json = %v", rows)
	}

	for _, spec := range []string{"settled_at-ended_at", "settled_at-ended_at:w", "attempts-ended_at:h", "settled_at-nope:h", "settled_at-:h", "-ended_at:h", "settled_at:h"} {
		if err := run([]string{"-d", one, "-stat", spec, "count", "run", "outcome"}, new(bytes.Buffer), quiet(), testNow); err == nil || !strings.Contains(err.Error(), spec) {
			t.Errorf("-stat %s의 오류 = %v", spec, err)
		}
	}
}

// schemaWith는 schema.yaml에서 짝마다 앞 글자를 뒤 글자로 바꾼 사본을 만들고 그 경로를 돌려준다.
func schemaWith(t *testing.T, oldNew ...string) string {
	t.Helper()
	data, err := os.ReadFile("schema.yaml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for i := 0; i+1 < len(oldNew); i += 2 {
		if !strings.Contains(text, oldNew[i]) {
			t.Fatalf("schema.yaml에 %q가 없음", oldNew[i])
		}
		text = strings.Replace(text, oldNew[i], oldNew[i+1], 1)
	}
	path := filepath.Join(t.TempDir(), "schema.yaml")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// 팩토리가 더한 열을 스키마가 아직 읽지 않으면 check가 알리고 종료 코드는 그대로다.
func TestCheckNoticesUnreadColumns(t *testing.T) {
	added := "ALTER TABLE runs ADD COLUMN review_url TEXT NOT NULL DEFAULT ''; ALTER TABLE steps ADD COLUMN queued_at INTEGER NOT NULL DEFAULT 0;"
	if got := table(t, "-d", newJournal(t, journalDDL), "check"); got != "스키마와 저널이 맞습니다\n" {
		t.Errorf("열을 더하지 않은 저널 = %q", got)
	}
	want := "알림: 표 runs, 열 review_url: 어느 객체의 key나 속성도 아닙니다\n" +
		"알림: 표 steps, 열 queued_at: 어느 객체의 key나 속성도 아닙니다\n" +
		"스키마와 저널이 맞습니다\n"
	if got := table(t, "-d", newJournal(t, journalDDL+added), "check"); got != want {
		t.Errorf("열을 더한 저널 = %q", got)
	}

	root := newProjects(t)
	db, err := sql.Open("sqlite", filepath.Join(root, "beta", ".factory", "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(added); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	want = "alpha\t스키마와 저널이 맞습니다\n" +
		"beta\t알림: 표 runs, 열 review_url: 어느 객체의 key나 속성도 아닙니다\n" +
		"beta\t알림: 표 steps, 열 queued_at: 어느 객체의 key나 속성도 아닙니다\n" +
		"beta\t스키마와 저널이 맞습니다\n"
	if got := table(t, "-C", root, "check"); got != want {
		t.Errorf("-C = %q", got)
	}

	// 오류가 있어도 알림을 먼저 찍고 종료 코드는 1이다. 읽다가 실패한 객체의 표(runs)는 알림에서 빠진다.
	var out bytes.Buffer
	err = run([]string{"-d", newJournal(t, journalDDL+added+"ALTER TABLE runs DROP COLUMN merged_head;"), "check"}, &out, quiet(), testNow)
	if err == nil || !strings.Contains(err.Error(), "merged_head") {
		t.Errorf("오류 = %v", err)
	}
	if want := "알림: 표 steps, 열 queued_at: 어느 객체의 key나 속성도 아닙니다\n"; out.String() != want {
		t.Errorf("오류가 있는 저널 = %q", out.String())
	}
}

// 이름이 _at으로 끝나는 정수 열을 속성으로 읽으면서 times에 적지 않으면 check가 알린다.
func TestCheckNoticesTimeLikeColumn(t *testing.T) {
	// ended_at을 쓰는 계산 속성과 조건 묶음도 함께 뺀다. times에 없는 속성으로는 계산 속성과 시각 조건을 적지 못한다.
	path := schemaWith(t, "times: [settled_at, reminded_at, merged_at, reverted_at, started_at, ended_at]", "times: [settled_at, reminded_at, merged_at, reverted_at, started_at]",
		"      run_m: ended_at-started_at:m\n      review_h: settled_at-ended_at:h\n", "",
		"      stale: [outcome=published, settled_at=, 'ended_at<3d']    # 그 가운데 올린 지 3일이 넘은 것\n", "")
	want := "알림: 객체 run, 속성 ended_at: 이름이 _at으로 끝나는 정수 열인데 times에 없습니다\n스키마와 저널이 맞습니다\n"
	if got := table(t, "-s", path, "-d", newJournal(t, journalDDL), "check"); got != want {
		t.Errorf("check = %q", got)
	}
	// 글자 열이면 times에 적으라고 알리지 않는다. 적으면 check가 오류를 낸다.
	text := strings.Replace(journalDDL, "ended_at INTEGER,", "ended_at TEXT,", 1)
	if got := table(t, "-s", path, "-d", newJournal(t, text), "check"); got != "스키마와 저널이 맞습니다\n" {
		t.Errorf("글자 열 = %q", got)
	}
}

// writeSchema는 text를 스키마 파일로 쓰고 그 경로를 돌려준다.
func writeSchema(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "schema.yaml")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// types는 객체 줄 아래에 설명이 있는 key와 속성마다 한 줄을 key, properties 순서로 낸다.
func TestTypesPrintsDescriptions(t *testing.T) {
	path := writeSchema(t, "objects:\n  a: {table: runs, key: id, properties: [x, y], descriptions: {y: 와이, id: 행 번호}}\n  b: {table: steps, key: id, properties: [x]}\n")
	if got, want := table(t, "-s", path, "types"), "a\truns.id\tx, y\n  id: 행 번호\n  y: 와이\nb\tsteps.id\tx\n"; got != want {
		t.Errorf("types = %q", got)
	}
	got := table(t, "types")
	for _, want := range []string{
		"\n  cost_micros: 비용. 미국 달러 × 1,000,000의 정수이고 그 실행의 단계 비용 합. 적기 전의 행은 0\n",
		"\n  settled_at: poll이 결말을 확인한 때. 실제로 병합된 때보다 poll 주기만큼 늦을 수 있음\n",
		"task\truns.task_id\ttitle\ncheck --task--> task\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("schema.yaml의 types에 %q가 없음:\n%s", want, got)
		}
	}
	// 설명은 types에만 나온다.
	if got := table(t, "-d", newJournal(t, journalDDL), "show", "run", "2"); strings.Contains(got, "미국 달러") {
		t.Errorf("show에 설명이 나옴:\n%s", got)
	}
}

func TestLoadSchemaRejectsBadDescriptions(t *testing.T) {
	for name, text := range map[string]string{
		"속성에 없는 이름": "objects:\n  a: {table: runs, key: id, properties: [x], descriptions: {nope: 없음}}\n",
		"두 줄 설명":    "objects:\n  a: {table: runs, key: id, properties: [x], descriptions: {x: \"첫 줄\\n둘째 줄\"}}\n",
	} {
		if _, err := LoadSchema(writeSchema(t, text)); err == nil || !strings.Contains(err.Error(), "descriptions") {
			t.Errorf("%s: 오류 = %v", name, err)
		}
	}
}

// 이름 앞에 종류와 .을 붙인 조건은 링크로 이어진 그 종류의 객체에 건다. 링크의 방향은 어느 쪽이어도 된다.
func TestListFiltersByLinkedObject(t *testing.T) {
	store := open(t, journalDDL)
	for _, c := range []struct {
		typ        string
		conditions []string
		want       []string
	}{
		// 이 객체가 가리키는 쪽
		{"run", []string{"task.title=다른 일감"}, []string{"3"}},
		{"check", []string{"task.title=다른 일감"}, []string{"테스트"}},
		{"step", []string{"run.outcome=published"}, []string{"1", "2"}},
		// 이 객체를 가리키는 쪽
		{"task", []string{"run.outcome=escalated"}, []string{"T-1"}},
		{"task", []string{"check.name=테스트"}, []string{"T-2"}},
		{"run", []string{"step.ok=0"}, []string{"3"}},
		{"run", []string{"step.name=agent", "outcome=published"}, []string{"2"}},
		// 이어진 객체의 시각과 숫자도 같은 규칙으로 견준다
		{"run", []string{"step.started_at<2000-01-01", "step.attempt>=1"}, []string{"2", "3"}},
		{"task", []string{"run.outcome=nope"}, nil},
	} {
		items, err := store.List(c.typ, c.conditions...)
		if err != nil || !slices.Equal(keys(items), c.want) {
			t.Errorf("list %s %v = %v, 오류 = %v", c.typ, c.conditions, keys(items), err)
		}
	}
	if got, want := table(t, "-d", newJournal(t, journalDDL), "count", "run", "outcome", "step.name=agent"), "outcome\tcount\n\t1\npublished\t1\n"; got != want {
		t.Errorf("count = %q", got)
	}
	// 값에 든 .은 링크로 읽지 않는다.
	if items, err := store.List("run", "url=https://example.test/pull/1"); err != nil || !slices.Equal(keys(items), []string{"2"}) {
		t.Errorf("값에 .이 든 조건 = %v, 오류 = %v", keys(items), err)
	}
}

// 같은 종류에 건 조건은 이어진 객체 하나가 모두 맞아야 한다. 실행 3은 verify가 통과했고 실패한 것은 agent다.
func TestLinkedConditionsShareOneObject(t *testing.T) {
	store := open(t, journalDDL+"INSERT INTO steps (id, run_id, attempt, name, ok, detail, started_at, ended_at) VALUES (4, 3, 1, 'verify', 1, '', 5100, 5200);")
	for _, c := range []struct {
		conditions []string
		want       []string
	}{
		{[]string{"step.name=verify", "step.ok=0"}, nil},
		{[]string{"step.name=verify", "step.ok=1"}, []string{"2", "3"}},
		{[]string{"step.name=agent", "step.ok=0"}, []string{"3"}},
	} {
		items, err := store.List("run", c.conditions...)
		if err != nil || !slices.Equal(keys(items), c.want) {
			t.Errorf("list run %v = %v, 오류 = %v", c.conditions, keys(items), err)
		}
	}
}

// 이어진 객체의 시각 조건은 count가 0을 채울 구간을 바꾸지 않는다.
func TestLinkedTimeConditionKeepsCountRange(t *testing.T) {
	path := newJournal(t, weeksDDL("2026-11-24T10:00 published", "2026-12-08T10:00 published")+
		"INSERT INTO steps (id, run_id, attempt, name, ok, detail, started_at, ended_at) VALUES (1, 1, 1, 'agent', 1, '', 1000, 2000), (2, 2, 1, 'agent', 1, '', 1000, 2000);")
	want := table(t, "-d", path, "count", "run", "started_at:week")
	if want != "started_at:week\tcount\n2026-11-23\t1\n2026-11-30\t0\n2026-12-07\t1\n" {
		t.Fatalf("링크 조건 없이 = %q", want)
	}
	if got := table(t, "-d", path, "count", "run", "started_at:week", "step.started_at<2026-01-01"); got != want {
		t.Errorf("링크 조건과 함께 = %q", got)
	}
}

func TestLinkedConditionErrors(t *testing.T) {
	store := open(t, journalDDL)
	for _, c := range []struct {
		typ, condition, want string
	}{
		{"task", "step.ok=0", `조건 "step.ok=0": step는 task와 링크로 이어진 종류가 아닙니다 (check, run)`},
		{"run", "nope.ok=0", `조건 "nope.ok=0": nope는 run와 링크로 이어진 종류가 아닙니다 (context, shadow_merge, step, task)`},
		{"task", "run.step.ok=0", `조건 "run.step.ok=0": 링크는 한 번만 건넙니다`},
		{"task", "run.nope=1", `조건 "run.nope=1": run의 조건 "nope=1"를 읽을 수 없습니다`},
		{"run", "task.task_id>=T-1", `조건 "task.task_id>=T-1": task의 조건 "task_id>=T-1": >=는 시각 속성과 숫자 속성()에만 씁니다`},
	} {
		if _, err := store.List(c.typ, c.condition); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("list %s %s 오류 = %v", c.typ, c.condition, err)
		}
	}
	// count의 열 자리는 링크를 건너는 이름을 받지 않는다.
	if _, err := store.Count("task", "run.outcome"); err == nil {
		t.Error("count의 열에 링크를 건너는 이름을 줬는데 오류가 없음")
	}
}

// 파생 속성은 이 객체를 가리키는 객체를 모은 정수다. count의 열과 -stat에 숫자 속성처럼 쓴다.
func TestDerivedCount(t *testing.T) {
	path := newJournal(t, journalDDL)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"count", "task", "runs"}, "runs\tcount\n1\t1\n2\t1\n"},
		{[]string{"count", "run", "failed_steps"}, "failed_steps\tcount\n0\t2\n1\t1\n"},
		{[]string{"count", "run", "id,verify_tries"}, "id\tverify_tries\tcount\n1\t\t1\n2\t1\t1\n3\t\t1\n"},
		{[]string{"-stat", "steps", "count", "run", "outcome"}, "outcome\tcount\tmin\tmedian\tmax\ttotal\n\t1\t1\t1\t1\t1\nescalated\t1\t0\t0\t0\t0\npublished\t1\t2\t2\t2\t2\n"},
	} {
		if got := table(t, append([]string{"-d", path}, c.args...)...); got != c.want {
			t.Errorf("%v = %q", c.args, got)
		}
	}
	// list, show, -json에는 나오지 않는다.
	if got := table(t, "-d", path, "list", "task"); got != "key\ttitle\nT-1\thello 추가\nT-2\t다른 일감\n" {
		t.Errorf("list task = %q", got)
	}
	if got := table(t, "-json", "-d", path, "list", "run", "id=2"); strings.Contains(got, "steps") {
		t.Errorf("-json list에 파생 속성이 나옴: %s", got)
	}
}

func TestDerivedInConditionsAndStat(t *testing.T) {
	store := open(t, journalDDL)
	for _, c := range []struct {
		typ        string
		conditions []string
		want       []string
	}{
		{"task", []string{"runs>=2"}, []string{"T-1"}},
		{"task", []string{"runs=1"}, []string{"T-2"}},
		{"run", []string{"failed_steps>=1"}, []string{"3"}},
		{"run", []string{"steps=0"}, []string{"1"}},
		{"run", []string{"verify_tries=1"}, []string{"2"}},
		{"run", []string{"verify_tries!=1"}, []string{"1", "3"}},
		// 링크 조건 안쪽에서도 쓴다
		{"task", []string{"run.steps>=2"}, []string{"T-1"}},
		{"run", []string{"task.runs>=2", "outcome=published"}, []string{"2"}},
	} {
		items, err := store.List(c.typ, c.conditions...)
		if err != nil || !slices.Equal(keys(items), c.want) {
			t.Errorf("list %s %v = %v, 오류 = %v", c.typ, c.conditions, keys(items), err)
		}
	}
	if _, err := store.List("task", "runs>=abc"); err == nil || !strings.Contains(err.Error(), `수 "abc"`) {
		t.Errorf("정수가 아닌 값의 오류 = %v", err)
	}
}

// 파생 속성에 값 없이 쓴 =와 !=는 count의 빈 값 줄과 같은 객체를 고른다. min과 max는 이어진 객체가 없으면 빈 값이다.
func TestDerivedEmptyValueConditions(t *testing.T) {
	store := open(t, journalDDL)
	for _, c := range []struct {
		typ        string
		conditions []string
		want       []string
	}{
		{"run", []string{"verify_tries="}, []string{"1", "3"}},
		{"run", []string{"verify_tries!="}, []string{"2"}},
		// count와 sum은 늘 값이 있다
		{"task", []string{"runs="}, nil},
		{"task", []string{"runs!="}, []string{"T-1", "T-2"}},
		{"task", []string{"run.verify_tries="}, []string{"T-1", "T-2"}},
	} {
		items, err := store.List(c.typ, c.conditions...)
		if err != nil || !slices.Equal(keys(items), c.want) {
			t.Errorf("list %s %v = %v, 오류 = %v", c.typ, c.conditions, keys(items), err)
		}
	}
	path := newJournal(t, journalDDL)
	if got, want := table(t, "-d", path, "count", "run", "verify_tries", "verify_tries="), "verify_tries\tcount\n\t2\n"; got != want {
		t.Errorf("count run verify_tries verify_tries= = %q", got)
	}
}

// of 종류가 key 하나에 행이 여럿인 객체여도 파생 속성은 객체(속성마다 MAX)를 모은다. where도 객체의 값에 건다.
func TestDerivedAggregatesObjects(t *testing.T) {
	path := writeSchema(t, `objects:
  task:
    table: runs
    key: task_id
    properties: [title]
    derived:
      - {name: pr_count, of: pr, agg: count}
      - {name: pr_attempts, of: pr, agg: sum, property: attempts}
      - {name: pr_min, of: pr, agg: min, property: attempts}
      - {name: pr_one, of: pr, agg: count, where: [attempts=1]}
  pr:
    table: runs
    key: url
    properties: [task_id, attempts]
    numbers: [attempts]
links:
  - {name: task, from: pr, column: task_id, to: task}
`)
	// 실행 1과 2가 같은 검토 요청이다. 그 pr 객체의 attempts는 3이다.
	db := newJournal(t, journalDDL+"UPDATE runs SET url = 'https://example.test/pull/1' WHERE id = 1;")
	if got, want := table(t, "-s", path, "-d", db, "list", "pr"), "key\ttask_id\tattempts\n\tT-2\t0\nhttps://example.test/pull/1\tT-1\t3\n"; got != want {
		t.Fatalf("list pr = %q", got)
	}
	want := "task_id\tpr_count\tpr_attempts\tpr_min\tpr_one\tcount\nT-1\t1\t3\t3\t0\t1\nT-2\t1\t0\t0\t0\t1\n"
	if got := table(t, "-s", path, "-d", db, "count", "task", "task_id,pr_count,pr_attempts,pr_min,pr_one"); got != want {
		t.Errorf("count task = %q", got)
	}
	if got := table(t, "-s", path, "-d", db, "list", "task", "pr_attempts=3"); got != "key\ttitle\nT-1\thello 추가\n" {
		t.Errorf("list task pr_attempts=3 = %q", got)
	}
}

func TestLoadSchemaRejectsBadDerived(t *testing.T) {
	head := "objects:\n  task: {table: runs, key: task_id, properties: [title]}\n  run: {table: runs, key: id, properties: [task_id, outcome, attempts], numbers: [attempts], derived: [%s]}\n" +
		"  step: {table: steps, key: id, properties: [run_id, ok, name]}\n" +
		"links:\n  - {name: task, from: run, column: task_id, to: task}\n  - {name: run, from: step, column: run_id, to: run}\n"
	if _, err := LoadSchema(writeSchema(t, fmt.Sprintf(head, "{name: n, of: step, agg: count, where: [ok=0]}"))); err != nil {
		t.Fatalf("맞는 정의의 오류 = %v", err)
	}
	for name, derived := range map[string]string{
		"속성과 겹치는 이름":         "{name: outcome, of: step, agg: count}",
		"두 번 쓴 이름":           "{name: n, of: step, agg: count}, {name: n, of: step, agg: count}",
		"가리키는 쪽 링크":          "{name: n, of: task, agg: count}",
		"모르는 종류":             "{name: n, of: nope, agg: count}",
		"모르는 agg":            "{name: n, of: step, agg: avg}",
		"count에 property":    "{name: n, of: step, agg: count, property: ok}",
		"숫자 속성이 아닌 property": "{name: n, of: step, agg: max, property: ok}",
		"property 없는 sum":    "{name: n, of: step, agg: sum}",
		"읽을 수 없는 where":      "{name: n, of: step, agg: count, where: [nope=1]}",
		"where의 링크 조건":       "{name: n, of: step, agg: count, where: [run.outcome=x]}",
	} {
		_, err := LoadSchema(writeSchema(t, fmt.Sprintf(head, derived)))
		if err == nil || !strings.Contains(err.Error(), "객체 run: 파생 속성 n") && !strings.Contains(err.Error(), "객체 run: 파생 속성 outcome") {
			t.Errorf("%s: 오류 = %v", name, err)
		}
	}
	// where가 이어진 종류의 다른 파생 속성을 쓰면 오류다.
	text := "objects:\n  task: {table: runs, key: task_id, properties: [title], derived: [{name: n, of: run, agg: count, where: ['m>=1']}]}\n" +
		"  run: {table: runs, key: id, properties: [task_id], derived: [{name: m, of: step, agg: count}]}\n  step: {table: steps, key: id, properties: [run_id]}\n" +
		"links:\n  - {name: task, from: run, column: task_id, to: task}\n  - {name: run, from: step, column: run_id, to: run}\n"
	if _, err := LoadSchema(writeSchema(t, text)); err == nil || !strings.Contains(err.Error(), "다른 파생 속성") {
		t.Errorf("파생 속성을 쓰는 where의 오류 = %v", err)
	}
}

// list는 파생 속성을 찍지 않아 계산하지 않고, count는 열과 -stat에 쓴 파생 속성만 계산한다.
// 파생 속성이 읽는 표(steps)가 없는 저널에서도 그 파생 속성을 쓰지 않는 명령은 된다.
func TestUnusedDerivedIsNotComputed(t *testing.T) {
	path := newJournal(t, journalDDL+"DROP TABLE steps;")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"list", "task"}, "key\ttitle\nT-1\thello 추가\nT-2\t다른 일감\n"},
		{[]string{"list", "run", "outcome=escalated"}, "key\ttask_id\toutcome"},
		{[]string{"count", "run", "outcome"}, "outcome\tcount\n\t1\nescalated\t1\npublished\t1\n"},
		{[]string{"count", "task", "runs"}, "runs\tcount\n1\t1\n2\t1\n"},
		{[]string{"-stat", "runs", "count", "task", "title", "runs>=2"}, "title\tcount\tmin\tmedian\tmax\ttotal\nhello 추가\t1\t2\t2\t2\t2\n"},
	} {
		if got := table(t, append([]string{"-d", path}, c.args...)...); !strings.HasPrefix(got, c.want) {
			t.Errorf("%v = %q", c.args, got)
		}
	}
	// steps를 읽는 파생 속성을 쓰면 그 오류다.
	for _, args := range [][]string{{"count", "run", "steps"}, {"-stat", "verify_tries", "count", "run", "outcome"}, {"list", "run", "failed_steps>=1"}} {
		err := run(append([]string{"-d", path}, args...), new(bytes.Buffer), quiet(), testNow)
		if err == nil || !strings.Contains(err.Error(), "no such table: steps") {
			t.Errorf("%v 오류 = %v", args, err)
		}
	}
}

// check는 파생 속성의 질의도 저널에 돌려 본다.
func TestCheckReportsDerivedOnMissingTable(t *testing.T) {
	err := open(t, journalDDL+"DROP TABLE steps;").Check()
	if err == nil || !strings.Contains(err.Error(), "객체 run: 파생 속성 steps: SQL logic error: no such table: steps") {
		t.Fatalf("오류 = %v", err)
	}
}

// 계산 속성은 같은 객체의 두 시각의 차이다. 크기 비교 조건에 쓰고, 한쪽 시각이 빈 객체는 어느 비교에도 맞지 않는다.
func TestDurationConditions(t *testing.T) {
	store := open(t, journalDDL+"UPDATE runs SET settled_at = ended_at + 50*3600000 WHERE id = 2;")
	for _, c := range []struct {
		typ        string
		conditions []string
		want       []string
	}{
		{"run", []string{"review_h>48"}, []string{"2"}},
		{"run", []string{"review_h<=48"}, nil},
		{"run", []string{"review_h>49.5"}, []string{"2"}},
		{"run", []string{"review_h>50"}, nil},
		{"run", []string{"review_h>=50"}, []string{"2"}},
		// 시각은 초 단위로 뺀다. 1000ms에 시작해 2000ms에 끝난 실행은 1초다.
		{"run", []string{"run_m>0", "run_m<0.02"}, []string{"1", "2"}},
		{"step", []string{"run_s<1"}, []string{"1", "2", "3"}},
		// 링크 조건 안쪽에서도 쓴다
		{"task", []string{"run.review_h>48"}, []string{"T-1"}},
	} {
		items, err := store.List(c.typ, c.conditions...)
		if err != nil || !slices.Equal(keys(items), c.want) {
			t.Errorf("list %s %v = %v, 오류 = %v", c.typ, c.conditions, keys(items), err)
		}
	}
	for _, c := range []struct{ condition, want string }{
		{"review_h=50", "계산 속성은 >=, <=, >, <로만 견줍니다"},
		{"review_h!=50", "계산 속성은 >=, <=, >, <로만 견줍니다"},
		{"review_h>2d", `수 "2d"를 읽을 수 없습니다`},
	} {
		if _, err := store.List("run", c.condition); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s 오류 = %v", c.condition, err)
		}
	}
	// count의 열에는 쓰지 않는다.
	if _, err := store.Count("run", "review_h"); err == nil {
		t.Error("count의 열에 계산 속성을 줬는데 오류가 없음")
	}
}

// 계산 속성 조건은 두 시각을 초 단위로 내린 뒤 뺀다. 표와 -stat이 보는 초와 같은 수라서 조건이 고른 객체의 -stat이 조건과 맞는다.
// 1999ms에서 3000ms까지는 찍히는 초로 1초에서 3초, 2초다(밀리초로는 1.001초). 3001ms에서 3999ms까지는 같은 초라서 0초다.
func TestDurationConditionsFloorToSeconds(t *testing.T) {
	ddl := journalDDL + "UPDATE steps SET started_at = 1999, ended_at = 3000 WHERE id = 1; UPDATE steps SET started_at = 3001, ended_at = 3999 WHERE id = 2;"
	store := open(t, ddl)
	for _, c := range []struct {
		conditions []string
		want       []string
	}{
		{[]string{"run_s>=2"}, []string{"1"}},
		{[]string{"run_s>1.5"}, []string{"1"}},
		{[]string{"run_s<=0"}, []string{"2", "3"}},
		{[]string{"run_s<1", "run_s>=0"}, []string{"2", "3"}},
	} {
		items, err := store.List("step", c.conditions...)
		if err != nil || !slices.Equal(keys(items), c.want) {
			t.Errorf("list step %v = %v, 오류 = %v", c.conditions, keys(items), err)
		}
	}
	path := newJournal(t, ddl)
	want := "id\tcount\tmin\tmedian\tmax\ttotal\n1\t1\t2\t2\t2\t2\n"
	if got := table(t, "-d", path, "-stat", "run_s", "count", "step", "id", "run_s>=2"); got != want {
		t.Errorf("-stat run_s count step id run_s>=2 = %q", got)
	}
	want = "id\tcount\tmin\tmedian\tmax\ttotal\n2\t1\t0\t0\t0\t0\n3\t1\t0\t0\t0\t0\n"
	if got := table(t, "-d", path, "-stat", "run_s", "count", "step", "id", "run_s<=0"); got != want {
		t.Errorf("-stat run_s count step id run_s<=0 = %q", got)
	}
}

// -stat에 계산 속성 이름을 주면 정의한 식을 준 것과 같다.
func TestDurationStatMatchesExpression(t *testing.T) {
	path := newJournal(t, journalDDL+"UPDATE runs SET settled = 'merged', settled_at = ended_at + 50*3600000 WHERE id = 2;")
	for name, expr := range map[string]string{"review_h": "settled_at-ended_at:h", "lead_h": "settled_at-started_at:h", "run_m": "ended_at-started_at:m"} {
		got, want := table(t, "-d", path, "-stat", name, "count", "run", "settled"), table(t, "-d", path, "-stat", expr, "count", "run", "settled")
		if got != want {
			t.Errorf("-stat %s = %q, -stat %s = %q", name, got, expr, want)
		}
	}
	if got, want := table(t, "-d", path, "-stat", "run_s", "count", "step", "name"), table(t, "-d", path, "-stat", "ended_at-started_at:s", "count", "step", "name"); got != want {
		t.Errorf("-stat run_s = %q, 식 = %q", got, want)
	}
}

func TestLoadSchemaRejectsBadDurations(t *testing.T) {
	head := "objects:\n  run: {table: runs, key: id, properties: [outcome, started_at, ended_at], times: [started_at, ended_at], durations: {%s}}\n"
	if _, err := LoadSchema(writeSchema(t, fmt.Sprintf(head, "run_s: ended_at-started_at:s"))); err != nil {
		t.Fatalf("맞는 정의의 오류 = %v", err)
	}
	for name, durations := range map[string]string{
		"속성과 겹치는 이름":  "outcome: ended_at-started_at:s",
		"key와 겹치는 이름": "id: ended_at-started_at:s",
		"시각이 아닌 속성":   "x: ended_at-outcome:s",
		"없는 속성":       "x: ended_at-nope:s",
		"모르는 단위":      "x: ended_at-started_at:w",
		"단위 없음":       "x: ended_at-started_at",
		"이름 모양":       "X-y: ended_at-started_at:s",
	} {
		if _, err := LoadSchema(writeSchema(t, fmt.Sprintf(head, durations))); err == nil || !strings.Contains(err.Error(), "객체 run: durations") {
			t.Errorf("%s: 오류 = %v", name, err)
		}
	}
}

// 조건 자리의 @이름은 그 종류의 조건 묶음으로 펼쳐지고 다른 조건과 함께 모두 맞는 것을 고른다.
func TestSegmentsExpandInConditions(t *testing.T) {
	path := newJournal(t, journalDDL)
	store := open(t, journalDDL)
	for _, c := range []struct {
		conditions []string
		want       []string
	}{
		{[]string{"@waiting"}, []string{"2"}},
		{[]string{"@stale"}, []string{"2"}},
		{[]string{"@waiting", "attempts>=2"}, nil},
	} {
		items, err := store.List("run", c.conditions...)
		if err != nil || !slices.Equal(keys(items), c.want) {
			t.Errorf("list run %v = %v, 오류 = %v", c.conditions, keys(items), err)
		}
	}
	if got, want := table(t, "-d", path, "list", "run", "@waiting"), table(t, "-d", path, "list", "run", "outcome=published", "settled_at="); got != want {
		t.Errorf("@waiting = %q, 펼친 조건 = %q", got, want)
	}
	if got := table(t, "-d", path, "count", "run", "outcome", "@waiting"); got != "outcome\tcount\npublished\t1\n" {
		t.Errorf("count = %q", got)
	}
	// 링크 조건 안쪽의 묶음은 받지 않는다.
	if _, err := store.List("task", "run.@waiting"); err == nil {
		t.Error("run.@waiting에 오류가 없음")
	}
}

func TestUnknownSegment(t *testing.T) {
	store := open(t, journalDDL)
	for typ, c := range map[string]string{"run": "@nope", "step": "@waiting"} {
		_, err := store.List(typ, c)
		if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("조건 %q: %s의 조건 묶음이 아닙니다", c, typ)) {
			t.Errorf("list %s %s 오류 = %v", typ, c, err)
		}
	}
	if _, err := store.List("run", "@nope"); err == nil || !strings.Contains(err.Error(), "(stale, waiting)") {
		t.Errorf("묶음 이름 목록이 없는 오류 = %v", err)
	}
}

func TestLoadSchemaRejectsBadSegments(t *testing.T) {
	head := "objects:\n  run: {table: runs, key: id, properties: [outcome, ended_at], times: [ended_at], segments: {%s}}\n"
	if _, err := LoadSchema(writeSchema(t, fmt.Sprintf(head, "done: ['outcome!=', 'ended_at<3d']"))); err != nil {
		t.Fatalf("맞는 정의의 오류 = %v", err)
	}
	for name, segments := range map[string]string{
		"이름 모양":        "Done: ['outcome!=']",
		"빈 목록":         "done: []",
		"읽을 수 없는 조건":   "done: [nope=1]",
		"다른 묶음을 쓰는 조건": "done: ['outcome!='], all: ['@done']",
	} {
		if _, err := LoadSchema(writeSchema(t, fmt.Sprintf(head, segments))); err == nil || !strings.Contains(err.Error(), "객체 run: 조건 묶음 @") {
			t.Errorf("%s: 오류 = %v", name, err)
		}
	}
}

// q는 저널 없이 저장된 질의의 이름, 설명, 인자를 정의 순서로 낸다.
func TestQueryListsDefinitions(t *testing.T) {
	path := writeSchema(t, "objects:\n  run: {table: runs, key: id, properties: [outcome]}\nqueries:\n"+
		"  - {name: b-one, description: 둘째, args: [list, run]}\n"+
		"  - {name: a-two, description: 첫째, params: {o: published}, args: [count, run, outcome, 'outcome={o}']}\n")
	if got, want := table(t, "-s", path, "q"), "b-one\t둘째\tlist run\na-two\t첫째\tcount run outcome outcome={o}\n"; got != want {
		t.Errorf("q = %q", got)
	}
	if !strings.Contains(table(t, "q"), "merge-rate\t결말이 난 검토 요청의 병합률\t-sum -share count run settled_at:week,settled settled_at>={since}\n") {
		t.Error("schema.yaml의 q에 merge-rate가 없음")
	}
}

// 저장된 질의는 명령줄의 옵션 뒤에 매개변수를 바꾼 인자를 붙여 손으로 친 것과 같다.
func TestQueryRunsLikeExpandedCommand(t *testing.T) {
	root := newProjects(t)
	for _, c := range []struct{ query, typed []string }{
		{[]string{"-C", root, "q", "waiting"}, []string{"-C", root, "list", "run", "@waiting"}},
		{[]string{"-json", "-C", root, "q", "waiting"}, []string{"-json", "-C", root, "list", "run", "@waiting"}},
		{[]string{"-C", root, "q", "attempts"}, []string{"-C", root, "-sum", "-stat", "attempts", "count", "run", "started_at:week", "outcome!=", "started_at>=4w"}},
		{[]string{"-C", root, "q", "escalated", "since=1969-12-01"}, []string{"-C", root, "list", "run", "outcome=escalated", "started_at>=1969-12-01"}},
	} {
		if got, want := table(t, c.query...), table(t, c.typed...); got != want {
			t.Errorf("%v = %q, %v = %q", c.query, got, c.typed, want)
		}
	}
	if got := table(t, "-C", root, "q", "escalated", "since=1969-12-01"); !strings.Contains(got, "alpha\t1\tT-1\tescalated") {
		t.Errorf("매개변수를 바꾼 결과 = %q", got)
	}
	if got := table(t, "-C", root, "q", "escalated"); got != table(t, "-C", root, "list", "run", "outcome=escalated", "started_at>=0w") {
		t.Errorf("기본값의 결과 = %q", got)
	}
}

func TestQueryErrors(t *testing.T) {
	root := newProjects(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-C", root, "q", "nope"}, `저장된 질의 "nope"가 없습니다 (results, merge-rate,`},
		{[]string{"-C", root, "q", "escalated", "until=1w"}, `질의 escalated: "until=1w"는 매개변수(since)의 이름=값이 아닙니다`},
		{[]string{"-C", root, "q", "escalated", "abc"}, `"abc"는 매개변수(since)의 이름=값이 아닙니다`},
		{[]string{"-C", root, "q", "waiting", "since=1w"}, `"since=1w"는 매개변수()의 이름=값이 아닙니다`},
		// -sum이 든 질의는 -C로만 돈다. 기존 -sum의 오류 그대로다.
		{[]string{"-d", filepath.Join(root, "alpha", ".factory", "journal.db"), "q", "results"}, "-sum은 -C의 count에만 씁니다"},
	} {
		err := run(c.args, new(bytes.Buffer), quiet(), testNow)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v 오류 = %v", c.args[2:], err)
		}
	}
}

func TestLoadSchemaRejectsBadQueries(t *testing.T) {
	head := "objects:\n  run: {table: runs, key: id, properties: [outcome]}\nqueries:\n"
	if _, err := LoadSchema(writeSchema(t, head+"  - {name: ok-1, description: 맞음, params: {o: x}, args: [list, run, 'outcome={o}']}\n")); err != nil {
		t.Fatalf("맞는 정의의 오류 = %v", err)
	}
	for name, queries := range map[string]string{
		"이름 모양":       "  - {name: Big, description: 가, args: [list, run]}\n",
		"겹치는 이름":      "  - {name: a, description: 가, args: [list, run]}\n  - {name: a, description: 나, args: [list, run]}\n",
		"빈 설명":        "  - {name: a, args: [list, run]}\n",
		"빈 args":      "  - {name: a, description: 가}\n",
		"선언 안 된 매개변수": "  - {name: a, description: 가, args: [list, run, 'outcome={o}']}\n",
		"쓰이지 않는 매개변수": "  - {name: a, description: 가, params: {o: x}, args: [list, run]}\n",
		"-d":          "  - {name: a, description: 가, args: [-d, x.db, list, run]}\n",
		"-C=":         "  - {name: a, description: 가, args: [-C=p, list, run]}\n",
		"-s":          "  - {name: a, description: 가, args: [-s, s.yaml, list, run]}\n",
		"q":           "  - {name: a, description: 가, args: [q, b]}\n",
	} {
		if _, err := LoadSchema(writeSchema(t, head+queries)); err == nil || !strings.Contains(err.Error(), "질의 ") {
			t.Errorf("%s: 오류 = %v", name, err)
		}
	}
}

// args의 중괄호는 자리표시자 자리다. 이름이 소문자, 숫자, _가 아니면 실행 때가 아니라 스키마를 읽을 때 오류다.
func TestLoadSchemaRejectsMalformedPlaceholders(t *testing.T) {
	head := "objects:\n  run: {table: runs, key: id, properties: [started_at], times: [started_at]}\nqueries:\n" +
		"  - {name: a, description: 가, params: {since: 4w}, args: [list, run, 'started_at>={since}', %s]}\n"
	for _, arg := range []string{"'started_at>={Since}'", "'started_at>={since-1}'", "'started_at>={}'", "'started_at>={ since }'"} {
		_, err := LoadSchema(writeSchema(t, fmt.Sprintf(head, arg)))
		if err == nil || !strings.Contains(err.Error(), "질의 a: args의 ") || !strings.Contains(err.Error(), "자리표시자") {
			t.Errorf("%s: 오류 = %v", arg, err)
		}
	}
}

// 매개변수를 바꾼 뒤의 인자도 -d, -C, -s, q를 넣지 않는다. 기본값으로 펼친 인자는 스키마를 읽을 때 본다.
func TestQueryRejectsForbiddenExpansion(t *testing.T) {
	head := "objects:\n  run: {table: runs, key: id, properties: [outcome]}\nqueries:\n"
	for name, queries := range map[string]string{
		"기본값 q":    "  - {name: loop, description: 가, params: {cmd: q}, args: ['{cmd}', loop]}\n",
		"기본값 -d=":  "  - {name: a, description: 가, params: {opt: -d=x.db}, args: ['{opt}', list, run]}\n",
		"기본값 --C=": "  - {name: a, description: 가, params: {opt: --C=p}, args: ['{opt}', list, run]}\n",
		"이어 붙인 -s": "  - {name: a, description: 가, params: {f: s}, args: ['-{f}', s.yaml, list, run]}\n",
	} {
		if _, err := LoadSchema(writeSchema(t, head+queries)); err == nil || !strings.Contains(err.Error(), "-d, -C, -s, q는") {
			t.Errorf("%s: 오류 = %v", name, err)
		}
	}
	path := writeSchema(t, head+"  - {name: pick, description: 가, params: {opt: -json}, args: ['{opt}', list, run]}\n")
	db := newJournal(t, journalDDL)
	if got := table(t, "-s", path, "-d", db, "q", "pick", "opt=-json"); !strings.HasPrefix(got, "[") {
		t.Errorf("q pick opt=-json = %q", got)
	}
	for _, opt := range []string{"q", "-d=" + db, "-C", "--s=" + path} {
		err := run([]string{"-s", path, "-d", db, "q", "pick", "opt=" + opt}, new(bytes.Buffer), quiet(), testNow)
		if err == nil || !strings.Contains(err.Error(), "질의 pick") || !strings.Contains(err.Error(), "-d, -C, -s, q는") {
			t.Errorf("opt=%s 오류 = %v", opt, err)
		}
	}
}

// schema.yaml의 모든 저장된 질의가 기본값으로 -C에서 종료 코드 0으로 돈다.
func TestEverySavedQueryRuns(t *testing.T) {
	schema, err := LoadSchema("schema.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(schema.Queries) == 0 {
		t.Fatal("schema.yaml에 저장된 질의가 없음")
	}
	root := newProjects(t)
	for _, q := range schema.Queries {
		if err := run([]string{"-C", root, "q", q.Name}, new(bytes.Buffer), quiet(), testNow); err != nil {
			t.Errorf("q %s: %v", q.Name, err)
		}
	}
}

// -ratio <조건>은 count의 줄마다 그 조건에도 맞는 객체의 수(match)와 count에 대한 백분율(ratio)을 낸다.
func TestCountRatio(t *testing.T) {
	one := newJournal(t, journalDDL)
	weeks := newJournal(t, weeksDDL("2026-11-24T10:00 published", "2026-12-08T10:00 escalated", "2026-12-09T09:00 published"))
	failedVerify := newJournal(t, journalDDL+"INSERT INTO steps (id, run_id, attempt, name, ok, detail, started_at, ended_at) VALUES (4, 2, 2, 'verify', 0, '', 3300, 3400);")
	root := newProjects(t)
	head := "\tcount\tmatch\tratio\n"

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-d", one, "-ratio", "outcome=published", "count", "run", "task_id"}, "task_id" + head + "T-1\t2\t1\t50%\nT-2\t1\t0\t0%\n"},
		// 객체가 없는 묶음은 count와 match가 0이고 ratio는 빈 칸이다.
		{[]string{"-d", weeks, "-ratio", "outcome=published", "count", "run", "started_at:week", "started_at>=2w"},
			"started_at:week" + head + "2026-11-23\t1\t1\t100%\n2026-11-30\t0\t0\t\n2026-12-07\t2\t1\t50%\n"},
		// -ratio의 시각 조건은 0을 채울 구간을 바꾸지 않는다.
		{[]string{"-d", weeks, "-ratio", "started_at>=0w", "count", "run", "started_at:week", "started_at>=2w"},
			"started_at:week" + head + "2026-11-23\t1\t0\t0%\n2026-11-30\t0\t0\t\n2026-12-07\t2\t2\t100%\n"},
		// 조건 묶음과 링크 조건도 받는다.
		{[]string{"-d", one, "-ratio", "@waiting", "count", "run", "task_id"}, "task_id" + head + "T-1\t2\t1\t50%\nT-2\t1\t0\t0%\n"},
		{[]string{"-d", one, "-ratio", "step.ok=0", "count", "run", "outcome"}, "outcome" + head + "\t1\t1\t100%\nescalated\t1\t0\t0%\npublished\t1\t0\t0%\n"},
		// -sum은 match도 더한 뒤 비율을 낸다.
		{[]string{"-C", root, "-sum", "-ratio", "outcome=published", "count", "run", "task_id"}, "task_id" + head + "T-1\t4\t2\t50%\nT-2\t2\t0\t0%\n"},
		{[]string{"-C", root, "-ratio", "outcome=published", "count", "run", "task_id", "task_id=T-1"},
			"project\ttask_id" + head + "alpha\tT-1\t2\t1\t50%\nbeta\tT-1\t2\t1\t50%\n"},
		{[]string{"-d", one, "-ratio", "ok=1", "count", "step", "run_id,name"}, "run_id\tname" + head + "2\tagent\t1\t1\t100%\n2\tverify\t1\t1\t100%\n3\tagent\t1\t0\t0%\n"},
		// 2/3은 반올림해 67%다.
		{[]string{"-d", one, "-ratio", "outcome!=", "count", "run", "bug"}, "bug" + head + "0\t3\t2\t67%\n"},
		// 분자는 분모의 조건에 -ratio의 조건을 더한 한 질의다. 같은 종류에 건 링크 조건은 이어진 객체 하나가 둘 다 맞아야 한다.
		// 실행 2는 agent 단계가 통과했고 실패한 것은 verify 단계라서 분자에 들지 않는다.
		{[]string{"-d", failedVerify, "-ratio", "step.ok=0", "count", "run", "task_id", "step.name=agent"}, "task_id" + head + "T-1\t1\t0\t0%\nT-2\t1\t1\t100%\n"},
	} {
		if got := table(t, c.args...); got != c.want {
			t.Errorf("%v = %q", c.args, got)
		}
	}

	// match의 합은 두 조건을 함께 준 list의 줄 수와 같다.
	store := open(t, journalDDL)
	both, err := store.List("run", "outcome!=", "attempts<=1")
	if err != nil {
		t.Fatal(err)
	}
	counted, err := store.Ratio("run", "outcome", "attempts<=1", "outcome!=")
	if err != nil {
		t.Fatal(err)
	}
	matched := 0
	for _, tl := range counted.Tallies() {
		matched += tl.Matches
	}
	if matched != len(both) || matched != 1 {
		t.Errorf("match의 합 = %d, list = %d", matched, len(both))
	}

	for _, bad := range [][]string{
		{"-d", one, "-ratio", "outcome=published", "list", "run"},
		{"-d", one, "-ratio", "outcome=published", "-json", "count", "run", "outcome"},
		{"-d", one, "-ratio", "outcome=published", "-wide", "count", "run", "task_id,outcome"},
		{"-d", one, "-ratio", "outcome=published", "-share", "count", "run", "task_id,outcome"},
		{"-d", one, "-ratio", "outcome=published", "-stat", "attempts", "count", "run", "outcome"},
		{"-d", one, "-ratio", "nope=1", "count", "run", "outcome"},
		{"-d", one, "-ratio", "@nope", "count", "run", "outcome"},
	} {
		if err := run(bad, new(bytes.Buffer), quiet(), testNow); err == nil {
			t.Errorf("%v에 오류가 없음", bad)
		}
	}
	err = run([]string{"-d", one, "-ratio", "outcome=published", "list", "run"}, new(bytes.Buffer), quiet(), testNow)
	if err == nil || !strings.Contains(err.Error(), "-ratio는 count의 표에만 씁니다") {
		t.Errorf("list에 준 -ratio의 오류 = %v", err)
	}
}

// 저장된 질의 revert-rate는 되돌림을 지켜본 병합(merge_sha가 있는 실행)을 병합한 주로 묶고 그 가운데 되돌린 비율을 낸다.
// 병합이 기간 앞이면 되돌린 때가 기간 안이어도 들지 않는다.
func TestRevertRateQuery(t *testing.T) {
	root := newProjects(t)
	at := func(s string) int64 {
		v, err := time.ParseInLocation("2006-01-02T15:04", s, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		return v.UnixMilli()
	}
	for name, update := range map[string]string{
		"alpha": fmt.Sprintf(`UPDATE runs SET settled = 'merged', merge_sha = 'm1', merged_at = %d WHERE id = 1;
UPDATE runs SET settled = 'merged', merge_sha = 'm2', merged_at = %d, reverted_at = %d WHERE id = 2;`,
			at("2026-11-25T10:00"), at("2026-12-08T10:00"), at("2026-12-09T09:00")),
		"beta": fmt.Sprintf(`UPDATE runs SET settled = 'merged', merged_at = %d WHERE id = 1;
UPDATE runs SET settled = 'merged', merge_sha = 'm2', merged_at = %d, reverted_at = %d WHERE id = 2;`,
			at("2026-11-26T10:00"), at("2026-10-01T10:00"), at("2026-12-08T10:00")),
	} {
		db, err := sql.Open("sqlite", filepath.Join(root, name, ".factory", "journal.db"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(update); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	// beta의 실행 1은 merge_sha가 없어 분모에 들지 않고, 실행 2는 10월에 병합해 기간 앞이다.
	want := "merged_at:week\tcount\tmatch\tratio\n2026-11-09\t0\t0\t\n2026-11-16\t0\t0\t\n2026-11-23\t1\t0\t0%\n2026-11-30\t0\t0\t\n2026-12-07\t1\t1\t100%\n"
	if got := table(t, "-C", root, "q", "revert-rate"); got != want {
		t.Errorf("q revert-rate = %q", got)
	}
	typed := table(t, "-C", root, "-sum", "-ratio", "reverted_at!=", "count", "run", "merged_at:week", "merge_sha!=", "merged_at>=4w")
	if got := table(t, "-C", root, "q", "revert-rate"); got != typed {
		t.Errorf("q revert-rate = %q, 손으로 친 명령 = %q", got, typed)
	}
}

// -delta는 날, 주, 달로 묶은 count의 줄마다 앞 묶음의 count를 뺀 값을 낸다. 다른 열이 있으면 그 값마다 따로 뺀다.
func TestCountDelta(t *testing.T) {
	weeks := newJournal(t, weeksDDL("2026-11-24T10:00 published", "2026-12-08T10:00 escalated", "2026-12-09T09:00 published"))
	one := newJournal(t, journalDDL)
	running := newJournal(t, weeksDDL("2026-12-08T10:00 published", "2026-12-09T09:00 "))
	root := newProjects(t)
	for name, ddl := range map[string]string{
		"alpha": weeksDDL("2026-11-24T10:00 published", "2026-12-08T10:00 published"),
		"beta":  weeksDDL("2026-11-25T10:00 escalated"),
	} {
		if err := os.Rename(newJournal(t, ddl), filepath.Join(root, name, ".factory", "journal.db")); err != nil {
			t.Fatal(err)
		}
	}

	for _, c := range []struct {
		args []string
		want string
	}{
		// 첫 묶음은 빈 칸이다. 0을 채운 묶음은 0과의 차이다.
		{[]string{"-d", weeks, "-delta", "count", "run", "started_at:week", "started_at>=2w"},
			"started_at:week\tcount\tdelta\n2026-11-23\t1\t\n2026-11-30\t0\t-1\n2026-12-07\t2\t2\n"},
		{[]string{"-d", weeks, "-delta", "count", "run", "started_at:week,outcome", "started_at>=2w"},
			"started_at:week\toutcome\tcount\tdelta\n2026-11-23\tescalated\t0\t\n2026-11-23\tpublished\t1\t\n" +
				"2026-11-30\tescalated\t0\t0\n2026-11-30\tpublished\t0\t-1\n2026-12-07\tescalated\t1\t1\n2026-12-07\tpublished\t1\t1\n"},
		{[]string{"-d", weeks, "-delta", "count", "run", "outcome,started_at:week", "started_at>=2w"},
			"outcome\tstarted_at:week\tcount\tdelta\nescalated\t2026-11-23\t0\t\nescalated\t2026-11-30\t0\t0\nescalated\t2026-12-07\t1\t1\n" +
				"published\t2026-11-23\t1\t\npublished\t2026-11-30\t0\t-1\npublished\t2026-12-07\t1\t1\n"},
		// 묶은 칸이 빈 줄(끝나지 않은 실행)은 빈 칸이다.
		{[]string{"-d", running, "-delta", "count", "run", "ended_at:day"},
			"ended_at:day\tcount\tdelta\n\t1\t\n2026-12-08\t1\t\n2026-12-09\t0\t-1\n"},
		{[]string{"-C", root, "-delta", "count", "run", "started_at:week", "started_at>=2w"},
			"project\tstarted_at:week\tcount\tdelta\nalpha\t2026-11-23\t1\t\nalpha\t2026-11-30\t0\t-1\nalpha\t2026-12-07\t1\t1\n" +
				"beta\t2026-11-23\t1\t\nbeta\t2026-11-30\t0\t-1\nbeta\t2026-12-07\t0\t0\n"},
		{[]string{"-C", root, "-sum", "-delta", "count", "run", "started_at:week", "started_at>=2w"},
			"started_at:week\tcount\tdelta\n2026-11-23\t2\t\n2026-11-30\t0\t-2\n2026-12-07\t1\t1\n"},
	} {
		if got := table(t, c.args...); got != c.want {
			t.Errorf("%v = %q", c.args, got)
		}
	}

	for _, bad := range [][]string{
		{"-d", one, "-delta", "count", "run", "outcome"},
		{"-d", one, "-delta", "list", "run"},
		{"-d", one, "-delta", "-json", "count", "run", "started_at:week"},
		{"-d", one, "-delta", "-wide", "count", "run", "started_at:week,outcome"},
		{"-d", one, "-delta", "-share", "count", "run", "started_at:week,outcome"},
		{"-d", one, "-delta", "-stat", "attempts", "count", "run", "started_at:week"},
		{"-d", one, "-delta", "-ratio", "outcome=published", "count", "run", "started_at:week"},
	} {
		err := run(bad, new(bytes.Buffer), quiet(), testNow)
		if err == nil || !strings.Contains(err.Error(), "-delta는 날, 주, 달로 묶은 열이 있는 count의 표에만 씁니다") {
			t.Errorf("%v 오류 = %v", bad[2:], err)
		}
	}
}

// -fail은 list와 count가 결과를 다 찍은 뒤 객체가 하나라도 있으면 errFound를 돌려준다. main은 이것을 종료 코드 3으로 바꾼다. Go 런타임의 치명 오류(2)와 프로그램 오류(1)와 다른 수다.
func TestFailWhenFound(t *testing.T) {
	one := newJournal(t, journalDDL)
	weeks := newJournal(t, weeksDDL("2026-11-24T10:00 published"))
	root := newProjects(t)

	for _, c := range []struct {
		args  []string
		found bool
	}{
		{[]string{"-d", one, "-fail", "list", "run", "outcome=escalated"}, true},
		{[]string{"-d", one, "-fail", "list", "run", "outcome=nope"}, false},
		{[]string{"-d", one, "-fail", "count", "run", "outcome"}, true},
		{[]string{"-d", one, "-fail", "count", "run", "outcome", "outcome=nope"}, false},
		// 0을 채운 줄만 있으면 결과가 없다.
		{[]string{"-d", weeks, "-fail", "count", "run", "started_at:week", "started_at>=0w"}, false},
		{[]string{"-d", weeks, "-fail", "-delta", "count", "run", "started_at:week", "started_at>=4w"}, true},
		{[]string{"-d", one, "-fail", "-json", "list", "run", "outcome=published"}, true},
		{[]string{"-d", one, "-fail", "-json", "count", "run", "outcome"}, true},
		{[]string{"-d", one, "-fail", "-json", "count", "run", "outcome", "outcome=nope"}, false},
		{[]string{"-d", one, "-fail", "-wide", "count", "run", "task_id,outcome"}, true},
		{[]string{"-d", one, "-fail", "-share", "count", "run", "task_id,outcome", "task_id=nope"}, false},
		{[]string{"-d", one, "-fail", "-stat", "attempts", "count", "run", "outcome"}, true},
		{[]string{"-d", one, "-fail", "-ratio", "outcome=published", "count", "run", "outcome"}, true},
		// -ratio와 함께면 결과는 match(분자)다. 분모만 있고 분자가 0이면 결과가 없다.
		{[]string{"-d", one, "-fail", "-ratio", "outcome=zzz", "count", "run", "outcome"}, false},
		{[]string{"-C", root, "-fail", "-sum", "-ratio", "outcome=zzz", "count", "run", "outcome"}, false},
		{[]string{"-C", root, "-fail", "-sum", "count", "run", "outcome"}, true},
		{[]string{"-C", root, "-fail", "list", "run", "outcome=nope"}, false},
		{[]string{"-C", root, "-fail", "q", "waiting"}, true},
		{[]string{"-C", root, "-fail", "q", "escalated"}, false},
	} {
		var out bytes.Buffer
		err := run(c.args, &out, quiet(), testNow)
		want := c.args
		want = slices.DeleteFunc(slices.Clone(want), func(a string) bool { return a == "-fail" })
		if got := table(t, want...); out.String() != got {
			t.Errorf("%v 출력 = %q, -fail 없이 = %q", c.args, out.String(), got)
		}
		if c.found && (!errors.Is(err, errFound) || exitCode(err) != 3) {
			t.Errorf("%v 오류 = %v, 종료 코드 = %d", c.args, err, exitCode(err))
		}
		if !c.found && err != nil {
			t.Errorf("%v 오류 = %v", c.args, err)
		}
	}

	for _, bad := range [][]string{
		{"-d", one, "-fail", "check"},
		{"-fail", "types"},
		{"-d", one, "-fail", "show", "run", "1"},
	} {
		err := run(bad, new(bytes.Buffer), quiet(), testNow)
		if err == nil || !strings.Contains(err.Error(), "-fail은 list와 count에만 씁니다") || exitCode(err) != 1 {
			t.Errorf("%v 오류 = %v", bad, err)
		}
	}
	if exitCode(nil) != 0 || exitCode(errors.New("x")) != 1 || exitCode(errors.Join(errFound, errors.New("쓰기 실패"))) != 1 {
		t.Error("exitCode가 성공 0, 오류 1을 지키지 않음")
	}
}

// -csv는 list와 count의 표를 같은 칸으로 CSV에 쓴다. 값은 저널의 값 그대로이고 줄바꿈과 쉼표가 든 값은 큰따옴표로 감싼다.
func TestCSVOutput(t *testing.T) {
	raw := "줄 하나\n둘째\t탭, \"인용\""
	one := newJournal(t, journalDDL+"UPDATE runs SET detail = '"+strings.ReplaceAll(raw, "'", "''")+"' WHERE id = 1;")
	weeks := newJournal(t, weeksDDL("2026-11-24T10:00 published", "2026-12-08T10:00 escalated", "2026-12-09T09:00 published"))
	root := newProjects(t)
	read := func(args ...string) [][]string {
		t.Helper()
		records, err := csv.NewReader(strings.NewReader(table(t, args...))).ReadAll()
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return records
	}

	records := read("-d", one, "-csv", "list", "run", "outcome=escalated")
	var listed []objectJSON
	if err := json.Unmarshal([]byte(table(t, "-json", "-d", one, "list", "run", "outcome=escalated")), &listed); err != nil {
		t.Fatal(err)
	}
	o := open(t, journalDDL).schema.Objects["run"]
	if want := append([]string{"key"}, o.Properties...); len(records) != 2 || !slices.Equal(records[0], want) {
		t.Fatalf("-csv list = %q", records)
	}
	for i, p := range o.Properties {
		if records[1][i+1] != listed[0].Properties[p] {
			t.Errorf("%s = %q, -json = %q", p, records[1][i+1], listed[0].Properties[p])
		}
	}
	if records[1][1+slices.Index(o.Properties, "detail")] != raw {
		t.Errorf("detail = %q", records[1])
	}
	if got := read("-C", root, "-csv", "list", "run", "outcome=published"); len(got) != 3 || got[0][0] != "project" || got[1][0] != "alpha" || got[2][0] != "beta" {
		t.Errorf("-C -csv list = %q", got)
	}

	// 값에 특수 글자가 없으면 CSV의 칸은 탭 표의 칸과 같다.
	for _, args := range [][]string{
		{"-d", weeks, "count", "run", "outcome"},
		{"-d", weeks, "count", "run", "started_at:week,outcome", "started_at>=2w"},
		{"-d", weeks, "-wide", "count", "run", "started_at:week,outcome", "started_at>=2w"},
		{"-d", weeks, "-share", "count", "run", "started_at:week,outcome", "started_at>=2w"},
		{"-d", weeks, "-stat", "attempts", "count", "run", "started_at:week", "started_at>=2w"},
		{"-d", weeks, "-ratio", "outcome=published", "count", "run", "started_at:week", "started_at>=2w"},
		{"-d", weeks, "-delta", "count", "run", "started_at:week", "started_at>=2w"},
		{"-C", root, "count", "run", "outcome"},
		{"-C", root, "-sum", "-share", "count", "run", "task_id,outcome"},
		{"-C", root, "-wide", "count", "run", "task_id,outcome"},
	} {
		var want [][]string
		for _, line := range strings.Split(strings.TrimSuffix(table(t, args...), "\n"), "\n") {
			want = append(want, strings.Split(line, "\t"))
		}
		got := read(append([]string{"-csv"}, args...)...)
		if !slices.EqualFunc(got, want, slices.Equal) {
			t.Errorf("-csv %v = %q, 탭 표 = %q", args, got, want)
		}
	}

	for _, bad := range [][]string{
		{"-d", one, "-csv", "-json", "list", "run"},
		{"-d", one, "-csv", "show", "run", "1"},
		{"-d", one, "-csv", "check"},
		{"-csv", "types"},
	} {
		err := run(bad, new(bytes.Buffer), quiet(), testNow)
		if err == nil || !strings.Contains(err.Error(), "-csv는 list와 count에만 씁니다") {
			t.Errorf("%v 오류 = %v", bad, err)
		}
	}
}

// report는 저장된 질의마다 "# 이름: 설명" 줄 뒤에 q <이름>과 같은 출력을 schema.yaml 순서로 낸다. 질의 사이는 빈 줄 하나다.
func TestReportRunsEverySavedQuery(t *testing.T) {
	root := newProjects(t)
	schema, err := LoadSchema("schema.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var parts []string
	for _, q := range schema.Queries {
		parts = append(parts, "# "+q.Name+": "+q.Description+"\n"+table(t, "-C", root, "q", q.Name))
	}
	if got, want := table(t, "-C", root, "report"), strings.Join(parts, "\n"); got != want {
		t.Errorf("report = %q\n원하는 것 = %q", got, want)
	}

	// 질의 하나가 오류로 끝나면 거기서 멈춘다. 그때까지의 출력은 남는다.
	path := writeSchema(t, "objects:\n  run: {table: runs, key: id, properties: [outcome]}\nqueries:\n"+
		"  - {name: a, description: 첫째, args: [count, run, outcome]}\n"+
		"  - {name: b, description: 둘째, args: [list, run, 'nope=1']}\n"+
		"  - {name: c, description: 셋째, args: [list, run]}\n")
	var out bytes.Buffer
	err = run([]string{"-s", path, "-C", root, "report"}, &out, quiet(), testNow)
	if err == nil || !strings.HasPrefix(err.Error(), "질의 b: ") || exitCode(err) != 1 {
		t.Errorf("오류 = %v", err)
	}
	if got := out.String(); !strings.HasPrefix(got, "# a: 첫째\nproject\toutcome\tcount\n") || !strings.Contains(got, "\n# b: 둘째\n") || strings.Contains(got, "# c") {
		t.Errorf("멈춘 report의 출력 = %q", got)
	}

	db := filepath.Join(root, "alpha", ".factory", "journal.db")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-d", db, "report"}, "report는 -C로 씁니다"},
		{[]string{"report"}, "report는 -C로 씁니다"},
		{[]string{"-C", root, "-json", "report"}, "report에는 -s와 -C만 씁니다"},
		{[]string{"-C", root, "-csv", "report"}, "report에는 -s와 -C만 씁니다"},
		{[]string{"-C", root, "-sum", "report"}, "report에는 -s와 -C만 씁니다"},
		{[]string{"-C", root, "-fail", "report"}, "report에는 -s와 -C만 씁니다"},
		{[]string{"-C", root, "report", "since=8w"}, "report는 인자를 받지 않습니다"},
	} {
		err := run(c.args, new(bytes.Buffer), quiet(), testNow)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v 오류 = %v", c.args, err)
		}
	}
}

// act <이름>은 액션의 조건에 맞는 객체마다 명령 틀을 채운 줄을 찍기만 한다. 값은 셸 작은따옴표로 감싼다.
// 팩토리는 사용량 한도로 멈춘 실행을 outcome=interrupted, cause=usage_limit으로 닫는다(software-factory pipeline.usageLimited).
func TestActProposesCommands(t *testing.T) {
	db := newJournal(t, journalDDL+"UPDATE runs SET outcome = 'interrupted', cause = 'usage_limit' WHERE id = 2;")
	if got, want := table(t, "act"), "retry-usage-limit\trun\t"; !strings.HasPrefix(got, want) ||
		!strings.HasSuffix(got, "\toutcome=interrupted cause=usage_limit\tfactory run {task_id}\n") {
		t.Errorf("act = %q", got)
	}
	if got, want := table(t, "-d", db, "act", "retry-usage-limit"), "key\tcommand\n2\tfactory run T-1\n"; got != want {
		t.Errorf("act retry-usage-limit = %q", got)
	}
	if got, want := table(t, "-d", db, "act", "retry-usage-limit", "started_at>=0w"), "key\tcommand\n"; got != want {
		t.Errorf("조건을 더한 act = %q", got)
	}

	// 2026-12-18 QA. 한도가 풀리고 같은 일감이 다시 돌아 올라간 뒤에도 옛 실행을 계속 제안했다.
	// latest_per: task_id는 같은 일감의 가장 최근 실행이 조건에 맞을 때만 낸다. 실행 1(T-1)은 뒤에 실행 2가 있어 빠진다.
	again := newJournal(t, journalDDL+"UPDATE runs SET outcome = 'interrupted', cause = 'usage_limit' WHERE id IN (1, 3);")
	if got, want := table(t, "-d", again, "act", "retry-usage-limit"), "key\tcommand\n3\tfactory run T-2\n"; got != want {
		t.Errorf("뒤에 실행이 있는 일감까지 제안함: %q", got)
	}

	// 묶을 값이 빈 실행은 서로 다른 일감으로 보고 각각 낸다.
	blank := newJournal(t, journalDDL+"UPDATE runs SET task_id = '', outcome = 'interrupted', cause = 'usage_limit' WHERE id IN (1, 2);")
	if got, want := table(t, "-d", blank, "act", "retry-usage-limit"), "key\tcommand\n1\tfactory run ''\n2\tfactory run ''\n"; got != want {
		t.Errorf("빈 task_id를 한 묶음으로 봄: %q", got)
	}

	// 셸에서 뜻이 바뀌는 글자가 든 값과 빈 값은 작은따옴표로 감싼다. 명령은 실행하지 않는다.
	made := filepath.Join(t.TempDir(), "made")
	path := writeSchema(t, "objects:\n  run: {table: runs, key: id, properties: [task_id, title, url, outcome]}\nactions:\n"+
		"  - {name: mark, description: 표시, on: run, when: ['outcome!=escalated'], command: 'touch "+made+"-{id} {title} {url} {task_id}'}\n")
	quoted := newJournal(t, journalDDL+"UPDATE runs SET title = 'it''s $(rm -rf x); 끝' WHERE id = 3;")
	want := "key\tcommand\n2\ttouch " + made + "-2 'hello 추가' https://example.test/pull/1 T-1\n" +
		"3\ttouch " + made + "-3 'it'\\''s $(rm -rf x); 끝' '' T-2\n"
	if got := table(t, "-s", path, "-d", quoted, "act", "mark"); got != want {
		t.Errorf("act mark = %q\n원하는 것 = %q", got, want)
	}
	if matches, _ := filepath.Glob(made + "*"); len(matches) > 0 {
		t.Errorf("명령이 실행됨: %v", matches)
	}
	root := newProjects(t)
	if got, want := table(t, "-s", path, "-C", root, "act", "mark", "task_id=T-2"),
		"project\tkey\tcommand\nalpha\t3\ttouch "+made+"-3 '다른 일감' '' T-2\nbeta\t3\ttouch "+made+"-3 '다른 일감' '' T-2\n"; got != want {
		t.Errorf("-C act = %q", got)
	}

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-d", db, "act", "nope"}, `액션 "nope"가 없습니다 (retry-usage-limit)`},
		{[]string{"-d", db, "-json", "act", "retry-usage-limit"}, "act에는 -s, -d, -C만 씁니다"},
		{[]string{"-d", db, "-csv", "act", "retry-usage-limit"}, "act에는 -s, -d, -C만 씁니다"},
		{[]string{"-d", db, "act", "retry-usage-limit", "nope=1"}, `조건 "nope=1"`},
		{[]string{"act", "retry-usage-limit"}, "-d로 저널 파일을"},
	} {
		err := run(c.args, new(bytes.Buffer), quiet(), testNow)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v 오류 = %v", c.args, err)
		}
	}
}

func TestLoadSchemaRejectsBadActions(t *testing.T) {
	head := "objects:\n  run: {table: runs, key: id, properties: [task_id, outcome]}\nactions:\n"
	if _, err := LoadSchema(writeSchema(t, head+"  - {name: ok-1, description: 맞음, on: run, when: [outcome=escalated], command: 'factory run {task_id}'}\n")); err != nil {
		t.Fatalf("맞는 정의의 오류 = %v", err)
	}
	for name, actions := range map[string]string{
		"이름 모양":      "  - {name: Big, description: 가, on: run, when: [outcome=x], command: echo}\n",
		"겹치는 이름":     "  - {name: a, description: 가, on: run, when: [outcome=x], command: echo}\n  - {name: a, description: 나, on: run, when: [outcome=x], command: echo}\n",
		"빈 설명":       "  - {name: a, on: run, when: [outcome=x], command: echo}\n",
		"모르는 종류":     "  - {name: a, description: 가, on: nope, when: [outcome=x], command: echo}\n",
		"빈 when":     "  - {name: a, description: 가, on: run, command: echo}\n",
		"읽을 수 없는 조건": "  - {name: a, description: 가, on: run, when: ['nope=1'], command: echo}\n",
		"빈 명령":       "  - {name: a, description: 가, on: run, when: [outcome=x]}\n",
		"두 줄 명령":     "  - {name: a, description: 가, on: run, when: [outcome=x], command: \"echo\\nrm\"}\n",
		"모르는 자리":     "  - {name: a, description: 가, on: run, when: [outcome=x], command: 'echo {title}'}\n",
		"자리 모양":      "  - {name: a, description: 가, on: run, when: [outcome=x], command: 'echo {Task_id}'}\n",
		"모르는 묶음":     "  - {name: a, description: 가, on: run, when: [outcome=x], latest_per: title, command: echo}\n",
	} {
		if _, err := LoadSchema(writeSchema(t, head+actions)); err == nil || !strings.Contains(err.Error(), "액션 ") {
			t.Errorf("%s: 오류 = %v", name, err)
		}
	}
}

// actLines는 act 출력에서 머리줄을 뺀 줄마다 command 칸(마지막 칸)을 돌려준다.
func actLines(out string) []string {
	_, after, _ := strings.Cut(out, "\n")
	var lines []string
	for _, line := range strings.Split(strings.TrimSuffix(after, "\n"), "\n") {
		if line != "" {
			lines = append(lines, line[strings.LastIndex(line, "\t")+1:])
		}
	}
	return lines
}

// runSh는 script를 dir에서 sh로 돌리고 표시 파일 mark가 생겼는지 돌려준다. sh가 문법 오류로 끝나도 표시 파일만 본다.
func runSh(t *testing.T, dir, mark, script string, stdin string) bool {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stdin)
	_ = cmd.Run()
	_, err := os.Stat(mark)
	_ = os.Remove(mark)
	return err == nil
}

// 자리표시자는 따옴표 밖의 자리에만 둔다. shellQuote가 붙인 작은따옴표가 틀의 따옴표와 짝을 이뤄 값이 따옴표 밖으로 나오기 때문이다.
// 틀이 거부되지 않으면 실제 sh로 돌려 값 안의 명령이 실행되는지(표시 파일이 생기는지)도 본다.
func TestLoadSchemaRejectsQuotedPlaceholders(t *testing.T) {
	dir := t.TempDir()
	mark := filepath.Join(dir, "mark")
	db := newJournal(t, journalDDL+"UPDATE runs SET task_id = 'a b''$(touch "+mark+")''' WHERE id = 1;"+
		"UPDATE runs SET task_id = 'x;touch "+mark+"' WHERE id = 2;")
	head := "objects:\n  run: {table: runs, key: id, properties: [task_id, outcome]}\nactions:\n" +
		"  - {name: a, description: 가, on: run, when: ['outcome!=zzz'], command: %s}\n"
	for _, command := range []string{
		`'echo "{task_id}"'`,
		`"echo '{task_id}'"`,
		`'echo "x {task_id} y"'`,
		"'echo `{task_id}`'",
		`'echo $({task_id})'`,
		`'echo $(echo "a)" {task_id})'`,
		`'echo ${task_id}'`,
		`'echo \{task_id}'`,
	} {
		path := writeSchema(t, fmt.Sprintf(head, command))
		_, err := LoadSchema(path)
		if err != nil && strings.Contains(err.Error(), "액션 a: ") && strings.Contains(err.Error(), "{task_id}") {
			continue
		}
		t.Errorf("%s: 오류 = %v", command, err)
		if err != nil {
			continue
		}
		var out bytes.Buffer
		if err := run([]string{"-s", path, "-d", db, "act", "a"}, &out, quiet(), testNow); err != nil {
			t.Fatal(err)
		}
		for _, line := range actLines(out.String()) {
			if runSh(t, dir, mark, line, "") {
				t.Errorf("%s: sh가 값 안의 명령을 실행함: %s", command, line)
			}
		}
	}

	// 따옴표 밖의 자리, = 뒤, 따옴표를 닫은 뒤, 이스케이프한 따옴표 뒤, 닫힌 $(...) 뒤는 받는다.
	for _, command := range []string{
		`'echo {task_id}'`,
		`'echo --id={task_id} "다음" {outcome}'`,
		`"echo 'a)' {task_id}"`,
		`'echo \"{task_id}'`,
		`'echo $(date) {task_id}'`,
	} {
		if _, err := LoadSchema(writeSchema(t, fmt.Sprintf(head, command))); err != nil {
			t.Errorf("%s: 오류 = %v", command, err)
		}
	}
}

// captureNotices는 표준 오류로 갈 알림 줄을 테스트 동안 buf에 모은다.
func captureNotices(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	saved := notices
	notices = &buf
	t.Cleanup(func() { notices = saved })
	return &buf
}

// act는 key, project, 채울 값에 제어 문자가 든 객체를 건너뛰고 표준 오류에 한 줄로 알린다.
// key 칸의 탭이 command 칸을 밀어내 cut -f로 고른 칸이 값 안의 명령이 되기 때문이다.
func TestActSkipsControlCharacters(t *testing.T) {
	dir := t.TempDir()
	mark := filepath.Join(dir, "mark")
	path := writeSchema(t, "objects:\n  task: {table: runs, key: task_id, properties: [title, outcome]}\nactions:\n"+
		"  - {name: a, description: 가, on: task, when: ['outcome!=zzz'], command: 'echo {title}'}\n")
	db := newJournal(t, journalDDL+"UPDATE runs SET task_id = 'K'||char(9)||'touch "+mark+";#' WHERE id = 1;"+
		"UPDATE runs SET task_id = 'L'||char(10)||'touch "+mark+";#' WHERE id = 2;"+
		"UPDATE runs SET title = 'x'||char(13)||'y' WHERE id = 3;")
	got := captureNotices(t)
	out := table(t, "-s", path, "-d", db, "act", "a")
	if out != "key\tcommand\n" {
		t.Errorf("act = %q", out)
	}
	for _, s := range []string{"\"K\\ttouch ", "\"L\\ntouch ", "\"T-2\"", "key에 제어 문자", "{title}의 값에 제어 문자"} {
		if !strings.Contains(got.String(), s) {
			t.Errorf("알림에 %q가 없음: %q", s, got.String())
		}
	}
	if n := strings.Count(got.String(), "\n"); n != 3 || !strings.HasPrefix(got.String(), "알림: 액션 a: ") {
		t.Errorf("알림 = %q", got.String())
	}
	if runSh(t, dir, mark, "tail -n +2 | cut -f2 | sh", out) {
		t.Error("cut -f2 | sh가 key 안의 명령을 실행함")
	}

	// 폴더 이름(project)에 탭이 들면 그 프로젝트의 객체를 모두 건너뛴다. 다른 프로젝트는 그대로다.
	root := newProjects(t)
	if err := os.Rename(filepath.Join(root, "beta"), filepath.Join(root, "b\tx")); err != nil {
		t.Fatal(err)
	}
	got.Reset()
	if out, want := table(t, "-s", path, "-C", root, "act", "a", "task_id=T-2"), "project\tkey\tcommand\nalpha\tT-2\techo '다른 일감'\n"; out != want {
		t.Errorf("-C act = %q", out)
	}
	if !strings.Contains(got.String(), "\"b\\tx\"") || !strings.Contains(got.String(), "project에 제어 문자") {
		t.Errorf("project 알림 = %q", got.String())
	}
}

// 채울 값이 -로 시작하면 따옴표로 감싸도 명령이 옵션으로 읽으므로 act가 그 객체를 건너뛰고 알린다.
// key는 명령 틀에 쓰지 않으면 -로 시작해도 그대로 낸다. 값 가운데의 -는 그대로다.
func TestActSkipsDashValues(t *testing.T) {
	path := writeSchema(t, "objects:\n  task: {table: runs, key: task_id, properties: [title, outcome]}\nactions:\n"+
		"  - {name: a, description: 가, on: task, when: ['outcome!=zzz'], command: 'factory note {title}'}\n")
	db := newJournal(t, journalDDL+"UPDATE runs SET title = '--help' WHERE task_id = 'T-1';"+
		"UPDATE runs SET task_id = '-k', title = 'a-b' WHERE id = 3;")
	got := captureNotices(t)
	if out, want := table(t, "-s", path, "-d", db, "act", "a"), "key\tcommand\n-k\tfactory note a-b\n"; out != want {
		t.Errorf("act = %q", out)
	}
	if want := "알림: 액션 a: task \"T-1\": {title}의 값이 -로 시작해 건너뜁니다\n"; got.String() != want {
		t.Errorf("알림 = %q", got.String())
	}
}

// 탭 표는 key와 project 칸을 저널과 폴더 이름 그대로 쓰고 나머지 칸만 oneLine을 거친다. v0.6(-csv 전)의 출력과 같다.
// 찍힌 key로 show를 하고 찍힌 project로 폴더를 찾기 때문이다. 값 안의 줄바꿈과 탭은 공백 하나가 되어 줄이 나뉘지 않는다.
func TestTabTableKeepsKeyAndProject(t *testing.T) {
	db := newJournal(t, journalDDL+"UPDATE runs SET task_id = '  sp  ace ', title = 'a'||char(10)||'b'||char(9)||' c', detail = 'a'||char(10)||'b'||char(9)||' c' WHERE task_id = 'T-1';")
	if got, want := table(t, "-d", db, "list", "task", "task_id=  sp  ace "), "key\ttitle\n  sp  ace \ta b c\n"; got != want {
		t.Errorf("list task = %q", got)
	}
	if got, want := table(t, "-d", db, "count", "run", "detail,task_id", "outcome!="), "detail\ttask_id\tcount\na b c\tsp ace\t2\n"; got != want {
		t.Errorf("count = %q", got)
	}
	root := newProjects(t)
	if err := os.Rename(filepath.Join(root, "beta"), filepath.Join(root, "b  x")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-C", root, "count", "run", "task_id", "task_id=T-2"}, "project\ttask_id\tcount\nalpha\tT-2\t1\nb  x\tT-2\t1\n"},
		{[]string{"-C", root, "list", "task", "task_id=T-2"}, "project\tkey\ttitle\nalpha\tT-2\t다른 일감\nb  x\tT-2\t다른 일감\n"},
		{[]string{"-C", root, "-wide", "count", "run", "task_id,outcome", "task_id=T-2"}, "project\ttask_id\t\nalpha\tT-2\t1\nb  x\tT-2\t1\n"},
	} {
		if got := table(t, c.args...); got != c.want {
			t.Errorf("%v = %q", c.args, got)
		}
	}
}

// -csv는 글자 칸의 값이 =, +, -, @, 탭, CR로 시작하면 앞에 '를 붙여 스프레드시트가 수식으로 읽지 않게 한다.
// 숫자 속성, 시각, count와 그 뒤의 칸(-stat, -ratio, -delta)은 그대로다. 탭 표는 바뀌지 않는다.
func TestCSVEscapesFormulas(t *testing.T) {
	db := newJournal(t, journalDDL+`UPDATE runs SET task_id = '=HYPERLINK("http://evil","x")', cause = '@SUM(1)', detail = '+cmd',
		url = char(9)||'u', settled = char(13)||'s', merge_sha = '-m', attempts = -1 WHERE id = 1;`)
	read := func(args ...string) [][]string {
		t.Helper()
		r := csv.NewReader(strings.NewReader(table(t, args...)))
		r.FieldsPerRecord = -1
		records, err := r.ReadAll()
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return records
	}
	o := open(t, journalDDL).schema.Objects["run"]
	cell := func(record []string, name string) string { return record[1+slices.Index(o.Properties, name)] }
	got := read("-d", db, "-csv", "list", "run", "outcome=escalated")
	for name, want := range map[string]string{
		"task_id": `'=HYPERLINK("http://evil","x")`, "cause": "'@SUM(1)", "detail": "'+cmd", "url": "'\tu", "settled": "'\rs", "merge_sha": "'-m",
		"attempts": "-1",
	} {
		if v := cell(got[1], name); v != want {
			t.Errorf("list %s = %q, 원하는 것 %q", name, v, want)
		}
	}
	if v := cell(got[1], "started_at"); v == "" || strings.HasPrefix(v, "'") {
		t.Errorf("list started_at = %q", v)
	}
	if got := read("-d", db, "-csv", "list", "task", "title=hello 추가"); got[1][0] != `'=HYPERLINK("http://evil","x")` {
		t.Errorf("list task의 key = %q", got[1])
	}
	for _, c := range []struct {
		args []string
		want [][]string
	}{
		{[]string{"count", "run", "cause"}, [][]string{{"cause", "count"}, {"", "2"}, {"'@SUM(1)", "1"}}},
		{[]string{"count", "run", "attempts", "outcome=escalated"}, [][]string{{"attempts", "count"}, {"-1", "1"}}},
		{[]string{"-wide", "count", "run", "outcome,cause", "outcome=escalated"}, [][]string{{"outcome", "'@SUM(1)"}, {"escalated", "1"}}},
		{[]string{"-stat", "attempts", "count", "run", "cause", "outcome=escalated"}, [][]string{{"cause", "count", "min", "median", "max", "total"}, {"'@SUM(1)", "1", "-1", "-1", "-1", "-1"}}},
	} {
		if got := read(append([]string{"-d", db, "-csv"}, c.args...)...); !slices.EqualFunc(got, c.want, slices.Equal) {
			t.Errorf("-csv %v = %q", c.args, got)
		}
	}
	if got := table(t, "-d", db, "count", "run", "cause"); got != "cause\tcount\n\t2\n@SUM(1)\t1\n" {
		t.Errorf("탭 표 = %q", got)
	}

	root := newProjects(t)
	if err := os.Rename(filepath.Join(root, "beta"), filepath.Join(root, "=p")); err != nil {
		t.Fatal(err)
	}
	if got := read("-C", root, "-csv", "count", "run", "task_id", "task_id=T-2"); !slices.EqualFunc(got, [][]string{{"project", "task_id", "count"}, {"'=p", "T-2", "1"}, {"alpha", "T-2", "1"}}, slices.Equal) {
		t.Errorf("-C -csv = %q", got)
	}
}

// 저장된 질의의 인자에 report를 넣지 않는다. report가 그 질의를 다시 돌려 끝없이 되부르다 스택이 넘쳐 종료 코드 2로 죽기 때문이다.
// 매개변수로 펼친 인자도 같다.
func TestQueryRejectsReport(t *testing.T) {
	head := "objects:\n  run: {table: runs, key: id, properties: [outcome]}\nqueries:\n"
	for name, queries := range map[string]string{
		"report":     "  - {name: loop, description: 가, args: [report]}\n",
		"기본값 report": "  - {name: loop, description: 가, params: {cmd: report}, args: ['{cmd}']}\n",
	} {
		if _, err := LoadSchema(writeSchema(t, head+queries)); err == nil || !strings.Contains(err.Error(), "질의 loop: ") || !strings.Contains(err.Error(), "report") {
			t.Errorf("%s: 오류 = %v", name, err)
		}
	}
	path := writeSchema(t, head+"  - {name: pick, description: 가, params: {cmd: list}, args: ['{cmd}', run]}\n")
	err := run([]string{"-s", path, "-C", newProjects(t), "q", "pick", "cmd=report"}, new(bytes.Buffer), quiet(), testNow)
	if err == nil || !strings.Contains(err.Error(), "질의 pick") || !strings.Contains(err.Error(), "report") {
		t.Errorf("cmd=report 오류 = %v", err)
	}
}

// -fail은 명령줄에서만 준다. 질의의 인자에 들면 report가 결과 있는 그 질의에서 멈추고 오류(1)로 끝나기 때문이다.
func TestQueryRejectsFail(t *testing.T) {
	head := "objects:\n  run: {table: runs, key: id, properties: [outcome]}\nqueries:\n"
	for _, arg := range []string{"-fail", "--fail", "-fail=true", "-fail=false"} {
		_, err := LoadSchema(writeSchema(t, head+"  - {name: zfail, description: 가, args: ['"+arg+"', list, run]}\n"))
		if err == nil || !strings.Contains(err.Error(), "질의 zfail: ") || !strings.Contains(err.Error(), "-fail") {
			t.Errorf("%s: 오류 = %v", arg, err)
		}
	}
	path := writeSchema(t, head+"  - {name: pick, description: 가, params: {opt: -json}, args: ['{opt}', list, run]}\n")
	err := run([]string{"-s", path, "-C", newProjects(t), "q", "pick", "opt=-fail"}, new(bytes.Buffer), quiet(), testNow)
	if err == nil || !strings.Contains(err.Error(), "질의 pick") || exitCode(err) != 1 {
		t.Errorf("opt=-fail 오류 = %v", err)
	}
}

// -ratio에 빈 조건을 주면 사용법 오류다. 셸 변수가 빈 채로 넘어간 스크립트가 비율 없는 count를 받고 성공으로 끝나지 않게 한다.
func TestRatioRejectsEmptyCondition(t *testing.T) {
	db := newJournal(t, journalDDL)
	for _, args := range [][]string{
		{"-d", db, "-ratio", "", "count", "run", "outcome"},
		{"-d", db, "-ratio=", "count", "run", "outcome"},
	} {
		var out bytes.Buffer
		err := run(args, &out, quiet(), testNow)
		if err == nil || !strings.Contains(err.Error(), "-ratio") || exitCode(err) != 1 || out.Len() != 0 {
			t.Errorf("%v 오류 = %v, 출력 = %q", args, err, out.String())
		}
	}
}

// shellQuote는 셸에서 뜻이 있는 글자가 하나만 든 값도 작은따옴표로 감싼다. sh가 받은 낱말은 값 그대로다.
func TestShellQuoteSingleCharacters(t *testing.T) {
	for v, want := range map[string]string{
		"a;b": "'a;b'", "a$b": "'a$b'", "a(b": "'a(b'", "a)b": "'a)b'", "a'b": `'a'\''b'`, "~x": "'~x'",
		"a`b": "'a`b'", "a|b": "'a|b'", "a&b": "'a&b'", "a*b": "'a*b'", "a\\b": `'a\b'`, "a b": "'a b'", "": "''",
		"T-1": "T-1", "a.b/c:d@e%f+g=h,i_j": "a.b/c:d@e%f+g=h,i_j",
	} {
		if got := shellQuote(v); got != want {
			t.Errorf("shellQuote(%q) = %s, 원하는 것 %s", v, got, want)
		}
		out, err := exec.Command("sh", "-c", "printf '%s' "+shellQuote(v)).Output()
		if err != nil || string(out) != v {
			t.Errorf("sh가 받은 %s = %q, %v", shellQuote(v), out, err)
		}
	}
}

// failWriter는 쓰기마다 오류를 내는 표준 오류 자리다.
type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("쓰기 실패") }

// act가 건너뛴 객체의 알림을 쓰지 못하면 그 사실이 사라지므로 오류(종료 코드 1)로 끝난다.
func TestActFailsWhenNoticeIsLost(t *testing.T) {
	saved := notices
	notices = failWriter{}
	t.Cleanup(func() { notices = saved })
	path := writeSchema(t, "objects:\n  run: {table: runs, key: id, properties: [task_id, outcome]}\nactions:\n"+
		"  - {name: a, description: 가, on: run, when: ['outcome!=zzz'], command: 'factory run {task_id}'}\n")
	db := newJournal(t, journalDDL+"UPDATE runs SET task_id = '--help' WHERE id = 1;")
	err := run([]string{"-s", path, "-d", db, "act", "a"}, new(bytes.Buffer), quiet(), testNow)
	if err == nil || !strings.Contains(err.Error(), "쓰기 실패") || exitCode(err) != 1 {
		t.Errorf("오류 = %v", err)
	}
	captureNotices(t)
	if err := run([]string{"-s", path, "-d", db, "act", "a"}, new(bytes.Buffer), quiet(), testNow); err != nil {
		t.Errorf("알림을 쓸 수 있을 때의 오류 = %v", err)
	}
}
