// Package github는 GitHub의 저장소, PR, 커밋, 체크를 읽는 수집기.
// 객체 ID, 권한, 속도 제한의 규칙은 docs/design/collect-github.md에 있음.
package github

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"ontology/collect/core"
)

// Config는 읽기 전용 GitHub App 설치 하나.
type Config struct {
	AppID          string
	InstallationID string
	PrivateKey     []byte            // PEM
	HTTP           http.RoundTripper // nil이면 기본 전송. 테스트가 녹화 응답으로 바꿈
}

// Source는 core.Source의 GitHub 구현.
type Source struct {
	client *client
	// Person은 GitHub 로그인이 가리키는 Person의 ID. 없으면 빈 글. Fetch를 부르기 전에 채움.
	Person func(ctx context.Context, login string) (string, error)
}

func New(config Config) (*Source, error) {
	key, err := parseKey(config.PrivateKey)
	if err != nil {
		return nil, err
	}
	return &Source{client: &client{
		http: &http.Client{Transport: config.HTTP, Timeout: 30 * time.Second}, api: "https://api.github.com",
		appID: config.AppID, installation: config.InstallationID, key: key, blocked: map[string]time.Time{},
	}}, nil
}

func (s *Source) Name() string { return "github" }

// 객체 ID. 저장소는 이름이 바뀌어도 그대로인 node_id로 가리킴.
func repoID(node string) string                    { return "repo:" + node }
func pullRequestID(node string, number int) string { return fmt.Sprintf("pr:%s#%d", node, number) }
func commitID(node, sha string) string             { return "commit:" + node + "@" + sha }
func checkRunID(node string) string                { return "check_run:" + node }

var idShapes = map[string]*regexp.Regexp{
	"Repo":        regexp.MustCompile(`^repo:([\w=-]+)$`),
	"PullRequest": regexp.MustCompile(`^pr:([\w=-]+)#([1-9][0-9]*)$`),
	"Commit":      regexp.MustCompile(`^commit:([\w=-]+)@([0-9a-f]{40}|[0-9a-f]{64})$`),
	"CheckRun":    regexp.MustCompile(`^check_run:([\w=-]+)$`),
}

// Refs는 웹훅이 가리키는 객체. 체크는 check_run 이벤트로만 옴. workflow_run에는 체크의 ID가 없음.
func (s *Source) Refs(e core.Event) ([]core.Ref, error) {
	if e.Source != s.Name() {
		return nil, nil
	}
	name, _, _ := strings.Cut(e.Type, ".")
	if !slices.Contains([]string{"repository", "push", "pull_request", "check_run"}, name) {
		return nil, nil
	}
	var body struct {
		Repository struct {
			Node          string `json:"node_id"`
			DefaultBranch string `json:"default_branch"`
		}
		PullRequest struct{ Number int } `json:"pull_request"`
		CheckRun    struct {
			Node string `json:"node_id"`
		} `json:"check_run"`
		Ref     string
		Commits []struct {
			ID       string
			Distinct bool
		}
	}
	if err := json.Unmarshal(e.Body, &body); err != nil {
		return nil, fmt.Errorf("%s 이벤트 읽기: %w", name, err)
	}
	var refs []core.Ref
	switch name {
	case "repository":
		refs = append(refs, core.Ref{Type: "Repo", ID: repoID(body.Repository.Node)})
	case "push":
		if body.Ref == "refs/heads/"+body.Repository.DefaultBranch { // CODEOWNERS가 바뀌었을 수 있음
			refs = append(refs, core.Ref{Type: "Repo", ID: repoID(body.Repository.Node)})
		}
		for _, commit := range body.Commits {
			if commit.Distinct { // 다른 브랜치로 이미 푸시된 커밋은 그때의 이벤트가 있었음
				refs = append(refs, core.Ref{Type: "Commit", ID: commitID(body.Repository.Node, commit.ID)})
			}
		}
	case "pull_request":
		refs = append(refs, core.Ref{Type: "PullRequest", ID: pullRequestID(body.Repository.Node, body.PullRequest.Number)})
	case "check_run":
		refs = append(refs, core.Ref{Type: "CheckRun", ID: checkRunID(body.CheckRun.Node)})
	}
	for _, ref := range refs {
		if !idShapes[ref.Type].MatchString(ref.ID) {
			return nil, fmt.Errorf("%s 이벤트의 ID가 잘못됨: %q", name, ref.ID)
		}
	}
	return refs, nil
}

