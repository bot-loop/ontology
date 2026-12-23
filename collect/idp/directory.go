// Package idp는 IdP의 사람과 그룹을 Person, Team, member_of로 맞추고 퇴사자를 가명 처리함.
// 규칙은 docs/design/collector-idp.md에 있음.
package idp

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"time"
)

const apiVersion = "idp_groups.v1"

// Directory는 한 번에 읽은 사람과 그룹 전체.
type Directory struct {
	APIVersion string  `json:"api_version"`
	Users      []User  `json:"users"`
	Groups     []Group `json:"groups"`
}

// User는 IdP의 계정 하나. 도구 ID가 없으면 nil.
type User struct {
	ID            string    `json:"id"`
	DisplayName   string    `json:"display_name"`
	GitHubLogin   *string   `json:"github_login"`
	SlackUserID   *string   `json:"slack_user_id"`
	JiraAccountID *string   `json:"jira_account_id"`
	Active        *bool     `json:"active"` // 빠뜨린 것을 퇴사로 읽지 않게 포인터로 둠
	UpdatedAt     time.Time `json:"updated_at"`
}

// Group은 IdP 그룹 하나. Parent는 다른 그룹의 slug, Members는 User.ID.
type Group struct {
	Slug              string    `json:"slug"`
	Name              string    `json:"name"`
	Parent            *string   `json:"parent"`
	OncallScheduleRef *string   `json:"oncall_schedule_ref"`
	ChannelID         *string   `json:"channel_id"`
	Members           []string  `json:"members"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// Decode는 그룹 파일을 읽음. 내용은 Sync가 검사함.
func Decode(r io.Reader) (Directory, error) {
	var d Directory
	err := json.UnmarshalRead(r, &d, json.RejectUnknownMembers(true))
	var syntax *jsontext.SyntacticError
	var semantic *json.SemanticError
	switch { // 원래 문구에는 파일의 이름이나 ID가 들어갈 수 있어 자리만 옮김
	case errors.As(err, &syntax):
		return Directory{}, fmt.Errorf("그룹 파일의 %d바이트 뒤가 JSON이 아니거나 이름이 겹침", syntax.ByteOffset)
	case errors.As(err, &semantic):
		return Directory{}, fmt.Errorf("그룹 파일의 %d바이트 뒤에 모르는 필드나 다른 형식의 값이 있음", semantic.ByteOffset)
	}
	return d, err
}

// 가명 처리 뒤에도 남는 키라서 이메일 주소와 사람 이름의 글자를 받지 않음
var (
	userID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]*$`)
	slug   = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]*$`)
)

// validate는 그대로 쓰면 사람이나 소속을 잘못 바꾸는 내용을 거부함.
func (d Directory) validate() error {
	if d.APIVersion != apiVersion {
		return fmt.Errorf("api_version이 %s가 아님", apiVersion)
	}
	users := map[string]bool{}
	for i, u := range d.Users {
		switch {
		case !userID.MatchString(u.ID):
			return fmt.Errorf("users[%d]: id가 비었거나 쓸 수 없는 글자가 있음", i)
		case users[u.ID]:
			return fmt.Errorf("users[%d]: id가 겹침", i)
		case u.Active == nil:
			return fmt.Errorf("users[%d]: active가 없음", i)
		case *u.Active && u.DisplayName == "":
			return fmt.Errorf("users[%d]: display_name이 없음", i)
		case u.UpdatedAt.IsZero():
			return fmt.Errorf("users[%d]: updated_at이 없음", i)
		case blank(u.GitHubLogin, u.SlackUserID, u.JiraAccountID):
			return fmt.Errorf("users[%d]: 빈 도구 ID가 있음. 없으면 null로 둠", i)
		}
		users[u.ID] = true
	}
	groups := map[string]bool{}
	for i, g := range d.Groups {
		switch {
		case !slug.MatchString(g.Slug):
			return fmt.Errorf("groups[%d]: slug가 비었거나 쓸 수 없는 글자가 있음", i)
		case groups[g.Slug]:
			return fmt.Errorf("groups[%d]: slug가 겹침", i)
		case g.Name == "":
			return fmt.Errorf("groups[%d]: name이 없음", i)
		case g.UpdatedAt.IsZero():
			return fmt.Errorf("groups[%d]: updated_at이 없음", i)
		case g.Members == nil:
			return fmt.Errorf("groups[%d]: members가 없음", i)
		}
		groups[g.Slug] = true
		for _, id := range g.Members {
			if !users[id] {
				return fmt.Errorf("groups[%d]: users에 없는 구성원이 있음", i)
			}
		}
	}
	for i, g := range d.Groups {
		if g.Parent != nil && (!groups[*g.Parent] || *g.Parent == g.Slug) {
			return fmt.Errorf("groups[%d]: parent가 다른 그룹이 아님", i)
		}
	}
	return nil
}

// blank는 빈 문자열이 있는지 봄. 그대로 저장하면 도구 ID가 없는 사람끼리 같은 ID로 찾아짐.
func blank(ids ...*string) bool {
	return slices.ContainsFunc(ids, func(id *string) bool { return id != nil && *id == "" })
}
