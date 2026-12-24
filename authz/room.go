package authz

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// evidenceTypes는 근거로 받는 객체 ID의 앞부분. types/의 id_prefix 전부.
var evidenceTypes = []string{
	"alert", "approval", "bot", "bot_run", "check_run", "commit", "deploy", "doc", "endpoint", "execution", "finding", "incident",
	"ip_block", "issue", "mute", "outcome", "person", "pr", "proposal", "repo", "service", "team", "thread", "unit",
}

// Room은 메신저 방의 구성원 모두가 근거를 볼 수 있는지 판정함.
type Room struct {
	db     roomReader
	prefix string
}

// NewRoom의 workspace는 Person.slack_user_id가 속한 Slack 워크스페이스의 ID.
func NewRoom(d *Decider, workspace string) Room { return Room{d, "slack:" + workspace + "/"} }

// roomReader는 판정에 쓰는 DB 읽기. *Decider가 구현함.
type roomReader interface {
	// slackPeople은 재직 중인 사람만 돌려줌. 모르는 사용자는 빠짐.
	slackPeople(ctx context.Context, users []string) ([]roomPerson, error)
	// seenBy는 person에게 보이는 근거의 표지. 없거나 보이지 않는 근거는 빠짐.
	seenBy(ctx context.Context, person string, evidence []string) (map[string][]string, error)
}

type roomPerson struct {
	id string
	Subject
}

// AllCanRead는 구성원(slack:<팀>/<사용자>) 모두가 근거를 모두 볼 수 있을 때만 참.
// 모르는 구성원, 다른 워크스페이스의 구성원, 없는 근거가 하나라도 있거나 어느 한쪽이 비면 거짓.
func (r Room) AllCanRead(ctx context.Context, members, evidence []string) (bool, error) {
	var users []string
	for _, member := range members {
		user, ok := strings.CutPrefix(member, r.prefix)
		if !ok {
			return false, nil
		}
		users = append(users, user)
	}
	slices.Sort(users)
	users = slices.Compact(users)
	if len(users) == 0 || len(evidence) == 0 {
		return false, nil
	}
	people, err := r.db.slackPeople(ctx, users)
	if err != nil {
		return false, err
	}
	if len(people) != len(users) {
		return false, nil
	}
	// 표지가 빠진 비공개 객체는 누구에게도 보이지 않으므로 한 사람의 눈으로 읽고, 나머지는 그 표지로 견줌
	seen, err := r.db.seenBy(ctx, people[0].id, evidence)
	if errors.Is(err, ErrUnknownSubject) { // 두 질의 사이에 퇴사함
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, id := range evidence {
		markings, ok := seen[id]
		if !ok {
			return false, nil
		}
		for _, p := range people {
			if slices.ContainsFunc(markings, func(m string) bool { return !slices.Contains(p.markings, m) }) {
				return false, nil
			}
		}
	}
	return true, nil
}

func (d *Decider) slackPeople(ctx context.Context, users []string) ([]roomPerson, error) {
	rows, err := d.db.Query(ctx, "SELECT p, person_markings(p) FROM people_by_slack($1) p", users)
	if err != nil {
		return nil, err
	}
	people, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (roomPerson, error) {
		var p roomPerson
		err := row.Scan(&p.id, &p.markings)
		p.markings = append(p.markings, p.granted(d.config.Markings)...)
		return p, err
	})
	// 표지가 NULL이면 퇴사자. 통과하는 표지가 없는 사람은 빈 배열
	return slices.DeleteFunc(people, func(p roomPerson) bool { return p.markings == nil }), err
}

func (d *Decider) seenBy(ctx context.Context, person string, evidence []string) (map[string][]string, error) {
	ids := map[string][]string{}
	for _, id := range evidence {
		kind, _, _ := strings.Cut(id, ":")
		if !slices.Contains(evidenceTypes, kind) {
			continue
		}
		ids[kind] = append(ids[kind], id)
	}
	seen := map[string][]string{}
	err := d.As(ctx, person, func(tx pgx.Tx, s Subject) error {
		for _, kind := range slices.Sorted(maps.Keys(ids)) {
			rows, err := tx.Query(ctx, fmt.Sprintf("SELECT o.id, o.markings FROM %s o WHERE o.id = ANY ($2) AND %s", evidenceTable(kind), s.Filter("o", 1)), s.Markings(), ids[kind])
			if err != nil {
				return err
			}
			var id string
			var markings []string
			if _, err := pgx.ForEachRow(rows, []any{&id, &markings}, func() error {
				seen[id] = slices.Clone(markings)
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	})
	return seen, err
}

// evidenceTable은 표의 이름. 풀 리퀘스트만 ID의 앞부분과 유형의 이름이 다름.
func evidenceTable(kind string) string {
	if kind == "pr" {
		kind = "pull_request"
	}
	return "obj_" + kind
}
