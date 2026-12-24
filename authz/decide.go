package authz

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrUnknownSubject = errors.New("모르는 주체")
	ErrUnprotected    = errors.New("행 보안이 걸리지 않는 접속")
)

const configVersion = "authz_roles.v1"

// member는 물어본 팀의 구성원이면 가지는 역할. 설정에 적지 않음.
const member = "member"

// 설정에 빠짐없이 적어야 하는 이름. 표지는 passed_markings()가 설정에서 받는 셋과 같음.
var (
	configRoles    = []string{"admin", "analyst", "oncall", "ontology-editor", "release-approver", "security-approver", "security-oncall"}
	configMarkings = []string{"data:customer", "pii", "security"}
)

// Config는 역할과 표지를 IdP 그룹에 이음.
type Config struct {
	APIVersion string              `json:"api_version"`
	Roles      map[string][]string `json:"roles"`
	Markings   map[string][]string `json:"markings"`
}

// ReadConfig는 authz_roles.v1을 읽음. 모르는 필드와 이름, 겹친 이름, 빠진 이름, team:<slug>가 아닌 그룹은 오류.
func ReadConfig(r io.Reader) (Config, error) {
	var c Config
	if err := json.UnmarshalRead(r, &c, json.RejectUnknownMembers(true)); err != nil {
		return Config{}, fmt.Errorf("역할 설정을 읽지 못함: %w", err)
	}
	if c.APIVersion != configVersion {
		return Config{}, fmt.Errorf("역할 설정의 api_version이 %s가 아님: %q", configVersion, c.APIVersion)
	}
	if err := errors.Join(checkGroups("roles", c.Roles, configRoles), checkGroups("markings", c.Markings, configMarkings)); err != nil {
		return Config{}, err
	}
	return c, nil
}