// Fetch는 객체 하나를 GraphQL로 읽음. node_id로 저장소를 바로 찾는 방법이 REST에는 없음.
func (s *Source) Fetch(ctx context.Context, ref core.Ref) (core.Snapshot, error) {
	shape := idShapes[ref.Type]
	if shape == nil {
		return core.Snapshot{}, fmt.Errorf("%w: %s는 GitHub 수집기의 유형이 아님", core.ErrInvalid, ref.Type)
	}
	parts := shape.FindStringSubmatch(ref.ID)
	if parts == nil {
		return core.Snapshot{}, fmt.Errorf("%w: ID의 모양이 다름: %q", core.ErrInvalid, ref.ID)
	}
	switch ref.Type {
	case "Repo":
		return s.repo(ctx, parts[1])
	case "PullRequest":
		number, err := strconv.Atoi(parts[2])
		if err != nil {
			return core.Snapshot{}, fmt.Errorf("%w: PR 번호: %w", core.ErrInvalid, err)
		}
		return s.pullRequest(ctx, parts[1], number)
	case "Commit":
		return s.commit(ctx, parts[1], parts[2])
	default:
		return s.checkRun(ctx, parts[1])
	}
}

// repository는 모든 객체가 함께 읽는 저장소의 값.
type repository struct{ ID, NameWithOwner, Visibility string }

// snapshot은 저장소에 딸린 객체의 공통 값. 공개 저장소가 아니면 저장소의 표지를 붙임.
func (r repository) snapshot(node string, version time.Time, properties map[string]any, links ...core.LinkSet) (core.Snapshot, error) {
	if r.NameWithOwner == "" { // node_id가 다른 유형을 가리키면 빈 객체가 옴
		return core.Snapshot{}, fmt.Errorf("%w: ID가 가리키는 객체의 유형이 다름", core.ErrInvalid)
	}
	markings := []string{}
	if r.Visibility != "PUBLIC" {
		markings = append(markings, repoID(node))
	}
	return core.Snapshot{System: "github", Version: version, Markings: markings, Properties: properties, Links: links}, nil
}

func (s *Source) repo(ctx context.Context, node string) (core.Snapshot, error) {
	type blob struct {
		OID         string
		Text        string
		IsTruncated bool
	}
	var out struct {
		Node struct {
			repository
			Owner               struct{ Login string }
			IsArchived          bool
			UpdatedAt, PushedAt time.Time
			DefaultBranchRef    *struct{ Name string }
			RepositoryTopics    struct {
				Nodes []struct{ Topic struct{ Name string } }
			}
			Dotgithub, Top, Docs *blob
		}
	}
	err := s.client.graphql(ctx, `query($id:ID!){node(id:$id){...on Repository{
		nameWithOwner visibility owner{login} isArchived updatedAt pushedAt defaultBranchRef{name}
		repositoryTopics(first:100){nodes{topic{name}}}
		dotgithub:object(expression:"HEAD:.github/CODEOWNERS"){...file}
		top:object(expression:"HEAD:CODEOWNERS"){...file}
		docs:object(expression:"HEAD:docs/CODEOWNERS"){...file}
	}}} fragment file on Blob{oid text isTruncated}`, map[string]any{"id": node}, &out)
	if err != nil {
		return core.Snapshot{}, err
	}
	r := out.Node
	topics := []string{}
	for _, topic := range r.RepositoryTopics.Nodes {
		topics = append(topics, topic.Topic.Name)
	}
	slices.Sort(topics)
	properties := map[string]any{
		"full_name": r.NameWithOwner, "default_branch": nil, "visibility": strings.ToLower(r.Visibility),
		"archived": r.IsArchived, "topics": topics, "codeowners_sha": nil,
	}
	if r.DefaultBranchRef != nil { // 빈 저장소에는 없음
		properties["default_branch"] = r.DefaultBranchRef.Name
	}
	var base, paths []core.LinkEnd
	if file := cmp.Or(r.Dotgithub, r.Top, r.Docs); file != nil { // GitHub이 찾는 순서
		if file.IsTruncated {
			return core.Snapshot{}, fmt.Errorf("%w: CODEOWNERS가 커서 끝까지 읽지 못함", core.ErrInvalid)
		}
		properties["codeowners_sha"] = file.OID
		base, paths = owners(file.Text, r.Owner.Login)
	}
	version := r.UpdatedAt
	if r.PushedAt.After(version) {
		version = r.PushedAt
	}
	return r.snapshot(node, version, properties, core.LinkSet{Link: "repo_owned_by", Ends: base}, core.LinkSet{Link: "path_owned_by", Ends: paths})
}

