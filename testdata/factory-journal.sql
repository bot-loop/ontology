-- software-factory의 journal.Open이 빈 파일에 만든 저널의 표 정의(sqlite_master의 sql 그대로).
-- contract_test.go가 이 정의로 빈 저널을 만들어 schema.yaml이 읽는 열이 모두 있는지 본다.
--
-- 커밋: software-factory 3744144895911dc6bbd2785e6e305e47e57d3690 (origin/112-review-fixes, 2026-12-14)
-- 만든 날: 2026-12-14, go1.27.4 darwin/arm64
-- 더한 표: shadow_merges만 커밋 faf0127b734271921aee52fcfdb33470b526196b(2026-12-23, go1.27.5)의 출력에서 옮겨 끝에 붙였다.
--   그 커밋의 runs.factory_version, runs.agent_version, findings는 schema.yaml이 읽지 않아 옮기지 않았다.
-- 만든 방법:
--   git -C ~/Desktop/software-factory worktree add --detach ~/.cache/wt-sf112 <커밋>
--   아래 프로그램을 ~/.cache/wt-sf112/zz-dumpddl/main.go로 두고 (팩토리의 internal 패키지라 그 모듈 안에서만 빌드된다)
--   cd ~/.cache/wt-sf112 && go run ./zz-dumpddl "$(mktemp -d)/journal.db" > <이 저장소>/testdata/factory-journal.sql
--   (매번 새 파일이어야 한다. 있던 파일이면 빈 파일에 만든 정의 대신 그 파일의 정의가 찍힌다)
--   이 머리 주석을 다시 붙이고 git -C ~/Desktop/software-factory worktree remove --force ~/.cache/wt-sf112
-- 갱신: 팩토리를 올릴 때 새 커밋으로 다시 뽑는다. go test가 실패하면 schema.yaml(또는 store_test.go의 journalDDL)을 고친다.
--
-- 프로그램:
--   // 저널을 새로 만들고 sqlite_master의 표와 색인 정의를 SQL로 찍는다.
--   package main
--
--   import (
--   	"database/sql"
--   	"fmt"
--   	"os"
--
--   	"software-factory/internal/journal"
--
--   	_ "modernc.org/sqlite"
--   )
--
--   func main() {
--   	j, err := journal.Open(os.Args[1])
--   	if err != nil {
--   		panic(err)
--   	}
--   	if err := j.Close(); err != nil {
--   		panic(err)
--   	}
--   	db, err := sql.Open("sqlite", os.Args[1])
--   	if err != nil {
--   		panic(err)
--   	}
--   	rows, err := db.Query(`SELECT sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY rowid`)
--   	if err != nil {
--   		panic(err)
--   	}
--   	for rows.Next() {
--   		var s string
--   		if err := rows.Scan(&s); err != nil {
--   			panic(err)
--   		}
--   		fmt.Printf("%s;\n", s)
--   	}
--   	if err := rows.Err(); err != nil {
--   		panic(err)
--   	}
--   }

CREATE TABLE runs (
	id          INTEGER PRIMARY KEY,
	task_id     TEXT    NOT NULL,
	title       TEXT    NOT NULL,
	started_at  INTEGER NOT NULL,
	ended_at    INTEGER,
	outcome     TEXT    NOT NULL DEFAULT '',
	attempts    INTEGER NOT NULL DEFAULT 0,
	url         TEXT    NOT NULL DEFAULT '',
	detail      TEXT    NOT NULL DEFAULT '',
	bug         INTEGER NOT NULL DEFAULT 0,
	settled     TEXT    NOT NULL DEFAULT '',
	reminded_at INTEGER NOT NULL DEFAULT 0,
	settled_at  INTEGER NOT NULL DEFAULT 0,
	cost_micros INTEGER NOT NULL DEFAULT 0,
	pushed_sha  TEXT    NOT NULL DEFAULT '',
	merged_head TEXT    NOT NULL DEFAULT '',
	cause       TEXT    NOT NULL DEFAULT '',
	base_sha    TEXT    NOT NULL DEFAULT '',
	ci_sha      TEXT    NOT NULL DEFAULT '',
	merge_sha   TEXT    NOT NULL DEFAULT '',
	reverted_at INTEGER NOT NULL DEFAULT 0,
	merged_at   INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE steps (
	id         INTEGER PRIMARY KEY,
	run_id     INTEGER NOT NULL REFERENCES runs(id),
	attempt    INTEGER NOT NULL,
	name       TEXT    NOT NULL,
	ok         INTEGER NOT NULL,
	detail     TEXT    NOT NULL,
	started_at INTEGER NOT NULL,
	ended_at   INTEGER NOT NULL,
	cost_micros INTEGER NOT NULL DEFAULT 0,
	turns       INTEGER NOT NULL DEFAULT 0,
	model       TEXT    NOT NULL DEFAULT '',
	prompt_sha  TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX steps_run ON steps(run_id, name);
CREATE TABLE context_pages (
	id         INTEGER PRIMARY KEY,
	run_id     INTEGER NOT NULL REFERENCES runs(id),
	page       TEXT    NOT NULL,
	dropped    INTEGER NOT NULL DEFAULT 0,
	started_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX context_pages_run ON context_pages(run_id);
CREATE TABLE checks (
	name       TEXT    PRIMARY KEY,
	task_id    TEXT    NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE TABLE shadow_merges (
	run_id      INTEGER PRIMARY KEY REFERENCES runs(id),
	risk        TEXT    NOT NULL,
	would_merge INTEGER NOT NULL,
	reason      TEXT    NOT NULL DEFAULT '',
	created_at  INTEGER NOT NULL
);
