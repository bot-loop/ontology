//go:build integration

package store

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"ontology/defs"
	"ontology/internal/pgtest"
)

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

func TestPostgres(t *testing.T) {
	set := definitions(t)
	pgtest.Deploy(t)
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
// 견본의 proposal은 없는 제안이라 커밋하면 연쇄 트리거가 거부함.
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
		sql := strings.ReplaceAll(`BEGIN; INSERT;
			SELECT t::text FROM TABLE t;
			UPDATE TABLE SET source_version = '2';
			SELECT t::text FROM TABLE t;
			DELETE FROM TABLE;
			SELECT count(*) FROM TABLE;
			SELECT jsonb_populate_record(NULL::TABLE, state)::text FROM TABLE_history ORDER BY valid_to;
			SELECT count(*) FROM TABLE_history a JOIN TABLE_history b ON a.valid_to = b.valid_from AND a.valid_from < a.valid_to AND b.valid_from < b.valid_to; ROLLBACK`,
			"TABLE", table)
		out := pgtest.Run(t, pgtest.As("", "-c", strings.Replace(sql, "INSERT", first, 1)))
		before, after, deleted := strings.Cut(out, "\n0\n")
		if !deleted || before == "" || after != before+"\n1\n" {
			t.Errorf("%s: 행\n%s\n이력\n%s", table, before, after)
		}
	}
}

const repo = `INSERT INTO obj_repo (id, source_system, source_version, observed_at, markings, full_name) VALUES ('repo:1', 'github', '1', now(), '{}', 'a')`

func testReconcile(t *testing.T) {
	out := pgtest.Run(t, pgtest.As("", "-c", `BEGIN; `+repo+`;
		CREATE TEMP TABLE first AS SELECT valid_from, observed_at FROM obj_repo;
		UPDATE obj_repo SET observed_at = observed_at + interval '1h', full_name = 'a';
		SELECT count(*) FROM obj_repo_history WHERE state->>'id' = 'repo:1';
		SELECT r.valid_from = f.valid_from, r.observed_at > f.observed_at FROM obj_repo r, first f; ROLLBACK`))
	if out != "0\nt|t\n" {
		t.Errorf("얻음 %q", out)
	}
}

func testClock(t *testing.T) {
	out := pgtest.Run(t, pgtest.As("", "-c", `BEGIN; `+repo+`;
		ALTER TABLE obj_repo DISABLE TRIGGER keep_history;
		UPDATE obj_repo SET valid_from = '2100-01-01Z';
		ALTER TABLE obj_repo ENABLE TRIGGER keep_history;
		UPDATE obj_repo SET full_name = 'b';
		SELECT h.valid_to = '2100-01-01Z', r.valid_from = '2100-01-01Z' FROM obj_repo r, obj_repo_history h WHERE h.state->>'id' = 'repo:1'; ROLLBACK`))
	if out != "t|t\n" {
		t.Errorf("얻음 %q", out)
	}
}

// 수집기가 자기 비밀번호로 접속해 출처 역할로 두 번 쓰고, 비공개 저장소의 구성원을 주체로 정한 API 역할이 지난 상태를 읽음.
func testCollector(t *testing.T) {
	pgtest.Run(t, pgtest.As("", "-c", `INSERT INTO obj_person (id, source_system, source_version, observed_at, markings, active) VALUES ('person:1', 'idp', '1', now(), '{}', true);
		INSERT INTO repo_access VALUES ('repo:2', 'private', '{person:1}', now())`))
	read := func(sql string) string {
		return strings.TrimSpace(pgtest.Run(t, pgtest.As("ontology_api", "-c", "BEGIN; SET LOCAL ontology.subject = 'person:1'; "+sql+"; COMMIT")))
	}
	upsert := func(version, name string) string {
		return `BEGIN; SET LOCAL ROLE ontology_sync_github;
			INSERT INTO obj_repo (id, source_system, source_version, observed_at, markings, full_name)
			VALUES ('repo:2', 'github', '` + version + `', now(), '{repo:2}', '` + name + `')
			ON CONFLICT (id) DO UPDATE SET source_version = excluded.source_version, full_name = excluded.full_name
			WHERE obj_repo.source_version < excluded.source_version; COMMIT`
	}
	pgtest.Run(t, pgtest.As("ontology_sync", "-c", upsert("1", "old")))
	asOf := strings.TrimSpace(pgtest.Run(t, pgtest.As("ontology_api", "-c", "SELECT clock_timestamp()")))
	pgtest.Run(t, pgtest.As("ontology_sync", "-c", upsert("2", "new")))
	pgtest.Run(t, pgtest.As("ontology_sync", "-c", upsert("1", "late")))
	sql := strings.ReplaceAll(`SELECT full_name FROM obj_repo WHERE id = 'repo:2' AND valid_from <= AT
		UNION ALL
		SELECT (jsonb_populate_record(NULL::obj_repo, state)).full_name FROM object_history('obj_repo', 'repo:2')
		 WHERE valid_from <= AT AND AT < valid_to`, "AT", "'"+asOf+"'")
	if out := read(sql); out != "old" {
		t.Errorf("%s의 이름 %q", asOf, out)
	}
	if out := read("SELECT full_name FROM obj_repo WHERE id = 'repo:2'"); out != "new" {
		t.Errorf("지금 이름 %q", out)
	}
	pgtest.Denied(t, "ontology_sync", "BEGIN; SET LOCAL ROLE ontology_sync_slack; UPDATE obj_repo SET full_name = 'x'")
	pgtest.Denied(t, "ontology_sync", "UPDATE obj_repo SET full_name = 'x'")
	pgtest.Denied(t, "ontology_api", "UPDATE obj_repo SET full_name = 'x'")
	pgtest.Denied(t, "ontology_derive", "UPDATE obj_repo SET full_name = 'x'")
	pgtest.Denied(t, "ontology_analyst", "UPDATE obj_repo SET full_name = 'x'")
}

