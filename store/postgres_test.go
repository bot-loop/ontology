//go:build integration

package store

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ontology/defs"
)

// 배포에서 쓰는 도구와 역할. 도구의 다음 판은 TLS 서버를 요구해 이 판을 씀. 권한을 맞추는 단계는 아래에서 직접 실행함.
const (
	botMigrate = "github.com/bot-loop/bot-deploy/tools/migrate@43f526c95851ebc7f3adbe53b419ab9078922230"
	botDeploy  = "github.com/bot-loop/bot-deploy@249534ca9c9781b3b252c5df3c5fa51fd2b32485"
)

const (
	database = "ontology" // bot-deploy의 권한 SQL이 이 이름을 씀
	owner    = "ontology"
	password = "test"
)

func run(t *testing.T, cmd *exec.Cmd) string {
	t.Helper()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", cmd.Path, err, out)
	}
	return string(out)
}

func psql(args ...string) *exec.Cmd {
	return exec.Command("psql", append([]string{"-X", "-q", "-A", "-t", "-v", "ON_ERROR_STOP=1"}, args...)...)
}

// as는 역할의 비밀번호로 접속하는 psql. user가 비면 PG* 환경 변수의 superuser임.
func as(user string, args ...string) *exec.Cmd {
	cmd := psql(append([]string{"-d", database}, args...)...)
	if user != "" {
		cmd.Env = append(os.Environ(), "PGUSER="+user, "PGPASSWORD="+password)
	}
	return cmd
}

// denied는 문장이 권한 때문에 거부되는지 봄.
func denied(t *testing.T, user, sql string) {
	t.Helper()
	out, err := as(user, "-c", sql).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "permission denied") {
		t.Errorf("%s의 %s: 오류 %v, %s", user, sql, err, out)
	}
}

