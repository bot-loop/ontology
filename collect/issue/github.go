package issue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"ontology/collect/core"
)

var fullName = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9._-]+$`)

// gitHub는 GraphQL로 읽음. 객체 ID인 node_id로 이슈를 바로 찾는 경로가 REST에는 없음.
type gitHub struct {
	*caller
	url   string
	repos []string // 소문자. GitHub은 저장소 이름의 대소문자를 가리지 않음
}

func newGitHub(c Config) (*gitHub, error) {
	g := &gitHub{url: "https://api.github.com/graphql"}
	for _, repo := range split(c.GitHubRepos) {
		if !fullName.MatchString(repo) {
			return nil, fmt.Errorf("github 저장소 %q가 소유자/저장소 형식이 아님", repo)
		}
		g.repos = append(g.repos, strings.ToLower(repo))
	}
	if len(g.repos) == 0 {
		return nil, errors.New("github 저장소 목록이 비어 있음")
	}
	var err error
	g.caller, err = newCaller(c.GitHubTokenFile, func(token string) string { return "Bearer " + token })
	if err != nil {
		return nil, fmt.Errorf("github: %w", err)
	}
	return g, nil
}

// split은 쉼표로 나눈 값. 빈 칸은 버림.
func split(list string) []string {
	var items []string
	for item := range strings.SplitSeq(list, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

// gitHubIDs는 이슈와 댓글 이벤트가 가리키는 이슈. 댓글도 updated_at을 바꿈. PR의 댓글은 뺌.
func gitHubIDs(e core.Event) ([]string, error) {
	if !strings.HasPrefix(e.Type, "issues.") && !strings.HasPrefix(e.Type, "issue_comment.") {
		return nil, nil
	}
	type node struct {
		NodeID      string          `json:"node_id"`
		PullRequest json.RawMessage `json:"pull_request"`
	}
	var body struct {
		Issue   node
		Changes struct {
			NewIssue node `json:"new_issue"` // issues.transferred에서 옮겨 간 이슈
		}
	}
	if err := readBody(e, &body); err != nil {
		return nil, err
	}
	if body.Issue.PullRequest != nil {
		return nil, nil
	}
	if body.Issue.NodeID == "" {
		return nil, fmt.Errorf("%s 이벤트에 issue.node_id가 없음", e.Type)
	}
	ids := []string{body.Issue.NodeID}
	if moved := body.Changes.NewIssue.NodeID; moved != "" {
		ids = append(ids, moved)
	}
	return ids, nil
}

// gitHubFields의 assignees는 첫 사람만 읽음. assigned_to는 이슈 하나에 한 사람임.
const gitHubFields = `id number title state updatedAt url body
	author { login }
	assignees(first: 1) { nodes { login } }
	labels(first: 100) { nodes { name } }
	repository { id nameWithOwner visibility }`

const (
	gitHubIssue = `query($id: ID!) { node(id: $id) { ... on Issue { ` + gitHubFields + ` } } }`
	// 옛 이름으로 다른 저장소가 읽히지 않게 이름이 바뀐 저장소를 따라가지 않음
	gitHubIssues = `query($owner: String!, $name: String!, $after: String) {
	repository(owner: $owner, name: $name, followRenames: false) {
		issues(first: 100, after: $after, orderBy: {field: CREATED_AT, direction: ASC}) {
			nodes { ` + gitHubFields + ` }
			pageInfo { hasNextPage endCursor }
		}
	}
}`
)

type gitHubNode struct {
	ID         string
	Number     int
	Title      string
	State      string // OPEN, CLOSED
	UpdatedAt  time.Time
	URL        string
	Body       digest
	Author     struct{ Login string } // 지운 계정이면 null
	Assignees  struct{ Nodes []struct{ Login string } }
	Labels     struct{ Nodes []struct{ Name string } }
	Repository struct {
		ID, NameWithOwner string
		Visibility        string // PUBLIC, PRIVATE, INTERNAL
	}
}

func (n gitHubNode) issue() issue {
	i := issue{
		id:       n.ID,
		key:      fmt.Sprintf("%s#%d", n.Repository.NameWithOwner, n.Number),
		title:    n.Title,
		status:   strings.ToLower(n.State),
		category: "todo", // GitHub에는 진행 중 상태가 없음
		reporter: strings.ToLower(n.Author.Login),
		updated:  n.UpdatedAt,
		url:      n.URL,
		body:     n.Body,
		repo:     n.Repository.ID,
	}
	if n.State == "CLOSED" {
		i.category = "done"
	}
	if len(n.Assignees.Nodes) > 0 {
		i.assignee = strings.ToLower(n.Assignees.Nodes[0].Login)
	}
	for _, label := range n.Labels.Nodes {
		i.labels = append(i.labels, label.Name)
	}
	if n.Repository.Visibility != "PUBLIC" {
		i.markings = []string{"repo:" + n.Repository.ID}
	}
	return i
}

func (g *gitHub) fetch(ctx context.Context, id string) (issue, error) {
	var data struct{ Node *gitHubNode }
	if err := g.query(ctx, gitHubIssue, map[string]any{"id": id}, &data); err != nil {
		return issue{}, err
	}
	switch {
	case data.Node == nil:
		return issue{}, errors.New("github: 이슈도 오류도 없는 응답")
	case data.Node.ID == "":
		return issue{}, fmt.Errorf("%w: 이슈가 아닌 node_id", core.ErrInvalid)
	case data.Node.ID != id: // 다른 저장소로 옮겨져 새 ID를 받음
		return issue{}, errMissing
	case !slices.Contains(g.repos, strings.ToLower(data.Node.Repository.NameWithOwner)):
		return issue{}, errMissing
	}
	return data.Node.issue(), nil
}

func (g *gitHub) containers() []string { return g.repos }

func (g *gitHub) list(ctx context.Context, repo, after string) ([]issue, string, error) {
	owner, name, _ := strings.Cut(repo, "/")
	var data struct {
		Repository *struct {
			Issues struct {
				Nodes    []gitHubNode
				PageInfo struct {
					HasNextPage bool
					EndCursor   string
				}
			}
		}
	}
	err := g.query(ctx, gitHubIssues, map[string]any{"owner": owner, "name": name, "after": optional(after)}, &data)
	if err != nil {
		return nil, "", err
	}
	if data.Repository == nil {
		return nil, "", errors.New("github: 저장소도 오류도 없는 응답")
	}
	var page []issue
	for _, node := range data.Repository.Issues.Nodes {
		page = append(page, node.issue())
	}
	info := data.Repository.Issues.PageInfo
	if !info.HasNextPage {
		return page, "", nil
	}
	if info.EndCursor == "" || info.EndCursor == after {
		return nil, "", errors.New("github: 다음 쪽의 자리가 없음")
	}
	return page, info.EndCursor, nil
}

// query는 GraphQL 질의 하나. 오류도 HTTP 200으로 오므로 종류를 여기서 나눔.
func (g *gitHub) query(ctx context.Context, query string, variables map[string]any, data any) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return err
	}
	reply := struct {
		Data   any
		Errors []struct {
			Type string
			Path []any
		}
	}{Data: data}
	header, err := g.call(ctx, http.MethodPost, g.url, body, &reply)
	if err != nil {
		return fmt.Errorf("github: %w", err)
	}
	missing := false
	for _, e := range reply.Errors {
		switch {
		case e.Type == "RATE_LIMITED":
			return &core.RetryAfterError{Wait: retryAfter(http.StatusTooManyRequests, header), Err: errors.New("github: 요청 한도를 다 씀")}
		case e.Type == "NOT_FOUND" && len(e.Path) == 1: // 더 깊은 자리는 이슈의 필드 하나를 못 읽은 것
			missing = true
		default: // FORBIDDEN 등. message는 출처가 쓴 글이라 옮기지 않음
			return fmt.Errorf("github: GraphQL 오류 %q, 자리 %v", e.Type, e.Path)
		}
	}
	if missing {
		return errMissing
	}
	return nil
}
