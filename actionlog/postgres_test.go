//go:build integration

package actionlog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"ontology/internal/pgtest"
)

const api = "ontology_api"

func TestPostgres(t *testing.T) {
	pgtest.Deploy(t)
	t.Run("동시_추가", testConcurrentAppend)
	t.Run("머리_잠금은_커밋_때만", testHeadLock)
	t.Run("머리_행_없음", testNoHead)
	t.Run("개인정보", testPersonalData)
	t.Run("지운_본문", testDeletedBody)
	t.Run("지우기와_겹친_추가", testEraseRace)
	t.Run("지우기_거부", testEraseRefused)
	t.Run("종류", testKind)
	t.Run("상태", testStatus)
	t.Run("사건_ID", testEventID)
	t.Run("연쇄_없는_기록", testUnchainedRecords)
	t.Run("제안_없는_기록", testNoProposal)
	t.Run("판정", testOutcome)
	t.Run("다시_온_사건", testRepeatedEvent)
	t.Run("변조", testTamperedChain)
	t.Run("본문_변조", testTamperedBody)
	t.Run("권한", testPrivileges)
}

// connect는 그 역할의 비밀번호로 접속함. 테스트가 끝나면 닫힘.
func connect(t *testing.T, user string) *pgx.Conn {
	t.Helper()
	config, err := pgx.ParseConfig("")
	if err != nil {
		t.Fatal(err)
	}
	config.User, config.Password, config.Database = user, pgtest.Password, pgtest.Database
	conn, err := pgx.ConnectConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := conn.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return conn
}

// fresh는 앞 테스트의 기록을 비우고 소유자의 접속을 돌려줌.
func fresh(t *testing.T) *pgx.Conn {
	t.Helper()
	owner := connect(t, pgtest.Owner)
	must(t, owner, `DO $$ DECLARE target regclass; BEGIN
		FOR target IN SELECT oid::regclass FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p')
		               AND relname ~ '^(proposal_event|action_(ref|log|log_head)|obj_(proposal|approval|execution|outcome)(_history)?|link_.*)$' LOOP
			EXECUTE format('TRUNCATE %s', target);
		END LOOP; END $$`)
	must(t, owner, "INSERT INTO action_log_head (seq, hash) VALUES (0, decode(repeat('00', 32), 'hex'))")
	return owner
}

