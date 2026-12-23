package idp

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"ontology/collect/core"
)

// source는 정의의 source: 뒤에 적은 수집기 이름.
const source = "idp"

// ErrRefused는 IdP의 응답을 믿을 수 없어 아무것도 쓰지 않았다는 오류. 사람이 IdP를 확인해야 함.
var ErrRefused = errors.New("적용하지 않음")

// Report는 적용한 결과.
type Report struct {
	Changed       int
	Same          int
	Pseudonymized int
	DeletedTeams  int
	// Outdated는 updated_at이 저장된 것보다 앞서 쓰지 않은 객체. 소속을 뺀 것도 반영되지 않았을 수 있음
	Outdated []string
}

// Sync는 read가 돌려준 사람과 그룹 전체에 맞춤. 한 트랜잭션이라 오류가 나면 아무것도 바뀌지 않음.
// allowDrop은 사람이 IdP를 확인한 뒤 인원 감소를 받아들일 때 씀. 빈 응답은 그때도 거부함.
func Sync(ctx context.Context, pool *pgxpool.Pool, read func(context.Context) (Directory, error), allowDrop bool) (Report, error) {
	var report Report
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// 잠근 뒤에 읽음. 먼저 읽은 응답을 나중에 쓰면 그 사이 퇴사한 사람의 이름이 되살아남
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('collect-idp', 0))"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE ontology_sync_"+source); err != nil {
			return err
		}
		dir, err := read(ctx)
		if err != nil {
			return err
		}
		if err := dir.validate(); err != nil {
			return err
		}
		before, err := load(ctx, tx)
		if err != nil {
			return err
		}
		next := newRoster(dir)
		if err := next.empty(); err != nil {
			return err
		}
		if reasons := before.drops(next); len(reasons) > 0 && !allowDrop {
			return fmt.Errorf("%w: %s", ErrRefused, strings.Join(reasons, ", "))
		}
		report, err = apply(ctx, tx, dir, before, next)
		return err
	})
	if err != nil {
		return Report{}, err
	}
	return report, nil
}

// roster는 활성인 사람, 지워지지 않은 팀, 팀마다의 구성원. 모두 객체 ID임.
type roster struct {
	people  map[string]bool
	teams   map[string]bool
	members map[string]map[string]bool
}

// newRoster는 비활성 계정을 구성원에서 뺌.
func newRoster(dir Directory) roster {
	r := roster{map[string]bool{}, map[string]bool{}, map[string]map[string]bool{}}
	for _, u := range dir.Users {
		if *u.Active {
			r.people[personID(u.ID)] = true
		}
	}
	for _, g := range dir.Groups {
		team := teamID(g.Slug)
		r.teams[team] = true
		for _, id := range g.Members {
			if r.people[personID(id)] {
				r.join(team, personID(id))
			}
		}
	}
	return r
}

func (r roster) join(team, person string) {
	if r.members[team] == nil {
		r.members[team] = map[string]bool{}
	}
	r.members[team][person] = true
}

// load는 저장된 상태를 읽음. 가명 처리를 마친 사람은 active가 false라 빠짐.
func load(ctx context.Context, tx pgx.Tx) (roster, error) {
	r := roster{map[string]bool{}, map[string]bool{}, map[string]map[string]bool{}}
	var team, person string
	for _, q := range []struct {
		sql  string
		into []any
		add  func()
	}{
		{"SELECT id FROM obj_person WHERE active IS NOT FALSE", []any{&person}, func() { r.people[person] = true }},
		{"SELECT id FROM obj_team WHERE deleted_at IS NULL", []any{&team}, func() { r.teams[team] = true }},
		// 팀이 조직 단위에 속한 링크도 같은 표에 있음
		{"SELECT to_id, from_id FROM link_member_of WHERE starts_with(from_id, 'person:')", []any{&team, &person}, func() { r.join(team, person) }},
	} {
		rows, err := tx.Query(ctx, q.sql)
		if err != nil {
			return roster{}, err
		}
		if _, err := pgx.ForEachRow(rows, q.into, func() error { q.add(); return nil }); err != nil {
			return roster{}, err
		}
	}
	return r, nil
}