func (s *Source) pullRequest(ctx context.Context, node string, number int) (core.Snapshot, error) {
	type pull struct {
		Title, State, BaseRefName, HeadRefOid string
		IsDraft                               bool
		UpdatedAt                             time.Time
		MergedAt, ClosedAt                    *time.Time
		MergeCommit                           *struct{ Oid string }
		Author                                *actor
		Labels                                struct{ Nodes []struct{ Name string } }
		ClosingIssuesReferences               struct{ Nodes []struct{ ID string } }
		Commits                               struct {
			Nodes    []struct{ Commit struct{ Oid string } }
			PageInfo struct {
				HasNextPage bool
				EndCursor   string
			}
		}
	}
	var repo repository
	var pr pull
	var commits []string
	for after := (*string)(nil); ; {
		var out struct {
			Node struct {
				repository
				PullRequest pull
			}
		}
		err := s.client.graphql(ctx, `query($repo:ID!,$number:Int!,$after:String){node(id:$repo){...on Repository{
			nameWithOwner visibility pullRequest(number:$number){
				title state isDraft updatedAt mergedAt closedAt baseRefName headRefOid mergeCommit{oid}
				author{__typename login} labels(first:100){nodes{name}} closingIssuesReferences(first:100){nodes{id}}
				commits(first:100,after:$after){nodes{commit{oid}} pageInfo{hasNextPage endCursor}}
		}}}}`, map[string]any{"repo": node, "number": number, "after": after}, &out)
		if err != nil {
			return core.Snapshot{}, err
		}
		if after == nil {
			repo, pr = out.Node.repository, out.Node.PullRequest
		}
		page := out.Node.PullRequest.Commits
		for _, commit := range page.Nodes {
			commits = append(commits, commitID(node, commit.Commit.Oid))
		}
		if !page.PageInfo.HasNextPage {
			break
		}
		after = &page.PageInfo.EndCursor
	}
	labels, issues := []string{}, []string{}
	for _, label := range pr.Labels.Nodes {
		labels = append(labels, label.Name)
	}
	slices.Sort(labels)
	for _, issue := range pr.ClosingIssuesReferences.Nodes {
		issues = append(issues, "issue:"+issue.ID)
	}
	properties := map[string]any{
		"number": number, "title": pr.Title, "state": strings.ToLower(pr.State), "draft": pr.IsDraft,
		"author": pr.Author.name(), "base": pr.BaseRefName, "head_sha": pr.HeadRefOid, "merge_sha": nil,
		"merged_at": pr.MergedAt, "closed_at": pr.ClosedAt, "labels": labels,
		"changed_paths_ref": fmt.Sprintf("%s/repos/%s/pulls/%d/files", s.client.api, repo.NameWithOwner, number),
	}
	if pr.MergeCommit != nil {
		properties["merge_sha"] = pr.MergeCommit.Oid
	}
	links, err := s.authored(ctx, pr.Author)
	if err != nil {
		return core.Snapshot{}, err
	}
	links = append(links,
		core.LinkSet{Link: "pr_in", Ends: ends(repoID(node))},
		core.LinkSet{Link: "pr_contains", Ends: ends(commits...)},
		core.LinkSet{Link: "pr_fixes", Ends: ends(issues...)})
	return repo.snapshot(node, pr.UpdatedAt, properties, links...)
}

func (s *Source) commit(ctx context.Context, node, sha string) (core.Snapshot, error) {
	var out struct {
		Node struct {
			repository
			Object *struct {
				Message       string
				CommittedDate time.Time
				Author        struct{ User *actor }
			}
		}
	}
	err := s.client.graphql(ctx, `query($repo:ID!,$sha:GitObjectID!){node(id:$repo){...on Repository{
		nameWithOwner visibility object(oid:$sha){...on Commit{message committedDate author{user{__typename login}}}}
	}}}`, map[string]any{"repo": node, "sha": sha}, &out)
	if err != nil {
		return core.Snapshot{}, err
	}
	commit := out.Node.Object
	if commit == nil { // 없는 커밋은 오류 없이 null로 옴
		return core.Snapshot{}, core.ErrGone
	}
	links, err := s.authored(ctx, commit.Author.User)
	if err != nil {
		return core.Snapshot{}, err
	}
	title, _, _ := strings.Cut(commit.Message, "\n")
	return out.Node.snapshot(node, commit.CommittedDate, map[string]any{
		"sha": sha, "author_login": commit.Author.User.name(), "committed_at": commit.CommittedDate, "message_title": strings.TrimSpace(title),
		"paths_ref": fmt.Sprintf("%s/repos/%s/commits/%s", s.client.api, out.Node.NameWithOwner, sha),
	}, links...)
}

