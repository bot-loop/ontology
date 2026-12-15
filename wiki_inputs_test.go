package main

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// 저장된 질의 used-pages는 기간 안에 지시에 들어간(dropped=0) 페이지별 실행 수를 모든 프로젝트에서 합쳐 낸다.
// 첫 칸이 llm-wiki --unused-norms의 입력(한 줄에 규범 파일 이름 하나)이 된다.
func TestUsedPagesQuery(t *testing.T) {
	root := newProjects(t)
	recent := testNow.AddDate(0, 0, -3).UnixMilli()
	old := time.Date(2026, 8, 1, 10, 0, 0, 0, time.Local).UnixMilli()
	for project, rows := range map[string][]any{
		"alpha": {1, 2, "배포 절차.md", 0, recent, 2, 2, "리뷰 규칙.md", 1, recent, 3, 1, "옛 규범.md", 0, old},
		"beta":  {1, 2, "배포 절차.md", 0, recent, 2, 1, "리뷰 규칙.md", 0, recent},
	} {
		db, err := sql.Open("sqlite", filepath.Join(root, project, ".factory", "journal.db"))
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < len(rows); i += 5 {
			if _, err := db.Exec(`INSERT INTO context_pages (id, run_id, page, dropped, started_at) VALUES (?, ?, ?, ?, ?)`, rows[i:i+5]...); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}

	want := "page\tcount\n배포 절차.md\t2\n리뷰 규칙.md\t1\n"
	if got := table(t, "-C", root, "q", "used-pages"); got != want {
		t.Errorf("q used-pages = %q, 원하는 것 = %q", got, want)
	}
	if got, typed := table(t, "-C", root, "q", "used-pages"), table(t, "-C", root, "-sum", "count", "context", "page", "dropped=0", "started_at>=90d"); got != typed {
		t.Errorf("q used-pages = %q, 손으로 친 명령 = %q", got, typed)
	}
	if got := table(t, "-C", root, "q", "used-pages", "since=2026-07-01"); got != "page\tcount\n배포 절차.md\t2\n리뷰 규칙.md\t1\n옛 규범.md\t1\n" {
		t.Errorf("q used-pages since=2026-07-01 = %q", got)
	}
}

// used-pages의 기본 기간은 90일이다. 60일 전에 들어간 페이지는 나오고 100일 전에 들어간 페이지는 빠진다.
func TestUsedPagesDefaultSince(t *testing.T) {
	root := newProjects(t)
	db, err := sql.Open("sqlite", filepath.Join(root, "alpha", ".factory", "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		page string
		days int
	}{{"60일 전.md", 60}, {"100일 전.md", 100}} {
		if _, err := db.Exec(`INSERT INTO context_pages (run_id, page, dropped, started_at) VALUES (1, ?, 0, ?)`,
			r.page, testNow.AddDate(0, 0, -r.days).UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if got := table(t, "-C", root, "q", "used-pages"); got != "page\tcount\n60일 전.md\t1\n" {
		t.Errorf("q used-pages = %q", got)
	}
	if got := table(t, "-C", root, "q", "used-pages", "since=120d"); got != "page\tcount\n100일 전.md\t1\n60일 전.md\t1\n" {
		t.Errorf("q used-pages since=120d = %q", got)
	}
}
