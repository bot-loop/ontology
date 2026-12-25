// Package store는 객체 저장소(Postgres)의 역할별 권한 SQL을 정의에서 만듦.
// 규칙은 docs/design/object-store.md에 있음.
package store

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"ontology/authz"
	"ontology/defs"
)

// 역할은 bot-deploy가 만듦. 이름의 원본은 그 저장소의 docs/design/roles.md.
const (
	analystRole = "ontology_analyst"
	apiRole     = "ontology_api"
	deriveRole  = "ontology_derive"
	syncPrefix  = "ontology_sync_"
	readerRoles = analystRole + ", " + apiRole + ", " + deriveRole
)

// records는 액션 기록인 객체 유형. 행을 더하기만 하고 고치지 않음(ADR-0003 「감사 기록 보관」).
var records = []string{"Approval", "Execution", "Outcome", "Proposal"}

// monthly는 월 파티션인 객체 유형. 정의에 없는 열 recorded_at으로 나눔(docs/design/object-store.md 「월 파티션과 보관 기간」).
var monthly = []string{"BotRun", "Commit"}

// projected는 DB의 트리거가 proposal_event에서 채우는 속성. 어느 역할도 쓰지 않음.
const projected = "Proposal.status"

// 새 표에 이력과 행 보안을 먼저 붙임. 정책이 없는 표는 소유자만 읽고 씀.
// 권한을 모두 거둔 뒤 다시 주므로 쓰는 쪽이 바뀌거나 손으로 준 권한이 남지 않음.
const preamble = `-- 정의에서 만든 권한. 고치지 않고 go run ./cmd/grants-gen > sql/grants.sql로 다시 만듦
-- 이 파일이 바뀌면 같은 내용을 새 번호의 migrations/NNNN_grants.sql로 더함

SELECT attach_history();
SELECT protect_rows();

DO $$
DECLARE
    service_roles text := (SELECT string_agg(quote_ident(rolname), ', ') FROM pg_roles WHERE rolname LIKE 'ontology\_%');
    target regclass;
BEGIN
    FOR target IN
        SELECT oid::regclass FROM pg_class
         WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p')
           AND (relname ~ '^(obj|link)_' OR relname IN ('proposal_event', 'action_log', 'action_log_head', 'action_ref', 'retention_policy'))
    LOOP
        EXECUTE format('REVOKE ALL ON %s FROM PUBLIC, %s', target, service_roles);
    END LOOP;
END $$;

GRANT SELECT, INSERT (id, proposal, status, refusal, actor, occurred_at) ON proposal_event TO ontology_api;
SELECT keep_policy('proposal_event', 'read', 'FOR ALL TO ontology_api USING (EXISTS (SELECT FROM obj_proposal o WHERE o.id = proposal_event.proposal)) WITH CHECK (true)');
`

// Grants는 정의 집합의 표와 열 권한 전체를 만듦. 같은 정의에서 늘 같은 글이 나옴.
func Grants(set defs.Set) string {
	var b strings.Builder
	b.WriteString(preamble)
	for _, name := range slices.Sorted(maps.Keys(set.Objects)) {
		b.WriteString("\n" + strings.Join(objectGrants(set.Objects[name]), "\n") + "\n")
	}
	for _, name := range slices.Sorted(maps.Keys(set.Links)) {
		b.WriteString("\n" + strings.Join(linkGrants(set.Links[name]), "\n") + "\n")
	}
	return b.String()
}

func objectGrants(o defs.Object) []string {
	table := "obj_" + defs.TableName(o.Name)
	names := slices.Sorted(maps.Keys(o.Properties))
	written := map[string][]string{} // 역할이 쓰는 열
	open := []string{"valid_from"}   // 가림 표지가 없는 열
	if slices.Contains(monthly, o.Name) {
		open = append(open, "recorded_at")
	}
	masked := false
	for _, name := range names {
		p := o.Properties[name]
		if o.Name+"."+name != projected {
			written[roleOf(p.Writer)] = append(written[roleOf(p.Writer)], name)
		}
		if len(p.Markings) == 0 {
			open = append(open, name)
		} else {
			masked = true
		}
	}
	read := "SELECT"
	if masked {
		read += columns(open)
	}
	grants := []string{grant(table, readerRoles, read)}
	for _, role := range slices.Sorted(maps.Keys(written)) {
		var privileges []string
		if strings.HasPrefix(role, syncPrefix) {
			privileges = append(privileges, "SELECT")
		}
		if role == roleOf(o.Common.Writer) {
			privileges = append(privileges, "INSERT"+columns(written[role]))
		}
		if !slices.Contains(records, o.Name) {
			changed := slices.DeleteFunc(written[role], func(name string) bool { return name == "id" })
			privileges = append(privileges, "UPDATE"+columns(changed))
		}
		if len(privileges) > 0 {
			grants = append(grants, grant(table, role, privileges...))
		}
	}
	return append(grants,
		policy(table, "analyst", "FOR SELECT TO "+analystRole+" USING (markings = '{}' AND "+authz.Complete("")+")"),
		policy(table, "api", "FOR ALL TO "+apiRole+" USING (markings <@ (SELECT passed_markings()) AND "+authz.Complete("")+") WITH CHECK (true)"),
		workPolicy(table, slices.Sorted(maps.Keys(written))),
	)
}