func definitions(t *testing.T) defs.Set {
	t.Helper()
	schema, err := os.ReadFile("../schema/ontology.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := defs.NewValidator(schema)
	if err != nil {
		t.Fatal(err)
	}
	set, err := v.LoadSet(os.DirFS(".."))
	if err != nil {
		t.Fatal(err)
	}
	return set
}

// deploy는 bot-deploy의 순서대로 역할, 마이그레이션, 접속 권한을 적용함.
// 역할은 서버 전체에 생기므로 버려도 되는 서버에서만 실행함. 같은 이름의 DB가 있으면 실패함.
func deploy(t *testing.T) {
	t.Helper()
	var module struct{ Dir string }
	download, err := exec.Command("go", "mod", "download", "-json", botDeploy).Output()
	if err != nil {
		t.Fatalf("bot-deploy를 받지 못함: %v\n%s", err, download)
	}
	if err := json.Unmarshal(download, &module); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	install := exec.Command("go", "install", botMigrate)
	install.Env = append(os.Environ(), "GOBIN="+bin)
	run(t, install)

	run(t, psql("-d", "postgres", "-c", "CREATE DATABASE "+database))
	t.Cleanup(func() {
		run(t, psql("-d", "postgres", "-c", "DROP DATABASE "+database))
		run(t, psql("-d", "postgres", "-c", `DO $$ DECLARE r name; BEGIN
			FOR r IN SELECT rolname FROM pg_roles WHERE rolname LIKE 'ontology%' LOOP EXECUTE format('DROP ROLE %I', r); END LOOP; END $$`))
	})
	roles := psql("-d", "postgres", "-f", filepath.Join(module.Dir, "sql/roles/create/ontology.sql"))
	roles.Env = os.Environ()
	for _, name := range []string{owner, "ontology_analyst", "ontology_api", "ontology_derive", "ontology_sync"} {
		roles.Env = append(roles.Env, "PASSWORD_"+name+"="+password)
	}
	run(t, roles)
	run(t, psql("-d", "postgres", "-c", "ALTER DATABASE "+database+" OWNER TO "+owner))

	secret := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(secret, []byte(password), 0o600); err != nil {
		t.Fatal(err)
	}
	up := exec.Command(filepath.Join(bin, "migrate"), "up", "-dir", "../migrations")
	up.Env = append(os.Environ(), "MIGRATE_SERVICE=ontology", "MIGRATE_RELEASE=test", "MIGRATE_PASSWORD_FILE="+secret,
		"PGDATABASE="+database, "PGUSER="+owner)
	run(t, up)
	run(t, as(owner, "-f", filepath.Join(module.Dir, "sql/roles/ontology.sql")))
}

func TestPostgres(t *testing.T) {
	set := definitions(t)
	deploy(t)
	t.Run("이력", func(t *testing.T) { testHistory(t, set) })
	t.Run("다시_맞춰_보기만_한_쓰기", testReconcile)
	t.Run("거꾸로_간_시계", testClock)
	t.Run("수집기의_쓰기", testCollector)
	t.Run("이력_위조", testForgery)
	t.Run("역할별_권한", func(t *testing.T) { testPrivileges(t, set) })
}

// samples는 형식마다 jsonb를 거치며 잃기 쉬운 값.
var samples = map[defs.ValueType]string{
	"string":    `E'가 "x"\n'`,
	"int":       "9007199254740993",
	"float":     "0.1::float8 + 0.2",
	"bool":      "false",
	"timestamp": "'2026-12-23 01:02:03.456789+09'",
	"date":      "'2026-12-23'",
	"json":      `'{"a": null, "b": [1.50]}'`,
}

func sample(p defs.Property) string {
	value := samples[p.Type]
	if p.Type == "enum" {
		value = "'" + p.Values[0] + "'"
	}
	if p.List {
		return "ARRAY[" + value + ", NULL]::text[]"
	}
	return value
}

// 모든 표에서 행을 바꾸고 지운 뒤, 이력으로 되살린 행 둘이 그때의 행과 같은지 봄.
// 쓰지 않는다고 표시한 것은 뺌. 다음 배포가 그것을 지우면 tools/compat/run.sh가 이 테스트를 지운 뒤의 표에서 실행함.
func testHistory(t *testing.T, set defs.Set) {
	insert := map[string]string{}
	for name, o := range set.Objects {
		if o.Deprecated {
			continue
		}
		names := slices.DeleteFunc(slices.Sorted(maps.Keys(o.Properties)), func(name string) bool { return o.Properties[name].Deprecated })
		values := make([]string, len(names))
		for i, property := range names {
			values[i] = sample(o.Properties[property])
		}
		table := "obj_" + defs.TableName(name)
		insert[table] = fmt.Sprintf(`INSERT INTO %s ("%s") VALUES (%s)`, table, strings.Join(names, `", "`), strings.Join(values, ", "))
	}
	for name, l := range set.Links {
		if l.Deprecated {
			continue
		}
		table := "link_" + name
		insert[table] = "INSERT INTO " + table + ` (from_id, to_id, props, source_version, observed_at) VALUES ('a', 'b', '{"n": 1.50}', '1', now())`
	}
	for table, first := range insert {
		sql := strings.ReplaceAll(`INSERT;
			SELECT t::text FROM TABLE t;
			UPDATE TABLE SET source_version = '2';
			SELECT t::text FROM TABLE t;
			DELETE FROM TABLE;
			SELECT count(*) FROM TABLE;
			SELECT jsonb_populate_record(NULL::TABLE, state)::text FROM TABLE_history ORDER BY valid_to;
			SELECT count(*) FROM TABLE_history a JOIN TABLE_history b ON a.valid_to = b.valid_from AND a.valid_from < a.valid_to AND b.valid_from < b.valid_to`,
			"TABLE", table)
		out := run(t, as("", "-c", strings.Replace(sql, "INSERT", first, 1)))
		before, after, deleted := strings.Cut(out, "\n0\n")
		if !deleted || before == "" || after != before+"\n1\n" {
			t.Errorf("%s: 행\n%s\n이력\n%s", table, before, after)
		}
	}
}

const repo = `INSERT INTO obj_repo (id, source_system, source_version, observed_at, markings, full_name) VALUES ('repo:1', 'github', '1', now(), '{}', 'a')`

func testReconcile(t *testing.T) {
	out := run(t, as("", "-c", `BEGIN; `+repo+`;
		CREATE TEMP TABLE first AS SELECT valid_from, observed_at FROM obj_repo;
		UPDATE obj_repo SET observed_at = observed_at + interval '1h', full_name = 'a';
		SELECT count(*) FROM obj_repo_history WHERE state->>'id' = 'repo:1';
		SELECT r.valid_from = f.valid_from, r.observed_at > f.observed_at FROM obj_repo r, first f; ROLLBACK`))
	if out != "0\nt|t\n" {
		t.Errorf("얻음 %q", out)
	}
}

func testClock(t *testing.T) {
	out := run(t, as("", "-c", `BEGIN; `+repo+`;
		ALTER TABLE obj_repo DISABLE TRIGGER keep_history;
		UPDATE obj_repo SET valid_from = '2100-01-01Z';
		ALTER TABLE obj_repo ENABLE TRIGGER keep_history;
		UPDATE obj_repo SET full_name = 'b';
		SELECT h.valid_to = '2100-01-01Z', r.valid_from = '2100-01-01Z' FROM obj_repo r, obj_repo_history h WHERE h.state->>'id' = 'repo:1'; ROLLBACK`))
	if out != "t|t\n" {
		t.Errorf("얻음 %q", out)
	}
}

// 수집기가 자기 비밀번호로 접속해 출처 역할로 두 번 쓰고, API 역할이 지난 상태를 읽음.
func testCollector(t *testing.T) {
	upsert := func(version, name string) string {
		return `BEGIN; SET LOCAL ROLE ontology_sync_github;
			INSERT INTO obj_repo (id, source_system, source_version, observed_at, markings, full_name)
			VALUES ('repo:2', 'github', '` + version + `', now(), '{}', '` + name + `')
			ON CONFLICT (id) DO UPDATE SET source_version = excluded.source_version, full_name = excluded.full_name
			WHERE obj_repo.source_version < excluded.source_version; COMMIT`
	}
	run(t, as("ontology_sync", "-c", upsert("1", "old")))
	asOf := strings.TrimSpace(run(t, as("ontology_api", "-c", "SELECT clock_timestamp()")))
	run(t, as("ontology_sync", "-c", upsert("2", "new")))
	run(t, as("ontology_sync", "-c", upsert("1", "late")))
	sql := strings.ReplaceAll(`SELECT full_name FROM obj_repo WHERE id = 'repo:2' AND valid_from <= AT
		UNION ALL
		SELECT (jsonb_populate_record(NULL::obj_repo, state)).full_name FROM obj_repo_history
		 WHERE state->>'id' = 'repo:2' AND valid_from <= AT AND AT < valid_to`, "AT", "'"+asOf+"'")
	if out := run(t, as("ontology_api", "-c", sql)); out != "old\n" {
		t.Errorf("%s의 이름 %q", asOf, out)
	}
	if out := run(t, as("ontology_api", "-c", "SELECT full_name FROM obj_repo WHERE id = 'repo:2'")); out != "new\n" {
		t.Errorf("지금 이름 %q", out)
	}
	denied(t, "ontology_sync", "BEGIN; SET LOCAL ROLE ontology_sync_slack; UPDATE obj_repo SET full_name = 'x'")
	denied(t, "ontology_sync", "UPDATE obj_repo SET full_name = 'x'")
	denied(t, "ontology_api", "UPDATE obj_repo SET full_name = 'x'")
	denied(t, "ontology_derive", "UPDATE obj_repo SET full_name = 'x'")
	denied(t, "ontology_analyst", "UPDATE obj_repo SET full_name = 'x'")
}

func testForgery(t *testing.T) {
	const github = "BEGIN; SET LOCAL ROLE ontology_sync_github; "
	denied(t, "ontology_sync", github+"INSERT INTO obj_repo_history VALUES (now(), now(), '{}')")
	denied(t, "ontology_sync", github+"UPDATE obj_repo SET valid_from = '2000-01-01Z'")
	denied(t, "ontology_sync", github+"INSERT INTO link_pr_in (from_id, to_id, source_version, observed_at, valid_from) VALUES ('a', 'b', '1', now(), '2000-01-01Z')")
	denied(t, "ontology_sync", github+"SELECT attach_history()")
	denied(t, "ontology_api", "DELETE FROM obj_repo_history")
}

// probe는 역할마다 모든 열에 SELECT, INSERT, UPDATE를, 모든 표에 DELETE, TRUNCATE를 실제로 실행해 통한 것을 찍음.
const probe = `
CREATE TEMP TABLE passed (line text);
DO $$
DECLARE
    member name; relation name; field name; label text; statement text;
BEGIN
    FOR member, relation, field, label, statement IN
        SELECT rolname, relname, attname, op, format(sql, relname, attname)
          FROM pg_roles, pg_class, pg_attribute, (VALUES
                ('SELECT', 'SELECT %2$I FROM %1$I WHERE false'),
                ('INSERT', 'INSERT INTO %1$I (%2$I) SELECT NULL WHERE false'),
                ('UPDATE', 'UPDATE %1$I SET %2$I = NULL WHERE false')) AS ops (op, sql)
         WHERE rolname LIKE 'ontology\_%' AND relnamespace = 'public'::regnamespace AND relkind = 'r'
           AND attrelid = pg_class.oid AND attnum > 0
        UNION ALL
        SELECT rolname, relname, '*', op, format(sql, relname)
          FROM pg_roles, pg_class, (VALUES ('DELETE', 'DELETE FROM %I WHERE false'), ('TRUNCATE', 'TRUNCATE %I')) AS ops (op, sql)
         WHERE rolname LIKE 'ontology\_%' AND relnamespace = 'public'::regnamespace AND relkind = 'r'
    LOOP
        BEGIN
            EXECUTE format('SET LOCAL ROLE %I', member);
            EXECUTE statement;
            RESET ROLE;
            INSERT INTO passed VALUES (concat_ws(' ', member, label, relation, field));
        EXCEPTION WHEN insufficient_privilege THEN
            NULL; -- 되돌아가면서 역할도 돌아옴
        END;
    END LOOP;
END $$;
SELECT line FROM passed ORDER BY line COLLATE "C";`

func testPrivileges(t *testing.T, set defs.Set) {
	// 손으로 준 권한은 권한 SQL을 다시 적용하면 없어져야 함.
	run(t, as(owner, "-c", "GRANT ALL ON obj_repo, obj_repo_history TO ontology_sync_slack; GRANT UPDATE (full_name) ON obj_repo TO PUBLIC"))
	run(t, as(owner, "-f", "../sql/grants.sql"))

	var want []string
	allow := func(role, op, table, column string) {
		want = append(want, strings.Join([]string{role, op, table, column}, " "))
	}
	writers := map[defs.Writer]string{"action": "ontology_api", "derived": "ontology_derive"}
	writer := func(w defs.Writer) string {
		if role, ok := writers[w]; ok {
			return role
		}
		return "ontology_sync_" + strings.TrimPrefix(string(w), "source:")
	}
	history := func(table string) {
		for _, column := range []string{"valid_from", "valid_to", "state"} {
			allow("ontology_api", "SELECT", table+"_history", column)
		}
	}
	record := map[string]bool{"Proposal": true, "Approval": true, "Execution": true, "Outcome": true}
	for name, o := range set.Objects {
		table := "obj_" + defs.TableName(name)
		history(table)
		readers := map[string]bool{"ontology_api": true, "ontology_derive": true}
		for _, p := range o.Properties {
			if w := writer(p.Writer); w != "ontology_derive" {
				readers[w] = true
			}
		}
		for role := range readers {
			allow(role, "SELECT", table, "valid_from")
		}
		for column, p := range o.Properties {
			for role := range readers {
				if role != "ontology_derive" || len(p.Markings) == 0 {
					allow(role, "SELECT", table, column)
				}
			}
			if p.Writer == o.Common.Writer {
				allow(writer(p.Writer), "INSERT", table, column)
			}
			if column != "id" && !record[name] {
				allow(writer(p.Writer), "UPDATE", table, column)
			}
		}
	}
	recordLinks := map[string]bool{"approval_of": true, "execution_of": true, "outcome_of": true, "proposal_targets": true, "proposed_in": true}
	for name, l := range set.Links {
		table := "link_" + name
		history(table)
		for role := range map[string]bool{"ontology_api": true, "ontology_derive": true, writer(l.Writer): true} {
			for _, column := range []string{"from_id", "to_id", "props", "source_version", "observed_at", "valid_from"} {
				allow(role, "SELECT", table, column)
			}
		}
		for _, column := range []string{"from_id", "to_id", "props", "source_version", "observed_at"} {
			allow(writer(l.Writer), "INSERT", table, column)
			if !recordLinks[name] && column != "from_id" && column != "to_id" {
				allow(writer(l.Writer), "UPDATE", table, column)
			}
		}
		if !recordLinks[name] {
			allow(writer(l.Writer), "DELETE", table, "*")
		}
	}
	slices.Sort(want)
	got := strings.Split(strings.TrimSpace(run(t, as("", "-c", probe))), "\n")
	for _, line := range got {
		if _, ok := slices.BinarySearch(want, line); !ok {
			t.Errorf("허용하면 안 되는 권한: %s", line)
		}
	}
	for _, line := range want {
		if _, ok := slices.BinarySearch(got, line); !ok {
			t.Errorf("빠진 권한: %s", line)
		}
	}
}