func (s *Source) checkRun(ctx context.Context, node string) (core.Snapshot, error) {
	var out struct {
		Node struct {
			DatabaseID             int64
			Name, Status           string
			Conclusion             *string
			StartedAt, CompletedAt *time.Time
			Repository             repository
			CheckSuite             struct {
				CreatedAt   time.Time
				Commit      struct{ Oid string }
				WorkflowRun *struct {
					RunAttempt int
					File       *struct{ Path string }
				}
			}
		}
	}
	err := s.client.graphql(ctx, `query($id:ID!){node(id:$id){...on CheckRun{
		databaseId name status conclusion startedAt completedAt repository{id nameWithOwner visibility}
		checkSuite{createdAt commit{oid} workflowRun{runAttempt file{path}}}
	}}}`, map[string]any{"id": node}, &out)
	if err != nil {
		return core.Snapshot{}, err
	}
	run := out.Node
	properties := map[string]any{
		"name": run.Name, "head_sha": run.CheckSuite.Commit.Oid, "status": strings.ToLower(run.Status), "conclusion": nil,
		"started_at": run.StartedAt, "completed_at": run.CompletedAt, "attempt": nil, "workflow_ref": nil,
	}
	if run.Conclusion != nil {
		properties["conclusion"] = strings.ToLower(*run.Conclusion)
	}
	if workflow := run.CheckSuite.WorkflowRun; workflow != nil { // GitHub Actions의 체크만
		if properties["attempt"], err = s.attempt(ctx, run.Repository, run.DatabaseID, workflow.RunAttempt); err != nil {
			return core.Snapshot{}, err
		}
		if workflow.File != nil {
			properties["workflow_ref"] = workflow.File.Path
		}
	}
	// 체크에는 바뀐 시각이 없고 다시 시작하면 completedAt이 비므로, 버전을 고정하고 읽은 순서로 새것을 가림
	return run.Repository.snapshot(run.Repository.ID, run.CheckSuite.CreatedAt, properties,
		core.LinkSet{Link: "check_for", Ends: ends(commitID(run.Repository.ID, run.CheckSuite.Commit.Oid))})
}

// attempt는 체크가 돈 시도의 번호. GraphQL에는 워크플로의 마지막 시도만 있어 재실행한 워크플로는 REST에서 읽음.
func (s *Source) attempt(ctx context.Context, repo repository, job int64, last int) (any, error) {
	if last <= 1 {
		return last, nil
	}
	var out struct {
		RunAttempt int `json:"run_attempt"`
	}
	_, err := s.client.call(ctx, resourceREST, http.MethodGet, fmt.Sprintf("%s/repos/%s/actions/jobs/%d", s.client.api, repo.NameWithOwner, job), nil, &out)
	if hasStatus(err, http.StatusNotFound) { // 워크플로 실행만 지워진 체크
		return nil, nil
	}
	return out.RunAttempt, err
}

// actor는 PR이나 커밋을 쓴 계정. 지워진 계정은 nil.
type actor struct {
	Typename string `json:"__typename"`
	Login    string
}

// name은 웹훅과 REST가 쓰는 로그인. GraphQL은 봇의 [bot]을 빼고 줌.
func (a *actor) name() any {
	switch {
	case a == nil:
		return nil
	case a.Typename == "Bot":
		return a.Login + "[bot]"
	}
	return a.Login
}

// authored는 쓴 사람의 링크. 사람을 찾지 못하면 그대로 둠.
// 쓴 사람은 바뀌지 않고, 퇴사해 로그인이 지워진 사람의 링크는 남아 있어야 함.
func (s *Source) authored(ctx context.Context, author *actor) ([]core.LinkSet, error) {
	if author == nil || author.Typename != "User" {
		return nil, nil
	}
	person, err := s.Person(ctx, author.Login)
	if err != nil || person == "" {
		return nil, err
	}
	return []core.LinkSet{{Link: "authored", Incoming: true, Ends: ends(person)}}, nil
}

func ends(ids ...string) []core.LinkEnd {
	list := make([]core.LinkEnd, len(ids))
	for i, id := range ids {
		list[i].ID = id
	}
	return list
}