// empty는 조회가 실패한 IdP가 돌려줄 만한 빈 응답을 거부함.
func (r roster) empty() error {
	switch {
	case len(r.people) == 0:
		return fmt.Errorf("%w: 활성인 사람이 없음", ErrRefused)
	case len(r.teams) == 0:
		return fmt.Errorf("%w: 그룹이 없음", ErrRefused)
	case len(r.members) == 0:
		return fmt.Errorf("%w: 구성원이 있는 그룹이 없음", ErrRefused)
	}
	return nil
}

// drops는 r에서 next로 바꿀 때 급격히 줄어드는 곳. 기준은 docs/design/collector-idp.md 「인원 감소」에 있음.
func (r roster) drops(next roster) []string {
	var reasons []string
	left := 0
	for person := range r.people {
		if !next.people[person] {
			left++
		}
	}
	if left > 1 && left*10 > len(r.people) {
		reasons = append(reasons, fmt.Sprintf("활성인 사람 %d명 중 %d명이 없어짐", len(r.people), left))
	}
	for _, team := range slices.Sorted(maps.Keys(r.members)) {
		kept, removed := 0, 0
		for person := range r.members[team] {
			switch {
			case next.members[team][person]:
				kept++
			case next.people[person]: // 퇴사자는 위에서 셈
				removed++
			}
		}
		if removed > 0 && len(next.members[team]) == 0 || removed > 1 && removed > kept {
			reasons = append(reasons, fmt.Sprintf("%s의 재직 중인 구성원 %d명 중 %d명이 빠짐", team, kept+removed, removed))
		}
	}
	return reasons
}

func apply(ctx context.Context, tx pgx.Tx, dir Directory, before, next roster) (Report, error) {
	var report Report
	store := core.NewStore(tx)
	observed, err := store.Now(ctx)
	if err != nil {
		return report, err
	}
	write := func(ref core.Ref, snap core.Snapshot) error {
		snap.System, snap.Markings = source, []string{}
		result, err := store.Write(ctx, source, ref, observed, snap)
		switch result {
		case core.Changed:
			report.Changed++
		case core.Same:
			report.Same++
		case core.Skipped:
			report.Outdated = append(report.Outdated, ref.ID)
		}
		return err
	}
	for _, g := range dir.Groups {
		var parent any
		if g.Parent != nil {
			parent = teamID(*g.Parent)
		}
		if err := write(core.Ref{Type: "Team", ID: teamID(g.Slug)}, core.Snapshot{Version: g.UpdatedAt, Properties: map[string]any{
			"name": g.Name, "slug": g.Slug, "parent": parent, "oncall_schedule_ref": g.OncallScheduleRef, "channel_id": g.ChannelID,
		}}); err != nil {
			return report, err
		}
	}
	teams := map[string][]core.LinkEnd{}
	for _, team := range slices.Sorted(maps.Keys(next.members)) {
		for person := range next.members[team] {
			teams[person] = append(teams[person], core.LinkEnd{ID: team})
		}
	}
	for _, u := range dir.Users {
		id := personID(u.ID)
		if !next.people[id] {
			continue
		}
		if err := write(core.Ref{Type: "Person", ID: id}, core.Snapshot{Version: u.UpdatedAt, Properties: map[string]any{
			"display_name": u.DisplayName, "github_login": u.GitHubLogin, "slack_user_id": u.SlackUserID, "jira_account_id": u.JiraAccountID, "active": true,
		}, Links: []core.LinkSet{{Link: "member_of", Ends: teams[id]}}}); err != nil {
			return report, err
		}
	}
	for _, person := range slices.Sorted(maps.Keys(before.people)) {
		if next.people[person] {
			continue
		}
		if _, err := tx.Exec(ctx, "SELECT pseudonymize_person($1, $2)", person, observed); err != nil {
			return report, err
		}
		report.Pseudonymized++
	}
	for _, team := range slices.Sorted(maps.Keys(before.teams)) {
		if next.teams[team] {
			continue
		}
		if _, err := store.Delete(ctx, source, core.Ref{Type: "Team", ID: team}, observed); err != nil {
			return report, err
		}
		report.DeletedTeams++
	}
	return report, nil
}

func personID(id string) string { return "person:" + id }
func teamID(slug string) string { return "team:" + slug }