// policy는 행 보안의 정책 하나. 그대로인 정책은 DB가 건드리지 않음.
func policy(table, name, clause string) string {
	return fmt.Sprintf("SELECT keep_policy('%s', '%s', '%s');", table, name, strings.ReplaceAll(clause, "'", "''"))
}

// workPolicy는 파생 작업과 그 표를 쓰는 수집기가 표지와 상관없이 모든 행을 읽고 쓰는 정책.
func workPolicy(table string, writers []string) string {
	roles := []string{deriveRole}
	for _, role := range writers {
		if strings.HasPrefix(role, syncPrefix) {
			roles = append(roles, role)
		}
	}
	return policy(table, "work", "FOR ALL TO "+strings.Join(roles, ", ")+" USING (true) WITH CHECK (true)")
}

func linkGrants(l defs.Link) []string {
	table := "link_" + l.Name
	role := roleOf(l.Writer)
	var privileges []string
	if strings.HasPrefix(role, syncPrefix) {
		privileges = append(privileges, "SELECT")
	}
	changed := []string{"props", "source_version", "observed_at"}
	privileges = append(privileges, "INSERT"+columns(append([]string{"from_id", "to_id"}, changed...)))
	if !ofRecord(l) {
		// 링크에는 deleted_at이 없어 끊긴 링크는 행을 지움. 이전 상태는 이력에 남음.
		privileges = append(privileges, "UPDATE"+columns(changed), "DELETE")
	}
	return []string{
		grant(table, readerRoles, "SELECT"),
		grant(table, role, privileges...),
		policy(table, "read", "FOR ALL TO "+analystRole+", "+apiRole+" USING ("+
			visible(l, table+".from_id", func(e defs.End) []string { return e.From })+" AND "+
			visible(l, table+".to_id", func(e defs.End) []string { return e.To })+") WITH CHECK (true)"),
		workPolicy(table, []string{role}),
	}
}

// visible은 링크의 한쪽 끝 객체가 보이는지 보는 조건. 하위 질의에도 객체 표의 정책이 걸림.
func visible(l defs.Link, column string, types func(defs.End) []string) string {
	var names []string
	for _, e := range l.Ends {
		names = append(names, types(e)...)
	}
	slices.Sort(names)
	var ends []string
	for _, name := range slices.Compact(names) {
		ends = append(ends, "EXISTS (SELECT FROM obj_"+defs.TableName(name)+" o WHERE o.id = "+column+")")
	}
	return "(" + strings.Join(ends, " OR ") + ")"
}

// ofRecord는 액션 기록에서 나가는 링크인지 봄. 기록과 함께 생기고 바뀌지 않음.
func ofRecord(l defs.Link) bool {
	return slices.ContainsFunc(l.Ends, func(e defs.End) bool {
		return slices.ContainsFunc(e.From, func(name string) bool { return slices.Contains(records, name) })
	})
}

// roleOf는 쓰는 쪽의 DB 역할. 액션이 쓰는 값은 온톨로지 API를 거쳐 들어옴.
func roleOf(w defs.Writer) string {
	switch w {
	case "action":
		return apiRole
	case "derived":
		return deriveRole
	}
	return syncPrefix + strings.TrimPrefix(string(w), "source:")
}

func grant(tables, role string, privileges ...string) string {
	if len(privileges) == 1 {
		return fmt.Sprintf("GRANT %s ON %s TO %s;", privileges[0], tables, role)
	}
	return fmt.Sprintf("GRANT %s\n    ON %s TO %s;", strings.Join(privileges, ",\n    "), tables, role)
}

// columns는 이름을 늘 따옴표로 감쌈. limit, user 같은 예약어도 속성 이름이 될 수 있음.
func columns(names []string) string { return ` ("` + strings.Join(names, `", "`) + `")` }