func testForgery(t *testing.T) {
	const github = "BEGIN; SET LOCAL ROLE ontology_sync_github; "
	pgtest.Denied(t, "ontology_sync", github+"INSERT INTO obj_repo_history VALUES (now(), now(), '{}')")
	pgtest.Denied(t, "ontology_sync", github+"UPDATE obj_repo SET valid_from = '2000-01-01Z'")
	pgtest.Denied(t, "ontology_sync", github+"INSERT INTO link_pr_in (from_id, to_id, source_version, observed_at, valid_from) VALUES ('a', 'b', '1', now(), '2000-01-01Z')")
	pgtest.Denied(t, "ontology_sync", github+"SELECT attach_history()")
	pgtest.Denied(t, "ontology_api", "DELETE FROM obj_repo_history")
	if out := pgtest.Run(t, pgtest.As("", "-c", "SELECT rolname FROM pg_roles WHERE rolname LIKE 'ontology\\_%' AND has_schema_privilege(rolname, 'monthly', 'USAGE')")); out != "" {
		t.Errorf("파티션에 바로 접근하는 역할 %q", out)
	}
}

// probe는 역할마다 public의 모든 열에 SELECT, INSERT, UPDATE를, 모든 표에 DELETE, TRUNCATE를 실제로 실행해 통한 것을 찍음.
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
         WHERE rolname LIKE 'ontology\_%' AND relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p')
           AND attrelid = pg_class.oid AND attnum > 0
        UNION ALL
        SELECT rolname, relname, '*', op, format(sql, relname)
          FROM pg_roles, pg_class, (VALUES ('DELETE', 'DELETE FROM %I WHERE false'), ('TRUNCATE', 'TRUNCATE %I')) AS ops (op, sql)
         WHERE rolname LIKE 'ontology\_%' AND relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p')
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
	pgtest.Run(t, pgtest.As(pgtest.Owner, "-c", "GRANT ALL ON obj_repo, obj_repo_history TO ontology_sync_slack; GRANT UPDATE (full_name) ON obj_repo TO PUBLIC"))
	pgtest.Run(t, pgtest.As(pgtest.Owner, "-f", "../sql/grants.sql"))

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
	record := map[string]bool{"Proposal": true, "Approval": true, "Execution": true, "Outcome": true}
	for name, o := range set.Objects {
		table := "obj_" + defs.TableName(name)
		// 가림 표지가 붙은 열을 읽지 못하는 역할이면 거짓. 그 열을 쓰는 수집기는 읽음
		readers := map[string]bool{"ontology_analyst": false, "ontology_api": false, "ontology_derive": false}
		for _, p := range o.Properties {
			if strings.HasPrefix(string(p.Writer), "source:") {
				readers[writer(p.Writer)] = true
			}
		}
		for role := range readers {
			allow(role, "SELECT", table, "valid_from")
			if name == "BotRun" || name == "Commit" {
				allow(role, "SELECT", table, "recorded_at")
			}
		}
		for column, p := range o.Properties {
			for role, masked := range readers {
				if masked || len(p.Markings) == 0 {
					allow(role, "SELECT", table, column)
				}
			}
			if p.Writer == o.Common.Writer && name+"."+column != "Proposal.status" {
				allow(writer(p.Writer), "INSERT", table, column)
			}
			if column != "id" && !record[name] {
				allow(writer(p.Writer), "UPDATE", table, column)
			}
		}
	}
	for _, column := range []string{"id", "proposal", "status", "refusal", "actor", "occurred_at"} {
		allow("ontology_api", "SELECT", "proposal_event", column)
		allow("ontology_api", "INSERT", "proposal_event", column)
	}
	allow("ontology_api", "SELECT", "proposal_event", "recorded_at")
	for _, column := range []string{"repo", "read_at"} {
		allow("ontology_sync_github", "SELECT", "repo_access", column)
	}
	// 받은 span의 표. 수집기만 읽고 더함
	for _, column := range []string{"trace_id", "span_id", "parent_id", "started_at", "ended_at", "bot", "model", "trigger", "task_key",
		"execution_status", "data_scope", "prompt_version", "cost_usd", "latency_ms", "verified", "unverified"} {
		allow("ontology_sync_botrun", "SELECT", "bot_run_span", column)
		allow("ontology_sync_botrun", "INSERT", "bot_run_span", column)
	}
	for table, columns := range map[string][]string{
		"endpoint_hour":   {"window_start"},
		"endpoint_window": {"service", "method", "route", "window_start", "revision", "request_count", "error_count", "p50_ms", "p99_ms"},
	} {
		allow("ontology_sync_ops_board", "DELETE", table, "*")
		for i, column := range columns {
			allow("ontology_sync_ops_board", "SELECT", table, column)
			allow("ontology_sync_ops_board", "INSERT", table, column)
			if i >= 4 {
				allow("ontology_sync_ops_board", "UPDATE", table, column)
			}
		}
	}
	recordLinks := map[string]bool{"approval_of": true, "execution_of": true, "outcome_of": true, "proposal_targets": true, "proposed_in": true}
	for name, l := range set.Links {
		table := "link_" + name
		for role := range map[string]bool{"ontology_analyst": true, "ontology_api": true, "ontology_derive": true, writer(l.Writer): true} {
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
	got := strings.Split(strings.TrimSpace(pgtest.Run(t, pgtest.As("", "-c", probe))), "\n")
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
