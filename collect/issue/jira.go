package issue

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"ontology/collect/core"
)

var (
	jiraID      = regexp.MustCompile(`^[0-9]+$`)
	jiraProject = regexp.MustCompile(`^([A-Z][A-Z0-9_]+)=(?:public|(team:[a-z0-9][a-z0-9._-]*))$`)
)

// jiraFields에 없는 필드는 응답에 오지 않음. 본문(description)은 해시로만 남음.
const jiraFields = "project,summary,status,assignee,reporter,labels,duedate,updated,security,description"

// jiraAPI는 REST v2로 읽음. Cloud와 Data Center에 모두 있고 본문이 글로 옴.
type jiraAPI struct {
	*caller
	base     string
	cloud    bool
	projects map[string][]string // 프로젝트 키마다 이슈에 붙일 표지
}

func newJira(c Config) (*jiraAPI, error) {
	j := &jiraAPI{base: strings.TrimRight(c.JiraURL, "/"), cloud: c.JiraUser != "", projects: map[string][]string{}}
	u, err := url.Parse(j.base)
	if err != nil || u.Host == "" || u.User != nil || u.Scheme != "https" && (u.Scheme != "http" || u.Hostname() != "127.0.0.1") {
		return nil, errors.New("jira 주소가 https 주소가 아님")
	}
	for _, item := range split(c.JiraProjects) {
		m := jiraProject.FindStringSubmatch(item)
		if m == nil {
			return nil, fmt.Errorf("jira 프로젝트 %q가 <키>=team:<slug>나 <키>=public 형식이 아님", item)
		}
		if _, ok := j.projects[m[1]]; ok {
			return nil, fmt.Errorf("jira 프로젝트 %s가 두 번 있음", m[1])
		}
		j.projects[m[1]] = nil
		if m[2] != "" {
			j.projects[m[1]] = []string{m[2]}
		}
	}
	if len(j.projects) == 0 {
		return nil, errors.New("jira 프로젝트 목록이 비어 있음")
	}
	j.caller, err = newCaller(c.JiraTokenFile, func(token string) string {
		if j.cloud {
			return "Basic " + base64.StdEncoding.EncodeToString([]byte(c.JiraUser+":"+token))
		}
		return "Bearer " + token
	})
	if err != nil {
		return nil, fmt.Errorf("jira: %w", err)
	}
	return j, nil
}

// jiraIDs는 이슈, 댓글, 작업 기록 이벤트가 가리키는 이슈.
func jiraIDs(e core.Event) ([]string, error) {
	var body struct{ Issue struct{ ID string } }
	if err := readBody(e, &body); err != nil {
		return nil, err
	}
	if body.Issue.ID == "" {
		return nil, nil
	}
	if !jiraID.MatchString(body.Issue.ID) {
		return nil, fmt.Errorf("%s 이벤트의 issue.id가 숫자가 아님", e.Type)
	}
	return []string{body.Issue.ID}, nil
}

// jiraTime은 시간대에 콜론이 없어 RFC 3339가 아님. 예: 2026-12-24T10:00:00.000+0900
type jiraTime time.Time

func (t *jiraTime) UnmarshalText(text []byte) error {
	at, err := time.Parse("2006-01-02T15:04:05.000-0700", string(text))
	*t = jiraTime(at)
	return err
}

type jiraUser struct {
	AccountID string // Cloud
	Key       string // Data Center
}

func (u jiraUser) account() string {
	if u.AccountID != "" {
		return u.AccountID
	}
	return u.Key
}

type jiraIssue struct {
	ID, Key string
	Fields  struct {
		Project struct{ Key string }
		Summary string
		Status  struct {
			Name           string
			StatusCategory struct{ Key string }
		}
		Assignee    jiraUser // 없으면 null
		Reporter    jiraUser
		Labels      []string
		DueDate     string
		Updated     jiraTime
		Security    *struct{ ID string }
		Description digest
	}
}

// jiraCategories는 상태 범주의 key를 정의의 말로 바꿈. undefined는 빈 값이 됨.
var jiraCategories = map[string]string{"new": "todo", "indeterminate": "in_progress", "done": "done"}

