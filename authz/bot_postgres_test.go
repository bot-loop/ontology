//go:build integration

package authz

import (
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"ontology/internal/pgtest"
)

// asked는 account가 요청한 토큰의 claim.
func asked(account, dataScope string) map[string]any {
	return map[string]any{"on_behalf_of": account, "act_chain": []string{account, "bot:doc-answer"}, "data_scope": dataScope}
}

// asBot은 토큰을 검증한 트랜잭션에서 f를 부름.
func (e env) asBot(change map[string]any, f func(pgx.Tx, Subject, Claims)) {
	e.Helper()
	called := false
	err := newBots(e.T, NewDecider(e.api, e.config)).As(e.Context(), signToken(e.T, change), ScopeQuery, "open_issues", func(tx pgx.Tx, s Subject, c Claims) error {
		called = true
		f(tx, s, c)
		return nil
	})
	if err != nil || !called {
		e.Fatalf("%v: 오류 %v, 실행 %t", change, err, called)
	}
}

const passedMarkings = "SELECT unnest(passed_markings())"

func testBotScope(e env) {
	want := e.world()
	e.team("team:platform-admins", nil)
	e.link("member_of", "person:all", "team:platform-admins") // 사람은 pii까지 통과함
	customer := []string{"incident:1", "incident:1>alert:1"}
	for _, person := range people {
		account := "github:" + person // env.person이 github_login에 ID를 적음
		e.asBot(asked(account, "customer"), func(tx pgx.Tx, s Subject, c Claims) {
			e.same(person+"이 요청한 customer 봇", e.rows(tx, everything), want[person])
			if c.Subject != "bot:doc-answer" || c.OnBehalfOf != account {
				e.Errorf("claim %+v", c)
			}
		})
		e.asBot(asked(account, "internal"), func(tx pgx.Tx, s Subject, _ Claims) {
			visible := slices.DeleteFunc(slices.Clone(want[person]), func(id string) bool { return slices.Contains(customer, id) })
			e.same(person+"이 요청한 internal 봇", e.rows(tx, everything), visible)
			objects := slices.DeleteFunc(visible, func(id string) bool {
				return strings.Contains(id, ">") || strings.HasPrefix(id, "proposal_event:")
			})
			e.same(person+"이 요청한 봇의 거름", e.rows(e.admin, worldObjects(s.Filter("o", 1)), s.Markings()), objects)
		})
		e.same(person+"이 요청한 봇 다음의 질의", e.rows(e.api, everything), nil)
	}
	e.as("person:all", func(tx pgx.Tx, s Subject) {
		if !s.Holds("admin", "") || !slices.Contains(e.rows(tx, passedMarkings), "pii") {
			e.Errorf("사람의 표지 %q", s.Markings())
		}
	})
	for scope, markings := range map[string][]string{"internal": nil, "customer": {"data:customer"}} {
		e.asBot(asked("github:person:all", scope), func(tx pgx.Tx, s Subject, _ Claims) {
			passed := append([]string{"repo:closed", "security", "team:platform-admins", "team:security", "team:support"}, markings...)
			e.same(scope+" 봇의 표지", e.rows(tx, passedMarkings), passed)
			if s.Holds("admin", "") || s.Holds("security-approver", "team:security") || s.Holds("member", "team:security") {
				e.Errorf("%s 봇이 요청자의 역할을 가짐", scope)
			}
		})
	}
}

