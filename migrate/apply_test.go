//go:build integration

package migrate

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ontology/defs"
)

// 배포에서 쓰는 마이그레이션 도구. 계약이 바뀌면 커밋을 올림.
const botMigrate = "github.com/bot-loop/bot-deploy/tools/migrate@43f526c95851ebc7f3adbe53b419ab9078922230"

// catalog는 표 모양을 한 줄씩 냄. 열의 순서는 더한 순서라 뺌.
const catalog = `
SELECT concat_ws(' ', attrelid::regclass, attname, format_type(atttypid, atttypmod), attnotnull, pg_get_expr(adbin, adrelid))
  FROM pg_attribute JOIN pg_class c ON c.oid = attrelid LEFT JOIN pg_attrdef ON adrelid = attrelid AND adnum = attnum
 WHERE relkind = 'r' AND relnamespace = 'public'::regnamespace AND attnum > 0 AND NOT attisdropped
UNION ALL
SELECT concat_ws(' ', conrelid::regclass, conname, convalidated, pg_get_constraintdef(oid))
  FROM pg_constraint WHERE connamespace = 'public'::regnamespace
UNION ALL
SELECT indexdef FROM pg_indexes WHERE schemaname = 'public'
UNION ALL
SELECT concat_ws(' ', objoid::regclass, objsubid <> 0, description) FROM pg_description WHERE classoid = 'pg_class'::regclass
   AND objoid IN (SELECT oid FROM pg_class WHERE relnamespace = 'public'::regnamespace)
 ORDER BY 1`

func psql(t *testing.T, db, sql string) string {
	t.Helper()
	cmd := exec.Command("psql", "-X", "-v", "ON_ERROR_STOP=1", "-At", "-d", db, "-c", sql)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("psql: %v\n%s", err, out)
	}
	return string(out)
}

func freshDB(t *testing.T, name string) string {
	t.Helper()
	psql(t, "postgres", "DROP DATABASE IF EXISTS "+name)
	psql(t, "postgres", "CREATE DATABASE "+name)
	t.Cleanup(func() { psql(t, "postgres", "DROP DATABASE "+name) })
	return name
}

// deploy는 파일 전부를 배포 하나로 적용함. PG* 환경 변수는 부르는 쪽이 줌.
func deploy(t *testing.T, tool, db, release string, files []File) {
	t.Helper()
	dir := t.TempDir()
	password := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(password, []byte(os.Getenv("PGPASSWORD")), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f.Name), []byte(f.SQL), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(tool, "up", "-dir", dir)
	cmd.Env = append(os.Environ(), "MIGRATE_SERVICE=ontology", "MIGRATE_RELEASE="+release,
		"MIGRATE_PASSWORD_FILE="+password, "PGDATABASE="+db)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("배포 %s: %v\n%s", release, err, out)
	}
}