func checkGroups(field string, groups map[string][]string, names []string) error {
	for _, name := range names {
		if groups[name] == nil {
			return fmt.Errorf("역할 설정의 %s에 %s가 없음. 아무에게도 주지 않으면 []를 적음", field, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(groups)) {
		if !slices.Contains(names, name) {
			return fmt.Errorf("역할 설정의 %s에 모르는 이름 %q", field, name)
		}
		for _, group := range groups[name] {
			if slug, ok := strings.CutPrefix(group, "team:"); !ok || slug == "" {
				return fmt.Errorf("역할 설정의 %s.%s에 team:<slug>가 아닌 그룹 %q", field, name, group)
			}
		}
	}
	return nil
}

// Subject는 As가 정한 사람 하나나 봇의 실행 하나. 영값은 아무 표지도 역할도 갖지 않음.
type Subject struct {
	markings []string
	roles    []string // 설정에 적은 역할 가운데 가진 것
	bot      bool
}

// Markings는 통과하는 표지. Filter의 매개변수로 넘김.
func (s Subject) Markings() []string { return slices.Clone(s.markings) }

// Holds는 역할을 가졌는지 봄. 팀을 함께 물으면 그 팀의 구성원이기도 해야 참. 봇은 요청자의 역할을 갖지 않음.
func (s Subject) Holds(role, team string) bool {
	if s.bot {
		return false
	}
	inTeam := strings.HasPrefix(team, "team:") && slices.Contains(s.markings, team)
	if role == member {
		return inTeam
	}
	return slices.Contains(s.roles, role) && (team == "" || inTeam)
}

// Filter는 표의 별명 alias에 거는 SQL 조건. arg는 Markings()를 넘긴 매개변수의 번호.
func (s Subject) Filter(alias string, arg int) string {
	return fmt.Sprintf("(%s.markings <@ $%d::text[] AND %s)", alias, arg, Complete(alias+"."))
}

// Complete는 표지가 빠진 비공개 객체를 거르는 SQL 조건. store가 정책을 만들 때도 씀.
// 앞의 두 조건은 markings_complete()를 덜 부르려는 것이고 결과를 바꾸지 않음.
func Complete(prefix string) string {
	return fmt.Sprintf("(EXISTS (SELECT FROM unnest(%[1]smarkings) m WHERE starts_with(m, 'repo:')) OR id_repo(%[1]sid) IN (SELECT open_repos()) OR markings_complete(%[1]sid, %[1]smarkings))", prefix)
}

// ValidRoles는 물어볼 수 있는 역할과 팀인지 봄. member는 팀이 있어야 함.
func ValidRoles(roles []string, team string) bool {
	for _, role := range roles {
		if !slices.Contains(configRoles, role) && (role != member || team == "") {
			return false
		}
	}
	return len(roles) > 0
}

// Decider는 주체가 통과하는 표지와 가진 역할을 정함. db는 ontology_api로 접속한 풀.
type Decider struct {
	db     *pgxpool.Pool
	config Config
}

func NewDecider(db *pgxpool.Pool, config Config) *Decider { return &Decider{db, config} }

// As는 주체를 정한 트랜잭션에서 f를 실행함. 사람만 받음.
// 모르는 주체면 f를 부르지 않고 ErrUnknownSubject, 정책이 걸리지 않는 접속이면 ErrUnprotected.
func (d *Decider) As(ctx context.Context, id string, f func(pgx.Tx, Subject) error) error {
	if !strings.HasPrefix(id, "person:") {
		return ErrUnknownSubject
	}
	return d.as(ctx, id, configMarkings, f)
}

// as는 As와 같고 역할에서 오는 표지를 allowed에 든 것만 줌. 정책도 좁힌 표지로 거름.
func (d *Decider) as(ctx context.Context, id string, allowed []string, f func(pgx.Tx, Subject) error) error {
	return pgx.BeginFunc(ctx, d.db, func(tx pgx.Tx) error {
		// set_config의 셋째 인자가 true라 트랜잭션이 끝나면 사라지고, 연결을 다시 쓰는 다음 요청에 주체가 남지 않음
		var protected bool
		var s Subject
		if err := tx.QueryRow(ctx, `SELECT set_config('ontology.subject', $1, true), set_config('ontology.role_markings', '', true),
			row_security_active('public.obj_person'), passed_markings()`, id).Scan(nil, nil, &protected, &s.markings); err != nil {
			return err
		}
		if !protected {
			return ErrUnprotected
		}
		if s.markings == nil {
			return ErrUnknownSubject
		}
		s.roles = s.granted(d.config.Roles)
		extra := slices.DeleteFunc(s.granted(d.config.Markings), func(marking string) bool { return !slices.Contains(allowed, marking) })
		if len(extra) > 0 {
			if _, err := tx.Exec(ctx, "SELECT set_config('ontology.role_markings', $1, true)", strings.Join(extra, ",")); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, "SELECT passed_markings()").Scan(&s.markings); err != nil {
				return err
			}
		}
		return f(tx, s)
	})
}

// granted는 groups에서 주체가 속한 그룹이 하나라도 있는 이름.
func (s Subject) granted(groups map[string][]string) []string {
	var names []string
	for _, name := range slices.Sorted(maps.Keys(groups)) {
		if slices.ContainsFunc(groups[name], func(group string) bool { return slices.Contains(s.markings, group) }) {
			names = append(names, name)
		}
	}
	return names
}

// Role은 주체가 가진 역할 가운데 roles에서 처음 나오는 것. 없거나 모르는 주체면 빈 글자.
func (d *Decider) Role(ctx context.Context, subject string, roles []string, team string) (string, error) {
	var held string
	err := d.As(ctx, subject, func(_ pgx.Tx, s Subject) error {
		if i := slices.IndexFunc(roles, func(role string) bool { return s.Holds(role, team) }); i >= 0 {
			held = roles[i]
		}
		return nil
	})
	if errors.Is(err, ErrUnknownSubject) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return held, nil
}
