package idp

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

var day = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func ptr[T any](v T) *T { return &v }

// 이 id들의 사람. 이름과 도구 ID는 id에서 만듦.
func users(ids ...string) (list []User) {
	for _, id := range ids {
		list = append(list, User{ID: id, DisplayName: "이름-" + id, GitHubLogin: ptr("gh-" + id), SlackUserID: ptr("U-" + id),
			JiraAccountID: ptr("jira-" + id), Active: ptr(true), UpdatedAt: day})
	}
	return list
}

func group(slug string, members ...string) Group {
	return Group{Slug: slug, Name: slug, Members: append([]string{}, members...), UpdatedAt: day}
}

func directory(people []User, groups ...Group) Directory {
	return Directory{apiVersion, people, groups}
}

// ids는 1부터 n까지.
func ids(n int) (list []string) {
	for i := range n {
		list = append(list, fmt.Sprint(i+1))
	}
	return list
}

func example(t *testing.T) Directory {
	t.Helper()
	f, err := os.Open("testdata/groups.json")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	d, err := Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestDecode_Example(t *testing.T) {
	d := example(t)
	if err := d.validate(); err != nil {
		t.Fatal(err)
	}
	r := newRoster(d)
	if len(r.people) != 2 || len(r.teams) != 2 || len(r.members["team:payments"]) != 2 || len(r.members["team:platform"]) != 1 {
		t.Errorf("읽은 사람과 팀 %+v", r)
	}
}

func TestDecode_ErrorHidesValues(t *testing.T) {
	for name, body := range map[string]string{
		"JSON이 아님": `{"users": [{"display_name": 비밀}]}`,
		"다른 형식":    `{"users": [{"active": "비밀"}]}`,
		"시각이 아님":   `{"users": [{"updated_at": "비밀"}]}`,
		"모르는 필드":   `{"users": [{"비밀": 1}]}`,
		"겹친 이름":    `{"users": [], "users": []}`,
		"잘린 파일":    `{"users": [{"display_name": "비밀"`,
		"뒤에 남은 글":  `{} 비밀`,
		"빈 파일":     ``,
	} {
		if _, err := Decode(strings.NewReader(body)); err == nil || strings.Contains(err.Error(), "비밀") || strings.Contains(err.Error(), `\x`) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestValidate(t *testing.T) {
	for want, change := range map[string]func(*Directory){
		"api_version":             func(d *Directory) { d.APIVersion = "idp_groups.v2" },
		"users[0]: id가 비었거나":      func(d *Directory) { d.Users[0].ID = "a@example.com" },
		"users[1]: id가 겹침":        func(d *Directory) { d.Users[1].ID = d.Users[0].ID },
		"users[0]: active":        func(d *Directory) { d.Users[0].Active = nil },
		"users[0]: display_name":  func(d *Directory) { d.Users[0].DisplayName = "" },
		"users[0]: updated_at":    func(d *Directory) { d.Users[0].UpdatedAt = time.Time{} },
		"users[1]: 빈 도구 ID":       func(d *Directory) { d.Users[1].SlackUserID = ptr("") },
		"groups[0]: slug가 비었거나":   func(d *Directory) { d.Groups[0].Slug = "플랫폼" },
		"groups[1]: slug가 겹침":     func(d *Directory) { d.Groups[1].Slug = d.Groups[0].Slug },
		"groups[0]: name":         func(d *Directory) { d.Groups[0].Name = "" },
		"groups[0]: updated_at":   func(d *Directory) { d.Groups[0].UpdatedAt = time.Time{} },
		"groups[0]: members":      func(d *Directory) { d.Groups[0].Members = nil },
		"groups[0]: users에 없는":    func(d *Directory) { d.Groups[0].Members = []string{"9"} },
		"groups[0]: parent가 다른 ":  func(d *Directory) { d.Groups[0].Parent = ptr("없는-팀") },
		"groups[1]: parent가 다른 그": func(d *Directory) { d.Groups[1].Parent = ptr(d.Groups[1].Slug) },
	} {
		d := directory(users("1", "2"), group("a", "1"), group("b"))
		if err := d.validate(); err != nil {
			t.Fatal(err)
		}
		change(&d)
		if err := d.validate(); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

func TestEmpty(t *testing.T) {
	inactive := users("1")
	inactive[0].Active = ptr(false)
	for want, d := range map[string]Directory{
		"사람이 없음":  directory(nil, group("a")),
		"그룹이 없음":  directory(users("1")),
		"그룹이 없음 ": directory(users("1"), group("a")),
		"사람이 없음 ": directory(inactive, group("a", "1")),
	} {
		if err := newRoster(d).empty(); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), strings.TrimSpace(want)) {
			t.Errorf("%s: %v", want, err)
		}
	}
	if err := newRoster(directory(users("1"), group("a", "1"))).empty(); err != nil {
		t.Error(err)
	}
}

func TestDrops(t *testing.T) {
	all := ids(20)
	before := newRoster(directory(users(all...), group("big", all...), group("pair", "1", "2"), group("solo", "3")))
	for name, c := range map[string]struct {
		next Directory
		want string
	}{
		"그대로":          {directory(users(all...), group("big", all...), group("pair", "1", "2"), group("solo", "3")), ""},
		"10%까지의 퇴사":    {directory(users(all[2:]...), group("big", all[2:]...), group("pair"), group("solo", "3")), ""},
		"10%를 넘은 퇴사":   {directory(users(all[3:]...), group("big", all[3:]...), group("pair"), group("solo")), "활성인 사람 20명 중 3명이 없어짐"},
		"빈 그룹":         {directory(users(all...), group("big", all...), group("pair"), group("solo", "3")), "team:pair의 재직 중인 구성원 2명 중 2명이 빠짐"},
		"한 명뿐이던 그룹이 빔": {directory(users(all...), group("big", all...), group("pair", "1", "2"), group("solo")), "team:solo의 재직 중인 구성원 1명 중 1명이 빠짐"},
		"없어진 그룹":       {directory(users(all...), group("big", all...), group("solo", "3")), "team:pair의 재직 중인 구성원 2명 중 2명이 빠짐"},
		"절반이 빠짐":       {directory(users(all...), group("big", all[10:]...), group("pair", "1"), group("solo", "3")), ""},
		"절반 넘게 빠짐":     {directory(users(all...), group("big", all[11:]...), group("pair", "1", "2"), group("solo", "3")), "team:big의 재직 중인 구성원 20명 중 11명이 빠짐"},
		"한 명의 교체":      {directory(users(all...), group("big", all...), group("pair", "1", "2"), group("solo", "4")), ""},
	} {
		if got := strings.Join(before.drops(newRoster(c.next)), ", "); got != c.want {
			t.Errorf("%s: %q, 기대값 %q", name, got, c.want)
		}
	}
	// 작은 조직의 한 명은 비율과 관계없이 받아들임
	small := newRoster(directory(users("1", "2"), group("a", "1", "2")))
	if got := small.drops(newRoster(directory(users("1"), group("a", "1")))); len(got) > 0 {
		t.Errorf("두 명 중 한 명의 퇴사: %v", got)
	}
}