// convert는 수집하지 않는 프로젝트의 이슈와 보안 등급이 걸린 이슈에 errMissing을 돌려줌.
// 보안 등급은 프로젝트 안의 일부만 보게 하는 제한이라 팀 표지로 나타낼 수 없음.
func (j *jiraAPI) convert(raw jiraIssue) (issue, error) {
	f := raw.Fields
	markings, ok := j.projects[f.Project.Key]
	if !ok || f.Security != nil {
		return issue{}, errMissing
	}
	return issue{
		id:       raw.ID,
		key:      raw.Key,
		title:    f.Summary,
		status:   f.Status.Name,
		category: jiraCategories[f.Status.StatusCategory.Key],
		assignee: f.Assignee.account(),
		reporter: f.Reporter.account(),
		labels:   f.Labels,
		due:      f.DueDate,
		updated:  time.Time(f.Updated),
		url:      j.base + "/browse/" + raw.Key,
		body:     f.Description,
		markings: markings,
	}, nil
}

func (j *jiraAPI) fetch(ctx context.Context, id string) (issue, error) {
	var raw jiraIssue
	if err := j.find(ctx, "issue/"+id, url.Values{"fields": {jiraFields}}, &raw); err != nil {
		return issue{}, err
	}
	if raw.ID != id {
		return issue{}, errors.New("jira: 다른 이슈의 응답")
	}
	return j.convert(raw)
}

func (j *jiraAPI) containers() []string {
	var keys []string
	for key := range j.projects {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// list는 첫 쪽에서 프로젝트를 볼 수 있는지 먼저 봄. 볼 수 없는 프로젝트를 검색하면 Jira가 400을 돌려줌.
// Cloud에는 자리 번호로 넘기는 검색이 없고 Data Center에는 토큰으로 넘기는 검색이 없음.
func (j *jiraAPI) list(ctx context.Context, project, after string) ([]issue, string, error) {
	if after == "" {
		if err := j.find(ctx, "project/"+project, nil, &struct{}{}); err != nil {
			return nil, "", err
		}
	}
	params := url.Values{"jql": {`project = "` + project + `" ORDER BY key ASC`}, "fields": {jiraFields}, "maxResults": {"100"}}
	path, start := "search", 0
	switch {
	case j.cloud:
		path = "search/jql"
		if after != "" {
			params.Set("nextPageToken", after)
		}
	case after != "":
		var err error
		if start, err = strconv.Atoi(after); err != nil {
			return nil, "", err
		}
		params.Set("startAt", after)
	}
	var reply struct {
		Issues        []jiraIssue
		NextPageToken string
		Total         int
	}
	if err := j.get(ctx, path, params, &reply); err != nil {
		return nil, "", err
	}
	var page []issue
	for _, raw := range reply.Issues {
		if i, err := j.convert(raw); err == nil { // errMissing이면 재대조의 다음 단계가 저장된 것을 지움
			page = append(page, i)
		}
	}
	if j.cloud {
		if reply.NextPageToken != "" && reply.NextPageToken == after {
			return nil, "", errors.New("jira: 같은 쪽이 되풀이됨")
		}
		return page, reply.NextPageToken, nil
	}
	if next := start + len(reply.Issues); len(reply.Issues) > 0 && next < reply.Total {
		return page, strconv.Itoa(next), nil
	}
	return page, "", nil
}

// find는 하나를 읽고, 404면 자격이 통하는지 확인한 뒤에만 errMissing을 돌려줌.
// Jira는 토큰이 만료돼도 익명 요청으로 보고 404를 돌려줄 수 있음. 그대로 믿으면 모든 이슈가 지워진 것으로 적힘.
func (j *jiraAPI) find(ctx context.Context, path string, params url.Values, reply any) error {
	err := j.get(ctx, path, params, reply)
	var status statusError
	if !errors.As(err, &status) || status != http.StatusNotFound {
		return err
	}
	if err := j.get(ctx, "myself", nil, &struct{}{}); err != nil {
		return fmt.Errorf("404를 받은 뒤의 자격 확인: %w", err)
	}
	return errMissing
}

func (j *jiraAPI) get(ctx context.Context, path string, params url.Values, reply any) error {
	if _, err := j.call(ctx, http.MethodGet, j.base+"/rest/api/2/"+path+"?"+params.Encode(), nil, reply); err != nil {
		return fmt.Errorf("jira: %w", err)
	}
	return nil
}
