//go:build integration

package idp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"ontology/actionlog"
	"ontology/collect/core"
	"ontology/defs"
	"ontology/internal/pgtest"
)

func TestPostgres(t *testing.T) {
	pgtest.Deploy(t)
	e := env{t, connect(t, "ontology_sync"), connect(t, "")}
	for name, test := range map[string]func(env){
		"동기화":     testSync,
		"가명_처리":   testPseudonymize,
		"액션_기록":   testActionLog,
		"재입사":     testReturn,
		"빈_응답":    testEmptyResponse,
		"급격한_감소":  testDrop,
		"옛_버전":    testOutdated,
		"오류면_그대로": testRollback,
		"함께_실행":   testConcurrent,
		"권한":      testPrivileges,
	} {
		t.Run(name, func(t *testing.T) {
			e := env{t, e.sync, e.admin}
			e.exec("TRUNCATE obj_person, obj_person_history, obj_team, obj_team_history, link_member_of, link_member_of_history")
			test(e)
		})
	}
}

// env는 수집기의 역할과 superuser의 접속.
type env struct {
	*testing.T
	sync, admin *pgxpool.Pool
}

func connect(t *testing.T, user string) *pgxpool.Pool {
	t.Helper()
	config, err := pgxpool.ParseConfig("")
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.Database = pgtest.Database
	if user != "" {
		config.ConnConfig.User, config.ConnConfig.Password = user, pgtest.Password
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func (e env) exec(sql string, args ...any) {
	e.Helper()
	if _, err := e.admin.Exec(e.Context(), sql, args...); err != nil {
		e.Fatalf("%s: %v", sql, err)
	}
}

// query는 첫 열을 쉼표로 이은 글.
func (e env) query(sql string, args ...any) string {
	e.Helper()
	rows, err := e.admin.Query(e.Context(), sql, args...)
	if err != nil {
		e.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		e.Fatalf("%s: %v", sql, err)
	}
	return strings.Join(got, ",")
}

func (e env) want(what, sql, want string) {
	e.Helper()
	if got := e.query(sql); got != want {
		e.Errorf("%s: %q, 기대값 %q", what, got, want)
	}
}

func fixed(d Directory) func(context.Context) (Directory, error) {
	return func(context.Context) (Directory, error) { return d, nil }
}

func (e env) apply(d Directory) Report {
	e.Helper()
	report, err := Sync(e.Context(), e.sync, fixed(d), false)
	if err != nil {
		e.Fatal(err)
	}
	return report
}

const (
	members = "SELECT from_id || '>' || to_id FROM link_member_of ORDER BY 1"
	people  = "SELECT concat_ws('/', id, display_name, github_login, slack_user_id, jira_account_id, active) FROM obj_person ORDER BY id"
	// 이력까지 모든 상태. observed_at도 봄
	everything = `SELECT to_jsonb(r)::text FROM obj_person r UNION ALL SELECT to_jsonb(r)::text FROM obj_person_history r
		UNION ALL SELECT to_jsonb(r)::text FROM obj_team r UNION ALL SELECT to_jsonb(r)::text FROM obj_team_history r
		UNION ALL SELECT to_jsonb(r)::text FROM link_member_of r UNION ALL SELECT to_jsonb(r)::text FROM link_member_of_history r ORDER BY 1`
)

func testSync(e env) {
	d := example(e.T)
	if got := e.apply(d); got.Changed != 4 || got.Same+got.Pseudonymized+got.DeletedTeams+len(got.Outdated) > 0 {
		e.Errorf("첫 동기화 %+v", got)
	}
	// 본 적 없는 비활성 계정은 만들지 않음
	e.want("사람", people, "person:1001/사용자 하나/user-one/U0000000001/jira-1001/t,person:1002/사용자 둘/user-two/t")
	e.want("팀", "SELECT concat_ws('/', id, name, slug, parent, oncall_schedule_ref, channel_id) FROM obj_team ORDER BY id",
		"team:payments/결제/payments/team:platform/payments-primary,team:platform/플랫폼/platform/C0000000001")
	e.want("소속", members, "person:1001>team:payments,person:1001>team:platform,person:1002>team:payments")
	if got := e.apply(d); got.Same != 4 || got.Changed > 0 {
		e.Errorf("같은 파일의 두 번째 동기화 %+v", got)
	}
	e.want("두 번 동기화한 뒤의 이력", "SELECT count(*)::text FROM (SELECT FROM obj_person_history UNION ALL SELECT FROM obj_team_history UNION ALL SELECT FROM link_member_of_history) h", "0")

	// 그룹에서 빠지고, 도구 ID가 없어지고, 팀이 없어짐. 사람의 updated_at은 그대로임
	e.exec("INSERT INTO link_member_of (from_id, to_id, source_version, observed_at) VALUES ('team:payments', 'unit:1', '1', now())")
	d.Users[0].JiraAccountID = nil
	d.Groups = d.Groups[1:]
	d.Groups[0].Parent = nil
	report, err := Sync(e.Context(), e.sync, fixed(d), true)
	if err != nil || report.DeletedTeams != 1 {
		e.Errorf("팀을 지운 결과 %+v, %v", report, err)
	}
	e.want("도구 ID를 뺀 사람", people, "person:1001/사용자 하나/user-one/U0000000001/t,person:1002/사용자 둘/user-two/t")
	e.want("지운 팀", "SELECT id FROM obj_team WHERE deleted_at IS NOT NULL", "team:platform")
	e.want("지운 팀의 소속", members, "person:1001>team:payments,person:1002>team:payments,team:payments>unit:1")
	if got := e.apply(d); got.DeletedTeams > 0 {
		e.Errorf("이미 지운 팀을 %d번 다시 지움", got.DeletedTeams)
	}
}

// personProperties는 공통 속성과 active를 뺀 Person의 속성.
func personProperties(e env) (names []string) {
	content, err := os.ReadFile("../../schema/ontology.v1.json")
	if err != nil {
		e.Fatal(err)
	}
	v, err := defs.NewValidator(content)
	if err != nil {
		e.Fatal(err)
	}
	set, err := v.LoadSet(os.DirFS("../.."))
	if err != nil {
		e.Fatal(err)
	}
	for name, p := range set.Objects["Person"].Properties {
		switch name {
		case "id", "source_system", "source_version", "observed_at", "deleted_at", "markings", "active":
			continue
		}
		if p.Type != "string" || p.List {
			e.Fatalf("%s: 이 테스트가 채울 줄 모르는 형식", name)
		}
		if !p.Deprecated {
			names = append(names, name)
		}
	}
	return names
}

// 그룹 파일에서 없어진 사람과 비활성이 된 사람 모두 키만 남음. 이름이 바뀌기 전의 이력도 지움.
func testPseudonymize(e env) {
	all := ids(20)
	d := directory(users(all...), group("a", all...))
	d.Users[0].DisplayName = "옛이름-1"
	e.apply(d)
	d.Users[0].DisplayName, d.Users[0].UpdatedAt = "이름-1", day.Add(time.Hour)
	e.apply(d)
	kept := e.query("SELECT (to_jsonb(p) - 'observed_at')::text FROM obj_person p WHERE id = 'person:3'")
	// 정의에 속성을 더하고 pseudonymize_person을 고치지 않으면 이 값이 남음
	for _, name := range personProperties(e) {
		e.exec(fmt.Sprintf("UPDATE obj_person SET %q = '이름-1' WHERE id = 'person:1'", name))
	}

	histories := e.query("SELECT (count(*) + 1)::text FROM obj_person_history WHERE state->>'id' = 'person:1'")

	d.Users[1].Active = ptr(false) // 그룹에는 남아 있음
	gone := slices.Clone(d.Users[1:])
	d.Users, d.Groups[0].Members = gone, all[1:]
	if got := e.apply(d); got.Pseudonymized != 2 {
		e.Errorf("가명 처리한 결과 %+v", got)
	}
	e.want("남은 행", people+" LIMIT 1", "person:1/f")
	e.want("남은 키", "SELECT id FROM obj_person WHERE id IN ('person:1', 'person:2') AND deleted_at IS NULL ORDER BY id", "person:1,person:2")
	e.want("끊은 소속", "SELECT from_id FROM link_member_of WHERE from_id IN ('person:1', 'person:2')", "")
	e.want("이력의 구간", "SELECT count(*)::text FROM obj_person_history WHERE state->>'id' = 'person:1' AND state->>'active' = 'true'", histories)
	e.want("다른 사람", "SELECT (to_jsonb(p) - 'observed_at')::text FROM obj_person p WHERE id = 'person:3'", kept)

	tables := e.query("SELECT quote_ident(relname) FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p')")
	for _, table := range strings.Split(tables, ",") {
		for _, id := range []string{"1", "2"} {
			e.want(table+"에 남은 이름과 도구 ID", fmt.Sprintf(`SELECT r::text FROM %s r WHERE r::text ~ '(이름|gh|U|jira)-%s\M'`, table, id), "")
		}
	}
	if got := e.apply(d); got.Pseudonymized > 0 {
		e.Errorf("이미 처리한 사람을 %d번 다시 처리함", got.Pseudonymized)
	}
}

// 승인자와 요청자의 키가 그대로 이어지고 해시 연쇄도 어긋나지 않음.
func testActionLog(e env) {
	e.apply(directory(users("1", "2", "3"), group("a", "1", "2", "3")))
	for _, sql := range []string{
		`INSERT INTO obj_proposal (id, source_system, source_version, observed_at, markings, action_type, requested_by, expires_at)
			VALUES ('proposal:1', 'api', '1', now(), '{}', 'block_ip', 'person:1', now() + interval '1h')`,
		`INSERT INTO proposal_event (id, proposal, status, actor, occurred_at) VALUES ('proposal_event:1', 'proposal:1', 'approved', 'person:2', now())`,
		`INSERT INTO obj_approval (id, source_system, source_version, observed_at, markings, proposal, approver, decision, decided_at)
			VALUES ('approval:1', 'api', '1', now(), '{}', 'proposal:1', 'person:2', 'approve', now())`,
	} {
		e.exec(sql)
	}
	const linked = `SELECT concat_ws(' ', a.id, r.id, v.id, r.active, v.active, v.display_name) FROM obj_approval a JOIN obj_proposal p ON p.id = a.proposal
		JOIN obj_person r ON r.id = p.requested_by JOIN obj_person v ON v.id = a.approver`
	e.want("퇴사 전", linked, "approval:1 person:1 person:2 t t 이름-2")
	before := e.query("SELECT to_jsonb(a)::text FROM obj_approval a UNION ALL SELECT to_jsonb(p)::text FROM obj_proposal p UNION ALL SELECT to_jsonb(l)::text FROM action_log l ORDER BY 1")
	if _, err := Sync(e.Context(), e.sync, fixed(directory(users("3"), group("a", "3"))), true); err != nil {
		e.Fatal(err)
	}
	e.want("퇴사 뒤", linked, "approval:1 person:1 person:2 f f")
	after := e.query("SELECT to_jsonb(a)::text FROM obj_approval a UNION ALL SELECT to_jsonb(p)::text FROM obj_proposal p UNION ALL SELECT to_jsonb(l)::text FROM action_log l ORDER BY 1")
	if before != after {
		e.Errorf("액션 기록이 바뀜\n%s\n%s", before, after)
	}
	conn, err := e.admin.Acquire(e.Context())
	if err != nil {
		e.Fatal(err)
	}
	defer conn.Release()
	report, err := actionlog.Verify(e.Context(), conn.Conn(), actionlog.Point{}, nil, true)
	if err != nil || report.Rows != 3 || len(report.Breaks) > 0 {
		e.Errorf("연쇄 검사 %+v, %v", report, err)
	}
}

func testReturn(e env) {
	both := directory(users("1", "2"), group("a", "1", "2"))
	e.apply(both)
	e.apply(directory(users("2"), group("a", "2")))
	e.want("퇴사", people+" LIMIT 1", "person:1/f")
	e.apply(both)
	e.want("재입사", people+" LIMIT 1", "person:1/이름-1/gh-1/U-1/jira-1/t")
	e.want("소속", members, "person:1>team:a,person:2>team:a")
	e.want("지운 이력은 비어 있음", "SELECT DISTINCT coalesce(state->>'display_name', '없음') FROM obj_person_history", "없음")
}

func (e env) refused(d Directory, allowDrop bool, reason string) {
	e.Helper()
	before := e.query(everything)
	report, err := Sync(e.Context(), e.sync, fixed(d), allowDrop)
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), reason) || report.Changed > 0 {
		e.Errorf("결과 %+v, 오류 %v, 기대한 이유 %s", report, err, reason)
	}
	if after := e.query(everything); after != before {
		e.Errorf("거부했는데 바뀜\n앞 %s\n뒤 %s", before, after)
	}
}

