// Package issue는 GitHub과 Jira의 이슈를 Issue 객체로 읽는 수집기.
// 규칙은 docs/design/collect-issue.md에 있음.
package issue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"ontology/collect/core"
)

const (
	github = "github"
	jira   = "jira"
	prefix = "issue:"
)

// errMissing은 자격은 통하는데 출처가 찾지 못한 이슈나 저장소, 프로젝트. 지워진 것과 읽을 권한이 거둬진 것을 출처가 구분해 주지 않음.
var errMissing = errors.New("출처에 없거나 이 자격으로 볼 수 없음")

// issue는 두 출처의 이슈를 같은 모양으로 옮긴 것. 본문은 해시로만 옴.
type issue struct {
	id       string // 출처의 불변 ID
	key      string
	title    string
	status   string
	category string // todo, in_progress, done. 출처가 정하지 않았으면 빈 글자
	assignee string // 출처의 계정
	reporter string
	labels   []string
	due      string // 2026-12-31
	updated  time.Time
	url      string
	body     digest
	repo     string // GitHub 저장소의 node_id. Jira는 빈 글자
	markings []string
}

// tracker는 이슈가 있는 출처 하나.
type tracker interface {
	// fetch는 이슈 하나. 출처가 찾지 못하거나 수집 범위 밖이면 errMissing.
	fetch(ctx context.Context, id string) (issue, error)
	// containers는 수집하는 저장소나 프로젝트.
	containers() []string
	// list는 container의 이슈 한 쪽과 다음 쪽의 자리. 마지막 쪽이면 자리가 비어 있음.
	list(ctx context.Context, container, after string) (page []issue, next string, err error)
}

// Source는 core.Source의 구현. 설정한 출처의 이슈만 다룸.
type Source struct {
	pool     *pgxpool.Pool
	trackers map[string]tracker
	people   func(ctx context.Context, tracker string, accounts []string) (map[string]string, error)
}

// Config는 cmd/collector가 환경 변수에서 읽은 값. 한 출처의 값이 모두 비면 그 출처를 쓰지 않음.
type Config struct {
	GitHubTokenFile string
	GitHubRepos     string // 쉼표로 구분한 소유자/저장소
	JiraURL         string // 예: https://example.atlassian.net
	JiraUser        string // Jira Cloud 계정의 이메일. 비면 Data Center의 개인용 토큰으로 봄
	JiraTokenFile   string
	JiraProjects    string // 쉼표로 구분한 <프로젝트 키>=team:<slug>나 <프로젝트 키>=public
}

// New는 pool로 사람의 계정을 찾고 재대조의 결과를 씀.
func New(c Config, pool *pgxpool.Pool) (*Source, error) {
	s := &Source{pool: pool, trackers: map[string]tracker{}}
	s.people = s.lookUp
	if c.GitHubTokenFile != "" || c.GitHubRepos != "" {
		t, err := newGitHub(c)
		if err != nil {
			return nil, err
		}
		s.trackers[github] = t
	}
	if c.JiraURL != "" || c.JiraUser != "" || c.JiraTokenFile != "" || c.JiraProjects != "" {
		t, err := newJira(c)
		if err != nil {
			return nil, err
		}
		s.trackers[jira] = t
	}
	if len(s.trackers) == 0 {
		return nil, errors.New("GitHub과 Jira의 설정이 모두 비어 있음")
	}
	return s, nil
}

func (s *Source) Name() string { return "issue" }

func (s *Source) Refs(e core.Event) ([]core.Ref, error) {
	if s.trackers[e.Source] == nil {
		return nil, nil
	}
	var ids []string
	var err error
	switch e.Source {
	case github:
		ids, err = gitHubIDs(e)
	case jira:
		ids, err = jiraIDs(e)
	}
	refs := make([]core.Ref, len(ids))
	for i, id := range ids {
		refs[i] = refOf(id)
	}
	return refs, err
}

func (s *Source) Fetch(ctx context.Context, ref core.Ref) (core.Snapshot, error) {
	id := strings.TrimPrefix(ref.ID, prefix)
	name := github
	if jiraID.MatchString(id) {
		name = jira
	}
	t := s.trackers[name]
	if t == nil {
		return core.Snapshot{}, fmt.Errorf("%w: %s의 설정이 없음", core.ErrInvalid, name)
	}
	found, err := t.fetch(ctx, id)
	if errors.Is(err, errMissing) {
		return core.Snapshot{}, fmt.Errorf("%w: %w", core.ErrGone, err)
	}
	if err != nil {
		return core.Snapshot{}, err
	}
	snaps, err := s.snapshots(ctx, name, []issue{found})
	if err != nil {
		return core.Snapshot{}, err
	}
	return snaps[0], nil
}

func refOf(id string) core.Ref { return core.Ref{Type: "Issue", ID: prefix + id} }

// snapshots는 계정을 Person으로 바꿔 issues와 같은 순서로 돌려줌.
// 계정은 속성에 쓰지 않음. Person에서 pii 표지로 가리고 퇴사하면 지우는 값이라 여기 남으면 그 처리를 비켜 감.
func (s *Source) snapshots(ctx context.Context, name string, issues []issue) ([]core.Snapshot, error) {
	var accounts []string
	for _, i := range issues {
		accounts = append(accounts, i.assignee, i.reporter)
	}
	slices.Sort(accounts)
	accounts = slices.DeleteFunc(slices.Compact(accounts), func(a string) bool { return a == "" })
	people := map[string]string{}
	if len(accounts) > 0 {
		var err error
		if people, err = s.people(ctx, name, accounts); err != nil {
			return nil, fmt.Errorf("담당자의 Person 찾기: %w", err)
		}
	}
	snaps := make([]core.Snapshot, len(issues))
	for n, i := range issues {
		assigned := core.LinkSet{Link: "assigned_to"}
		if person := people[i.assignee]; person != "" {
			assigned.Ends = []core.LinkEnd{{ID: person}}
		}
		links := []core.LinkSet{assigned}
		if i.repo != "" {
			links = append(links, core.LinkSet{Link: "issue_in", Ends: []core.LinkEnd{{ID: "repo:" + i.repo}}})
		}
		labels := append([]string{}, i.labels...)
		slices.Sort(labels)
		snaps[n] = core.Snapshot{
			System:   name,
			Version:  i.updated,
			Markings: append([]string{}, i.markings...),
			Properties: map[string]any{
				"tracker":         name,
				"key":             i.key,
				"title":           i.title,
				"status":          i.status,
				"status_category": optional(i.category),
				"assignee":        optional(people[i.assignee]),
				"reporter":        optional(people[i.reporter]),
				"labels":          labels,
				"due":             optional(i.due),
				"updated_at":      i.updated,
				"url":             i.url,
				"body_hash":       optional(string(i.body)),
			},
			Links: links,
		}
	}
	return snaps, nil
}

func optional(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func readBody(e core.Event, into any) error {
	if err := json.Unmarshal(e.Body, into); err != nil {
		return fmt.Errorf("%s 이벤트의 본문: %w", e.Type, err)
	}
	return nil
}