// 저장소의 정의에서 시작해 배포 셋을 차례로 적용한 DB가 마지막 정의로 한 번에 만든 DB와 같은지 봄.
func TestApply(t *testing.T) {
	bin := t.TempDir()
	install := exec.Command("go", "install", botMigrate)
	install.Env = append(os.Environ(), "GOBIN="+bin)
	if out, err := install.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	tool := filepath.Join(bin, "migrate")

	load := func() defs.Set {
		set, err := validator(t).LoadSet(os.DirFS(".."))
		if err != nil {
			t.Fatal(err)
		}
		// 있던 유형에 없는 이름만 씀. 예약어, 목록 enum, 링크까지 한 번씩 지나감.
		set.Objects["Gone"] = defs.Object{Name: "Gone", IDPrefix: "gone", Properties: set.Objects["Repo"].Properties}
		set.Objects["Kept"] = defs.Object{Name: "Kept", IDPrefix: "kept", Properties: map[string]defs.Property{
			"id": {Type: "string"}, "source_system": {Type: "string"}, "source_version": {Type: "string"},
			"observed_at": {Type: "timestamp"}, "deleted_at": {Type: "timestamp"}, "markings": {Type: "string", List: true},
			"old":   {Type: "enum", Values: []string{"a"}},
			"kind":  {Type: "enum", Values: []string{"a", "it's"}},
			"kinds": {Type: "enum", List: true, Values: []string{"a"}},
			"open":  {Type: "enum", Values: []string{"a"}},
		}}
		set.Links["gone"] = defs.Link{Name: "gone", Ends: []defs.End{{From: []string{"Gone"}, To: []string{"Kept"}}}}
		return set
	}
	first, second, third := load(), load(), load()
	change := func(set defs.Set) map[string]defs.Property {
		kept := set.Objects["Kept"].Properties
		kept["kind"] = defs.Property{Type: "enum", Values: []string{"it's", "a", "b"}}
		kept["kinds"] = defs.Property{Type: "enum", List: true, Values: []string{"a", "b"}}
		kept["open"] = defs.Property{Type: "string"}
		kept["limit"] = defs.Property{Type: "enum", Values: []string{"x"}}
		kept["user"] = defs.Property{Type: "json"}
		return kept
	}
	kept := change(second)
	old := kept["old"]
	old.Deprecated = true
	kept["old"] = old
	gone, goneLink := second.Objects["Gone"], second.Links["gone"]
	gone.Deprecated, goneLink.Deprecated = true, true
	second.Objects["Gone"], second.Links["gone"] = gone, goneLink
	delete(change(third), "old")
	delete(third.Objects, "Gone")
	delete(third.Links, "gone")

	stepped := freshDB(t, "migrate_gen_stepped")
	var files []File
	previous := defs.Set{}
	for i, set := range []defs.Set{first, second, third} {
		drafts, err := Draft(previous, set, files, "step")
		if err != nil {
			t.Fatal(err)
		}
		if len(drafts) == 0 {
			t.Fatalf("배포 %d의 초안이 없음", i+1)
		}
		files = append(files, drafts...)
		deploy(t, tool, stepped, "r"+number(i+1), files)
		previous = set
		if i == 0 {
			psql(t, stepped, `INSERT INTO obj_kept (id, source_system, source_version, observed_at, markings, "old", "kind", "kinds")
				VALUES ('kept:1', 's', '1', now(), '{}', 'a', 'it''s', '{a}')`)
		}
	}
	direct := freshDB(t, "migrate_gen_direct")
	drafts, err := Draft(defs.Set{}, third, nil, "step")
	if err != nil {
		t.Fatal(err)
	}
	deploy(t, tool, direct, "r1", drafts)

	got, want := psql(t, stepped, catalog), psql(t, direct, catalog)
	if got != want {
		t.Errorf("차례로 적용한 표가 한 번에 만든 표와 다름\n%s", diff(got, want))
	}
	if n := strings.Count(want, "\n"); n < 500 {
		t.Errorf("견준 줄이 %d개뿐임", n)
	}
	for sql, constraint := range map[string]string{
		`UPDATE obj_kept SET "kind" = 'c'`:      "obj_kept_kind_check",
		`UPDATE obj_kept SET "kinds" = '{a,c}'`: "obj_kept_kinds_check",
		`UPDATE obj_kept SET "limit" = 'y'`:     "obj_kept_limit_check",
	} {
		out, err := exec.Command("psql", "-X", "-d", stepped, "-v", "ON_ERROR_STOP=1", "-c", sql).CombinedOutput()
		if err == nil || !strings.Contains(string(out), constraint) {
			t.Errorf("%s: 오류 %v, %s", sql, err, out)
		}
	}
}

func diff(got, want string) string {
	var lines []string
	for _, side := range [][3]string{{"+", got, want}, {"-", want, got}} {
		for line := range strings.Lines(side[1]) {
			if !strings.Contains("\n"+side[2], "\n"+line) {
				lines = append(lines, side[0]+line)
			}
		}
	}
	return strings.Join(lines, "")
}