func testEmptyResponse(e env) {
	e.apply(directory(users("1", "2", "3"), group("a", "1", "2"), group("b", "3")))
	for _, allowDrop := range []bool{false, true} {
		e.refused(directory(nil), allowDrop, "활성인 사람이 없음")
		e.refused(directory(users("1", "2", "3")), allowDrop, "그룹이 없음")
		e.refused(directory(users("1", "2", "3"), group("a"), group("b")), allowDrop, "구성원이 있는 그룹이 없음")
	}
	e.refused(directory(users("1", "2", "3"), group("a"), group("b", "3")), false, "team:a의")
	e.refused(directory(users("1", "2", "3"), group("a", "1", "2"), group("b")), false, "team:b의")
}

func testDrop(e env) {
	all := ids(20)
	e.apply(directory(users(all...), group("a", all...)))
	few := directory(users(all[3:]...), group("a", all[3:]...))
	e.refused(few, false, "20명 중 3명")
	report, err := Sync(e.Context(), e.sync, fixed(few), true)
	if err != nil || report.Pseudonymized != 3 {
		e.Errorf("받아들인 감소 %+v, %v", report, err)
	}
	e.want("남은 사람", "SELECT count(*)::text FROM obj_person WHERE active", "17")
}

func testOutdated(e env) {
	d := directory(users("1", "2"), group("a", "1", "2"))
	e.apply(d)
	d.Users[0].DisplayName, d.Users[0].UpdatedAt = "옛이름", day.Add(-time.Second)
	if got := e.apply(d); !slices.Equal(got.Outdated, []string{"person:1"}) {
		e.Errorf("결과 %+v", got)
	}
	e.want("이름", "SELECT display_name FROM obj_person WHERE id = 'person:1'", "이름-1")
}