func testBotSchedule(e env) {
	want := e.world()
	schedule := func(owner, dataScope string) map[string]any {
		claims := withoutRequester("schedule")
		claims["owner"], claims["data_scope"] = owner, dataScope
		return claims
	}
	see := func(what string, claims map[string]any, ids []string) {
		e.Helper()
		e.asBot(claims, func(tx pgx.Tx, _ Subject, _ Claims) { e.same(what, e.rows(tx, everything), ids) })
	}
	outsider := want["person:outsider"]
	guard := want["person:guard"]
	see("보안 팀의 예약 실행", schedule("security", "internal"), guard)
	see("지원 팀의 예약 실행", schedule("support", "customer"), slices.Concat(outsider, []string{"doc:2"}))

	// 저장소는 소유하고 구성원이 읽을 수 있어야 보임
	member := want["person:member"]
	e.link("repo_owned_by", "repo:closed", "team:security")
	both := want["person:both"]
	see("소유한 저장소", schedule("security", "internal"), both)
	e.team("team:company", nil)
	e.team("team:docs", "team:company")
	e.team("team:writers", "team:docs")
	see("소유하지 않은 저장소", schedule("docs", "internal"), outsider)
	e.link("repo_owned_by", "repo:closed", "team:company")
	see("구성원이 없는 팀", schedule("docs", "internal"), outsider)
	e.link("member_of", "person:outsider", "team:docs")
	see("읽지 못하는 구성원만 있는 팀", schedule("docs", "internal"), outsider)
	e.link("member_of", "person:member", "team:writers")
	see("상위 팀의 저장소를 하위 팀의 구성원이 읽음", schedule("docs", "internal"), member)
	e.same("팀의 표지", e.pretend("team:docs", "", passedMarkings), []string{"repo:closed", "team:company", "team:docs"})
	e.exec("UPDATE obj_person SET active = false WHERE id = 'person:member'")
	see("퇴사한 구성원만 읽을 수 있음", schedule("docs", "internal"), outsider)
	e.exec("UPDATE obj_person SET active = true WHERE id = 'person:member'")
	e.exec("UPDATE repo_access SET read_at = now() - interval '25 hours' WHERE repo = 'repo:closed'")
	see("오래된 접근 목록", schedule("docs", "internal"), outsider)

	pgtest.Denied(e.T, "ontology_api", "SELECT team_markings('team:docs')")
}

func (e env) refused(what string, claims map[string]any, want error) {
	e.Helper()
	err := newBots(e.T, NewDecider(e.api, e.config)).As(e.Context(), signToken(e.T, claims), ScopeQuery, "open_issues", func(pgx.Tx, Subject, Claims) error {
		e.Errorf("%s: 거부할 요청을 실행함", what)
		return nil
	})
	if !errors.Is(err, want) {
		e.Errorf("%s: 오류 %v, 기대값 %v", what, err, want)
	}
}

func testBotRequester(e env) {
	e.world()
	e.exec("UPDATE obj_person SET github_login = 'Octo-Cat', slack_user_id = 'U1', jira_account_id = '5b10:ab' WHERE id = 'person:member'")
	for _, account := range []string{"github:octo-cat", "github:OCTO-CAT", "slack:T1/U1", "jira:example.atlassian.net/5b10:ab"} {
		e.asBot(asked(account, "internal"), func(tx pgx.Tx, _ Subject, _ Claims) {
			e.same(account, e.rows(tx, passedMarkings), []string{"repo:closed"})
		})
	}
	for _, account := range []string{"github:nobody", "slack:T1/u1", "slack:T1/5b10:ab", "slack:T1/U1/U1", "jira:example.atlassian.net/U1", "github:slack:T1/U1"} {
		e.refused(account, asked(account, "internal"), ErrUnknownSubject)
	}
	e.exec("UPDATE obj_person SET slack_user_id = 'U1' WHERE id = 'person:guard'")
	e.refused("두 사람의 계정", asked("slack:T1/U1", "internal"), ErrUnknownSubject)
	e.exec("UPDATE obj_person SET slack_user_id = 'U2', active = false WHERE id = 'person:guard'")
	e.refused("비활성인 사람", asked("slack:T1/U2", "internal"), ErrUnknownSubject)
	e.exec("SELECT pseudonymize_person('person:member', now())")
	e.refused("퇴사한 사람", asked("slack:T1/U1", "internal"), ErrUnknownSubject)
}

func testBotRefused(e env) {
	e.world()
	e.refused("요청자 없는 끼어들기", withoutRequester("interject"), ErrNoRequester)
	claims := withoutRequester("schedule")
	claims["owner"] = "nobody"
	e.refused("모르는 소유 팀", claims, ErrUnknownSubject)
	admin := newBots(e.T, NewDecider(connect(e.T, pgtest.Owner), e.config))
	err := admin.As(e.Context(), signToken(e.T, asked("github:person:member", "internal")), ScopeQuery, "open_issues", func(pgx.Tx, Subject, Claims) error {
		e.Error("소유자의 접속으로 요청을 실행함")
		return nil
	})
	if !errors.Is(err, ErrUnprotected) {
		e.Errorf("소유자의 접속: 오류 %v", err)
	}
	fails := errors.New("요청이 실패함")
	err = newBots(e.T, NewDecider(e.api, e.config)).As(e.Context(), signToken(e.T, asked("github:person:member", "internal")), ScopeQuery, "open_issues",
		func(pgx.Tx, Subject, Claims) error { return fails })
	if !errors.Is(err, fails) {
		e.Errorf("f의 오류 대신 %v", err)
	}
}