func must(t *testing.T, conn *pgx.Conn, sql string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(t.Context(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// commit은 문장들을 한 트랜잭션으로 실행함.
func commit(ctx context.Context, conn *pgx.Conn, statements ...string) error {
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		for _, sql := range statements {
			if _, err := tx.Exec(ctx, sql); err != nil {
				return err
			}
		}
		return nil
	})
}

func mustCommit(t *testing.T, conn *pgx.Conn, statements ...string) {
	t.Helper()
	if err := commit(t.Context(), conn, statements...); err != nil {
		t.Fatal(err)
	}
}

// expectRefusal은 오류의 SQLSTATE를 보고, CHECK 위반이면 제약 이름까지 봄.
func expectRefusal(t *testing.T, what string, err error, code, constraint string) {
	t.Helper()
	var refused *pgconn.PgError
	if !errors.As(err, &refused) || refused.Code != code || constraint != "" && refused.ConstraintName != constraint {
		t.Errorf("%s: 오류 %v. 원함 %s %s", what, err, code, constraint)
	}
}

func query[T any](t *testing.T, conn *pgx.Conn, sql string, args ...any) []T {
	t.Helper()
	rows, err := conn.Query(t.Context(), sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	values, err := pgx.CollectRows(rows, pgx.RowTo[T])
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return values
}

func expectKinds(t *testing.T, owner *pgx.Conn, want ...string) {
	t.Helper()
	if got := query[string](t, owner, "SELECT kind FROM action_log ORDER BY seq"); !slices.Equal(got, want) {
		t.Errorf("연쇄의 종류 %q, 원함 %q", got, want)
	}
}

func expectBreaks(t *testing.T, owner *pgx.Conn, start Point, anchors []Point, bodies bool, want ...Break) Report {
	t.Helper()
	report, err := Verify(t.Context(), owner, start, anchors, bodies)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(report.Breaks, want) {
		t.Errorf("본문 %v: 어긋남 %v, 원함 %v", bodies, report.Breaks, want)
	}
	return report
}

// 기록 하나를 더하는 문장. id에는 종류의 접두어를 붙임.
func proposal(id string) string {
	return `INSERT INTO obj_proposal (id, source_system, source_version, observed_at, markings, action_type, requested_by, expires_at)
		VALUES ('proposal:` + id + `', 'api', '1', now(), '{}', 'block_ip', 'person:1', now() + interval '1h')`
}

func event(id, proposal, status string) string {
	return fmt.Sprintf(`INSERT INTO proposal_event (id, proposal, status, actor, occurred_at)
		VALUES ('proposal_event:%s', 'proposal:%s', '%s', 'person:1', now())`, id, proposal, status)
}

func approval(id, proposal string) string {
	return fmt.Sprintf(`INSERT INTO obj_approval (id, source_system, source_version, observed_at, markings, proposal, approver, decision, decided_at)
		VALUES ('approval:%s', 'api', '1', now(), '{}', 'proposal:%s', 'person:2', 'approve', now())`, id, proposal)
}

func execution(id, proposal string) string {
	return fmt.Sprintf(`INSERT INTO obj_execution (id, source_system, source_version, observed_at, markings, proposal, result, started_at)
		VALUES ('execution:%s', 'api', '1', now(), '{}', 'proposal:%s', 'ok', now())`, id, proposal)
}

func outcome(id, subject string) string {
	return fmt.Sprintf(`INSERT INTO obj_outcome (id, source_system, source_version, observed_at, markings, subject, kind, value, decided_at)
		VALUES ('outcome:%s', 'api', '1', now(), '{}', '%s', 'verdict', '{"ok": true, "note": null}', now())`, id, subject)
}

func testConcurrentAppend(t *testing.T) {
	owner := fresh(t)
	const writers, commits = 8, 50
	var group sync.WaitGroup
	for w := range writers {
		conn := connect(t, api)
		group.Go(func() {
			for i := range commits {
				id := fmt.Sprintf("%d-%d", w, i)
				if err := commit(t.Context(), conn, proposal(id), event(id, id, "approved")); err != nil {
					t.Errorf("%s: %v", id, err)
					return
				}
			}
		})
	}
	for range 20 {
		expectBreaks(t, owner, Point{}, nil, true)
	}
	group.Wait()
	const rows = writers * commits * 2
	if report := expectBreaks(t, owner, Point{}, nil, true); report.Rows != rows || report.Head.Seq != rows {
		t.Errorf("행 %d개, 머리 %d. 원함 %d", report.Rows, report.Head.Seq, rows)
	}
}

func testHeadLock(t *testing.T) {
	owner := fresh(t)
	slow, err := connect(t, api).Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := slow.Exec(t.Context(), proposal("slow")); err != nil {
		t.Fatal(err)
	}
	quick := connect(t, api)
	must(t, quick, "SET lock_timeout = '2s'")
	mustCommit(t, quick, proposal("quick"))
	if err := slow.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	// 연쇄의 순서는 넣은 순서가 아닌 커밋한 순서
	got := query[string](t, owner, "SELECT record_id FROM action_log JOIN action_ref USING (ref) ORDER BY seq")
	if want := []string{"proposal:quick", "proposal:slow"}; !slices.Equal(got, want) {
		t.Errorf("순서 %q, 원함 %q", got, want)
	}
	expectBreaks(t, owner, Point{}, nil, true)
}

func testNoHead(t *testing.T) {
	owner := fresh(t)
	must(t, owner, "DELETE FROM action_log_head")
	if err := commit(t.Context(), connect(t, api), proposal("1")); err == nil {
		t.Error("머리 행이 없는데 기록을 더함")
	}
	if got := query[int64](t, owner, "SELECT count(*) FROM obj_proposal"); got[0] != 0 {
		t.Errorf("연쇄에 없는 제안 %d개가 남음", got[0])
	}
	expectBreaks(t, owner, Point{}, nil, false, Break{Code: HeadMismatch})
}

func testPersonalData(t *testing.T) {
	owner, writer := fresh(t), connect(t, api)
	must(t, owner, "SET timezone = 'UTC'") // 트리거가 해시한 본문과 아래 action_body의 시각 표기를 맞춤
	const name, phone = "가나다 홍길동", "010-0000-1234"
	link := func(link, from, to string) string {
		return fmt.Sprintf("INSERT INTO link_%s (from_id, to_id, props, source_version, observed_at) VALUES ('%s', '%s', '{\"n\": \"%s\"}', '1', now())", link, from, to, name)
	}
	mustCommit(t, writer,
		`INSERT INTO obj_proposal (id, source_system, source_version, observed_at, markings, action_type, requested_by, params, reason)
			VALUES ('proposal:pii', 'api', '1', now(), '{}', 'block_ip', 'person:1', '{"name": "`+name+`", "phone": "`+phone+`"}', '`+name+` `+phone+`')`,
		link("proposal_targets", "proposal:pii", "service:1"), link("proposed_in", "proposal:pii", "bot_run:1"),
		event("pii", "pii", "approved"),
		approval("pii", "pii"), link("approval_of", "approval:pii", "proposal:pii"),
		execution("pii", "pii"), link("execution_of", "execution:pii", "proposal:pii"),
		outcome("pii", "proposal:pii"), link("outcome_of", "outcome:pii", "proposal:pii"))
	mustCommit(t, writer, proposal("kept"))
	kinds := []string{"proposal:block_ip", "proposal_event:block_ip", "approval:block_ip", "execution:block_ip", "outcome:block_ip", "proposal:block_ip"}
	expectKinds(t, owner, kinds...)
	expectBreaks(t, owner, Point{}, nil, true)

	// found는 표의 모든 행에서 글이 든 자리를 찾음. bytea는 16진으로 찍힘
	found := func(table string, texts []string) (hits []string) {
		for _, row := range query[string](t, owner, "SELECT t::text FROM "+pgx.Identifier{table}.Sanitize()+" t") {
			for _, text := range texts {
				if strings.Contains(row, text) {
					hits = append(hits, table+": "+text)
				}
			}
		}
		return hits
	}
	secrets := []string{name, phone, name + " " + phone}
	params := query[string](t, owner, "SELECT params::text FROM obj_proposal WHERE id = 'proposal:pii'")
	if len(found("obj_proposal", secrets)) != len(secrets) || len(found("obj_proposal_history", secrets)) != len(secrets) {
		t.Fatal("본문과 이력에 넣은 글이 없어 아래 검색이 아무것도 확인하지 못함")
	}
	var traces []string
	for _, text := range append(secrets, params...) {
		sum := sha256.Sum256([]byte(text))
		traces = append(traces, text, hex.EncodeToString([]byte(text)), hex.EncodeToString(sum[:]))
	}
	if got := query[int64](t, owner, `SELECT count(*) FROM obj_proposal p JOIN action_ref r ON r.record_id = p.id JOIN action_log l USING (ref)
		WHERE l.digest = sha256(r.salt || convert_to(action_body('proposal', to_jsonb(p)), 'UTF8'))`); got[0] != 2 {
		t.Errorf("솔트와 본문으로 다시 계산한 해시가 연쇄와 맞는 제안 %d개, 원함 2", got[0])
	}
	for _, body := range query[string](t, owner, "SELECT action_body('proposal', to_jsonb(p)) FROM obj_proposal p") {
		sum := sha256.Sum256([]byte(body))
		traces = append(traces, hex.EncodeToString(sum[:]))
	}
	ids := []string{"proposal:pii", "proposal_event:pii", "approval:pii", "execution:pii", "outcome:pii"}
	if hits := found("action_log", append(traces, ids...)); len(hits) > 0 {
		t.Errorf("연쇄에 남은 글 %q", hits)
	}

	if got := query[int64](t, owner, "SELECT erase_action('proposal:pii')"); got[0] != 5 {
		t.Errorf("지운 기록 %d개, 원함 5", got[0])
	}
	for _, table := range query[string](t, owner, "SELECT relname::text FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p')") {
		if hits := found(table, append(traces, ids...)); len(hits) > 0 {
			t.Errorf("지운 뒤에 남은 글 %q", hits)
		}
	}
	expectKinds(t, owner, append(kinds, "erase", "erase", "erase", "erase", "erase")...)
	if report := expectBreaks(t, owner, Point{}, nil, true); report.Rows != 11 || report.Erased != 5 {
		t.Errorf("행 %d개, 지운 기록 %d개. 원함 11, 5", report.Rows, report.Erased)
	}
}

func testDeletedBody(t *testing.T) {
	for name, test := range map[string]struct {
		sql  string
		want []Break
	}{
		"본문":             {"DELETE FROM obj_approval", []Break{{Code: BodyMissing, Seq: 2, Record: "approval:1"}}},
		"사건":             {"DELETE FROM proposal_event WHERE status = 'pending'", []Break{{Code: BodyMissing, Seq: 3, Record: "proposal_event:1"}}},
		"action_ref":     {"DELETE FROM action_ref WHERE record_id = 'approval:1'", []Break{{Code: BodyMissing, Seq: 2}, {Code: BodyUnlogged, Record: "approval:1"}}},
		"본문과 action_ref": {"WITH gone AS (DELETE FROM obj_approval) DELETE FROM action_ref WHERE record_id = 'approval:1'", []Break{{Code: BodyMissing, Seq: 2}}},
	} {
		t.Run(name, func(t *testing.T) {
			owner := fresh(t)
			mustCommit(t, connect(t, api), proposal("1"), approval("1", "1"), event("1", "1", "pending"))
			must(t, owner, test.sql)
			expectBreaks(t, owner, Point{}, nil, false)
			expectBreaks(t, owner, Point{}, nil, true, test.want...)
		})
	}
}

func testEraseRace(t *testing.T) {
	owner := fresh(t)
	mustCommit(t, connect(t, api), proposal("1"))
	adding, err := connect(t, api).Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{approval("1", "1"), "SET CONSTRAINTS ALL IMMEDIATE"} {
		if _, err := adding.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	eraser := connect(t, pgtest.Owner)
	erased := make(chan error, 1)
	go func() {
		_, err := eraser.Exec(t.Context(), "SELECT erase_action('proposal:1')")
		erased <- err
	}()
	// 지우기가 끝나거나 추가를 기다리기 시작할 때까지 봄
	for waiting := false; !waiting && len(erased) == 0; {
		waiting = query[bool](t, owner, "SELECT cardinality(pg_blocking_pids($1)) > 0", int32(eraser.PgConn().PID()))[0]
	}
	if err := adding.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-erased; err != nil {
		t.Fatal(err)
	}
	if left := query[string](t, owner, "SELECT id FROM obj_approval"); len(left) > 0 {
		t.Errorf("제안을 지웠는데 %q가 남음", left)
	}
	expectKinds(t, owner, "proposal:block_ip", "approval:block_ip", "erase", "erase")
	expectBreaks(t, owner, Point{}, nil, true)
	expectRefusal(t, "지운 뒤에 온 승인", commit(t.Context(), connect(t, api), approval("2", "1")), "23503", "")
}

func testEraseRefused(t *testing.T) {
	owner, writer := fresh(t), connect(t, api)
	mustCommit(t, writer, proposal("1"))
	expectRefusal(t, "API 역할", commit(t.Context(), writer, "SELECT erase_action('proposal:1')"), "42501", "")
	expectRefusal(t, "없는 ID", commit(t.Context(), owner, "SELECT erase_action('proposal:2')"), "P0002", "")
	expectKinds(t, owner, "proposal:block_ip")
}

func testKind(t *testing.T) {
	owner, writer := fresh(t), connect(t, api)
	for _, kind := range []string{"홍길동", "block ip", "", "Block_ip", "block_ip:x", "a" + strings.Repeat("b", 64)} {
		sql := strings.Replace(proposal("1"), "block_ip", kind, 1)
		expectRefusal(t, fmt.Sprintf("%q", kind), commit(t.Context(), writer, sql), "23514", "action_log_kind_check")
	}
	if got := query[int64](t, owner, "SELECT count(*) FROM obj_proposal"); got[0] != 0 {
		t.Errorf("거부한 제안 %d개가 남음", got[0])
	}
	expectBreaks(t, owner, Point{}, nil, true)
}

func testStatus(t *testing.T) {
	owner, writer := fresh(t), connect(t, api)
	must(t, writer, "SET timezone = 'America/Los_Angeles'")
	mustCommit(t, writer, proposal("1"))
	for i, step := range []struct{ event, want string }{
		{"pending", "pending"}, {"approved", "approved"}, {"pending", "approved"}, {"executed", "executed"}, {"approved", "executed"}, {"failed", "executed"},
	} {
		mustCommit(t, writer, event(fmt.Sprint(i), "1", step.event))
		if got := query[string](t, owner, "SELECT status FROM obj_proposal"); got[0] != step.want {
			t.Errorf("사건 %d(%s) 뒤의 상태 %q, 원함 %q", i, step.event, got[0], step.want)
		}
	}
	if report := expectBreaks(t, owner, Point{}, nil, true); report.Rows != 7 {
		t.Errorf("행 %d개, 원함 7", report.Rows)
	}
	expectRefusal(t, "없는 상태", commit(t.Context(), writer, event("x", "1", "done")), "23514", "proposal_event_status_check")
	refusal := strings.NewReplacer("status,", "status, refusal,", "'refused',", "'refused', '홍길동이 거부함',").Replace(event("x", "1", "refused"))
	expectRefusal(t, "글로 적은 이유", commit(t.Context(), writer, refusal), "23514", "proposal_event_refusal_check")
}

func testEventID(t *testing.T) {
	fresh(t)
	writer := connect(t, api)
	mustCommit(t, writer, proposal("1"))
	for _, id := range []string{"1", "proposal_event:", "proposalXevent:1", "approval:1"} {
		sql := strings.Replace(event("x", "1", "approved"), "'proposal_event:x'", "'"+id+"'", 1)
		expectRefusal(t, fmt.Sprintf("사건 ID %q", id), commit(t.Context(), writer, sql), "23514", "proposal_event_id_check")
	}
}

// 0004는 연쇄에 넣지 못하는 앞 기록이 있으면 적용되지 않아야 함. 역할은 pgtest.Deploy가 만든 것을 씀.
func testUnchainedRecords(t *testing.T) {
	const template = "actionlog_before_chain"
	admin := func(t *testing.T, sql string) {
		t.Helper()
		pgtest.Run(t, exec.Command("psql", "-X", "-q", "-v", "ON_ERROR_STOP=1", "-d", "postgres", "-c", sql))
	}
	create := func(t *testing.T, name, from string) {
		t.Helper()
		admin(t, "CREATE DATABASE "+name+" TEMPLATE "+from)
		t.Cleanup(func() { admin(t, "DROP DATABASE "+name) })
	}
	// 파일 하나를 트랜잭션 하나로 적용함
	apply := func(db, file string) ([]byte, error) {
		return exec.Command("psql", "-X", "-q", "-1", "-v", "ON_ERROR_STOP=1", "-d", db, "-f", "../migrations/"+file).CombinedOutput()
	}
	mustApply := func(t *testing.T, db, file string) {
		t.Helper()
		if out, err := apply(db, file); err != nil {
			t.Fatalf("%s: %v\n%s", file, err, out)
		}
	}
	create(t, template, "template0")
	for _, file := range []string{"0001_objects.sql", "0002_history.sql", "0003_grants.sql"} {
		mustApply(t, template, file)
	}
	t.Run("기록_없음", func(t *testing.T) {
		create(t, "actionlog_chain_empty", template)
		mustApply(t, "actionlog_chain_empty", "0004_action_log.sql")
	})
	for _, record := range []string{"proposal", "approval", "execution", "outcome"} {
		t.Run(record, func(t *testing.T) {
			db := "actionlog_chain_" + record
			create(t, db, template)
			pgtest.Run(t, exec.Command("psql", "-X", "-q", "-v", "ON_ERROR_STOP=1", "-d", db, "-c",
				"INSERT INTO obj_"+record+" (id, source_system, source_version, observed_at, markings) VALUES ('"+record+":1', 'api', '1', now(), '{}')"))
			out, err := apply(db, "0004_action_log.sql")
			if err == nil || !strings.Contains(string(out), "연쇄가 없는 액션 기록이 이미 있음") {
				t.Errorf("오류 %v, %s", err, out)
			}
		})
	}
}

func testNoProposal(t *testing.T) {
	owner, writer := fresh(t), connect(t, api)
	for name, sql := range map[string]string{
		"사건": event("1", "none", "approved"), "승인": approval("1", "none"), "실행": execution("1", "none"), "판정": outcome("1", "proposal:none"),
	} {
		expectRefusal(t, name, commit(t.Context(), writer, sql), "23503", "")
	}
	expectKinds(t, owner)
}

func testOutcome(t *testing.T) {
	owner, writer := fresh(t), connect(t, api)
	mustCommit(t, writer, outcome("1", "finding:1"))
	mustCommit(t, writer, proposal("1"), outcome("2", "proposal:1"))
	expectKinds(t, owner, "outcome", "proposal:block_ip", "outcome:block_ip")
	expectBreaks(t, owner, Point{}, nil, true)
}

func testRepeatedEvent(t *testing.T) {
	owner, writer := fresh(t), connect(t, api)
	mustCommit(t, writer, proposal("1"))
	for range 2 {
		mustCommit(t, writer, event("1", "1", "approved")+" ON CONFLICT DO NOTHING")
	}
	expectKinds(t, owner, "proposal:block_ip", "proposal_event:block_ip")
	expectRefusal(t, "같은 ID", commit(t.Context(), writer, event("1", "1", "approved")), "23505", "")
}

func testTamperedChain(t *testing.T) {
	// at은 변조하기 전의 자리
	for name, test := range map[string]struct {
		sql  string
		want func(at func(int64) Point) (start Point, anchors []Point, breaks []Break)
	}{
		"그대로": {"SELECT", func(at func(int64) Point) (Point, []Point, []Break) {
			return Point{}, []Point{{}, at(1), at(4)}, nil
		}},
		"종류 변경": {"UPDATE action_log SET kind = 'outcome' WHERE seq = 2", func(func(int64) Point) (Point, []Point, []Break) {
			return Point{}, nil, []Break{{Code: HashMismatch, Seq: 2}}
		}},
		"길이가 다른 해시": {"UPDATE action_log SET hash = hash || '\\x00' WHERE seq = 4", func(func(int64) Point) (Point, []Point, []Break) {
			return Point{}, nil, []Break{{Code: HashMismatch, Seq: 4}, {Code: HeadMismatch, Seq: 4}}
		}},
		"행 삭제": {"DELETE FROM action_log WHERE seq = 2", func(func(int64) Point) (Point, []Point, []Break) {
			return Point{}, nil, []Break{{Code: SeqGap, Seq: 3}}
		}},
		"해시까지 다시 계산": {"UPDATE action_log SET kind = 'outcome', hash = action_log_hash(seq, prev_hash, ref, digest, 'outcome') WHERE seq = 2",
			func(func(int64) Point) (Point, []Point, []Break) {
				return Point{}, nil, []Break{{Code: PrevMismatch, Seq: 3}}
			}},
		"마지막 행 삭제": {"DELETE FROM action_log WHERE seq = 4", func(func(int64) Point) (Point, []Point, []Break) {
			return Point{}, nil, []Break{{Code: HeadMismatch, Seq: 3}}
		}},
		"머리까지 맞춘 마지막 행 삭제": {"WITH gone AS (DELETE FROM action_log WHERE seq = 4) UPDATE action_log_head h SET seq = l.seq, hash = l.hash FROM action_log l WHERE l.seq = 3",
			func(at func(int64) Point) (Point, []Point, []Break) {
				return Point{}, []Point{at(4)}, []Break{{Code: AnchorMissing, Seq: 4}}
			}},
		"다른 앵커": {"SELECT", func(at func(int64) Point) (Point, []Point, []Break) {
			return Point{}, []Point{{3, at(2).Hash}}, []Break{{Code: AnchorMismatch, Seq: 3}}
		}},
		"앞부분 정리": {"DELETE FROM action_log WHERE seq <= 2", func(at func(int64) Point) (Point, []Point, []Break) {
			return at(2), []Point{at(2), at(3)}, nil
		}},
	} {
		t.Run(name, func(t *testing.T) {
			owner, writer := fresh(t), connect(t, api)
			for i := range 4 {
				mustCommit(t, writer, proposal(fmt.Sprint(i+1)))
			}
			before := query[[]byte](t, owner, "SELECT hash FROM action_log ORDER BY seq")
			must(t, owner, test.sql)
			start, anchors, want := test.want(func(seq int64) Point { return Point{seq, Hash(before[seq-1])} })
			expectBreaks(t, owner, start, anchors, false, want...)
		})
	}
}

func testTamperedBody(t *testing.T) {
	for name, test := range map[string]struct {
		sql, undo string
		want      []Break
	}{
		"그대로":        {sql: "SELECT"},
		"요청자 변경":     {sql: "UPDATE obj_proposal SET requested_by = 'person:9' WHERE id = 'proposal:2'", want: []Break{{BodyChanged, 3, "proposal:2"}}},
		"상태 변경":      {sql: "UPDATE obj_proposal SET status = 'executed' WHERE id = 'proposal:2'", want: []Break{{StatusMismatch, 3, "proposal:2"}}},
		"사건의 상태 변경":  {sql: "UPDATE proposal_event SET status = 'rejected'", want: []Break{{BodyChanged, 2, "proposal_event:1"}, {StatusMismatch, 1, "proposal:1"}}},
		"사건 끼워 넣기":   {sql: event("2", "1", "approved"), undo: "proposal_event", want: []Break{{BodyUnlogged, 0, "proposal_event:2"}}},
		"제안 끼워 넣기":   {sql: proposal("3"), undo: "obj_proposal", want: []Break{{BodyUnlogged, 0, "proposal:3"}}},
		"지웠다고만 적음":   {sql: "SELECT extend_action_log(ref, 'erase', decode(repeat('00', 32), 'hex')) FROM action_ref WHERE record_id = 'proposal_event:1'", want: []Break{{ErasedBodyLeft, 4, "proposal_event:1"}}},
		"열을 하나 더한 표": {sql: "ALTER TABLE obj_proposal ADD COLUMN later text"},
	} {
		t.Run(name, func(t *testing.T) {
			owner, writer := fresh(t), connect(t, api)
			mustCommit(t, writer, proposal("1"), event("1", "1", "approved"))
			mustCommit(t, writer, proposal("2"))
			if test.undo != "" {
				must(t, owner, "ALTER TABLE "+test.undo+" DISABLE TRIGGER append_action")
				defer must(t, owner, "ALTER TABLE "+test.undo+" ENABLE TRIGGER append_action")
			}
			must(t, owner, test.sql)
			defer must(t, owner, "ALTER TABLE obj_proposal DROP COLUMN IF EXISTS later")
			expectBreaks(t, owner, Point{}, nil, false)
			expectBreaks(t, owner, Point{}, nil, true, test.want...)
		})
	}
}

// bot-deploy의 SQL이 proposal_event의 UPDATE, DELETE를 거둔 뒤라 이 저장소의 권한만 다시 적용하고 봄.
func testPrivileges(t *testing.T) {
	owner, writer := fresh(t), connect(t, api)
	mustCommit(t, writer, proposal("1"))
	must(t, owner, "GRANT ALL ON proposal_event, action_log, action_log_head, action_ref TO "+api) // 손으로 준 권한은 없어져야 함
	pgtest.Run(t, pgtest.As(pgtest.Owner, "-f", "../sql/grants.sql"))

	var statements []string
	for _, table := range []string{"obj_proposal", "obj_approval", "obj_execution", "obj_outcome", "proposal_event", "action_log", "action_log_head", "action_ref"} {
		statements = append(statements, "DELETE FROM "+table)
		for _, column := range query[string](t, owner, "SELECT attname::text FROM pg_attribute WHERE attrelid = $1::text::regclass AND attnum > 0 AND NOT attisdropped", table) {
			statements = append(statements, fmt.Sprintf(`UPDATE %s SET "%s" = NULL`, table, column))
		}
	}
	for _, table := range []string{"action_log", "action_log_head", "action_ref"} {
		statements = append(statements, "INSERT INTO "+table+" DEFAULT VALUES", "SELECT FROM "+table)
	}
	statements = append(statements, "INSERT INTO obj_proposal (id, status) VALUES ('proposal:2', 'executed')")
	for _, sql := range statements {
		expectRefusal(t, sql, commit(t.Context(), writer, sql), "42501", "")
	}
	callable := query[string](t, owner, `SELECT proname::text FROM pg_proc WHERE pronamespace = 'public'::regnamespace
		AND proname IN ('action_log_hash', 'action_body', 'extend_action_log', 'append_action', 'project_proposal_status', 'erase_action')
		AND has_function_privilege($1, oid, 'EXECUTE')`, api)
	if len(callable) > 0 {
		t.Errorf("%s가 부를 수 있는 함수 %q", api, callable)
	}
	expectBreaks(t, owner, Point{}, nil, true)
}