// 중간에 실패하면 앞서 쓴 객체도 남지 않음.
func testRollback(e env) {
	d := directory(users("1", "2"), group("a", "1", "2"))
	d.Users[1].DisplayName = "\x00"
	report, err := Sync(e.Context(), e.sync, fixed(d), false)
	if !errors.Is(err, core.ErrInvalid) || report.Changed > 0 {
		e.Errorf("결과 %+v, %v", report, err)
	}
	e.want("남은 상태", everything, "")
	d = directory(users("1"), group("a", "2"))
	if _, err := Sync(e.Context(), e.sync, fixed(d), false); err == nil || errors.Is(err, ErrRefused) {
		e.Errorf("검사에 걸릴 파일: %v", err)
	}
	broken := errors.New("읽지 못함")
	if _, err := Sync(e.Context(), e.sync, func(context.Context) (Directory, error) { return Directory{}, broken }, true); !errors.Is(err, broken) {
		e.Errorf("읽기 오류: %v", err)
	}
}

// 앞선 실행이 끝나기 전에는 뒤의 실행이 IdP를 읽지 않음. 먼저 읽은 응답이 나중에 쓰이지 못함.
func testConcurrent(e env) {
	stale := directory(users("1", "2"), group("a", "1", "2"))
	stale.Users[0].UpdatedAt = day.Add(time.Hour) // 저장된 것보다 큰 버전
	e.apply(directory(users("1", "2"), group("a", "1", "2")))
	reading, release := make(chan struct{}), make(chan struct{})
	first, second := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := Sync(e.Context(), e.sync, func(context.Context) (Directory, error) {
			close(reading)
			<-release
			return stale, nil
		}, false)
		first <- err
	}()
	<-reading
	started := make(chan struct{})
	go func() {
		_, err := Sync(e.Context(), e.sync, func(context.Context) (Directory, error) {
			close(started)
			return directory(users("2"), group("a", "2")), nil
		}, false)
		second <- err
	}()
	const waiting = "SELECT count(*)::text FROM pg_locks WHERE locktype = 'advisory' AND NOT granted AND database = (SELECT oid FROM pg_database WHERE datname = current_database())"
	for deadline := time.Now().Add(30 * time.Second); e.query(waiting) != "1"; time.Sleep(10 * time.Millisecond) {
		select {
		case <-started:
			e.Error("앞선 실행이 끝나기 전에 읽음")
			e.finish(<-second)
			close(release)
			e.finish(<-first)
			e.want("퇴사자", people+" LIMIT 1", "person:1/f")
			return
		default:
		}
		if time.Now().After(deadline) {
			close(release)
			e.Fatal("뒤의 실행이 잠금을 기다리지 않음")
		}
	}
	close(release)
	e.finish(<-first)
	e.finish(<-second)
	e.want("퇴사자", people+" LIMIT 1", "person:1/f")
}

func (e env) finish(err error) {
	e.Helper()
	if err != nil {
		e.Error(err)
	}
}

func testPrivileges(e env) {
	const call = "SELECT pseudonymize_person('person:1', now())"
	for _, user := range []string{"ontology_api", "ontology_derive", "ontology_analyst", "ontology_sync"} {
		pgtest.Denied(e.T, user, call)
	}
	pgtest.Denied(e.T, "ontology_sync", "SET ROLE ontology_sync_github; "+call)
	pgtest.Denied(e.T, "ontology_sync", "SET ROLE ontology_sync_idp; UPDATE obj_person_history SET state = '{}'")
	out, err := pgtest.As("ontology_sync", "-c", "SET ROLE ontology_sync_idp; "+call).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "가명 처리할 사람이 없음") {
		e.Errorf("없는 사람의 가명 처리: %v, %s", err, out)
	}
}
