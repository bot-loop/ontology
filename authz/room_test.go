package authz

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"testing"

	"ontology/defs"
)

// fakeRoom은 사용자마다 정해진 사람과 근거마다 정해진 표지를 돌려줌. DB처럼 모르는 사용자는 빼고, 표지를 통과하지 못한 근거도 뺌.
type fakeRoom struct {
	people               map[string]roomPerson
	evidence             map[string][]string
	failPeople, failSeen error
	short                bool // 오류와 함께 읽은 데까지 돌려줌
}

func (f fakeRoom) slackPeople(_ context.Context, users []string) ([]roomPerson, error) {
	if f.failPeople != nil && !f.short {
		return nil, f.failPeople
	}
	var known []roomPerson
	for _, user := range slices.Sorted(maps.Keys(f.people)) { // 겹친 사용자도 한 번만
		if slices.Contains(users, user) {
			known = append(known, f.people[user])
		}
	}
	return known, f.failPeople
}

func (f fakeRoom) seenBy(_ context.Context, person string, evidence []string) (map[string][]string, error) {
	if f.failSeen != nil && !f.short {
		return nil, f.failSeen
	}
	seen := map[string][]string{}
	for _, p := range f.people {
		for _, id := range evidence {
			markings, ok := f.evidence[id]
			if ok && p.id == person && !slices.ContainsFunc(markings, func(m string) bool { return !slices.Contains(p.markings, m) }) {
				seen[id] = markings
			}
		}
	}
	return seen, f.failSeen
}

func TestRoom_AllCanRead(t *testing.T) {
	person := func(id string, markings ...string) roomPerson { return roomPerson{id, Subject{markings: markings}} }
	db := fakeRoom{
		people: map[string]roomPerson{
			"U1": person("person:1", "repo:a", "repo:b", "security"),
			"U2": person("person:2", "repo:a"),
			"U3": person("person:3"),
		},
		evidence: map[string][]string{"doc:open": {}, "pr:a#1": {"repo:a"}, "pr:b#1": {"repo:b"}, "finding:1": {"repo:a", "security"}},
	}
	broken := errors.New("DB에 닿지 못함")
	const u1, u2, u3 = "slack:T1/U1", "slack:T1/U2", "slack:T1/U3"
	for name, c := range map[string]struct {
		members, evidence    []string
		failPeople, failSeen error
		want                 bool
		err                  error
	}{
		"모두 볼 수 있음":        {members: []string{u1, u2}, evidence: []string{"doc:open", "pr:a#1"}, want: true},
		"공개 근거":            {members: []string{u1, u2, u3}, evidence: []string{"doc:open"}, want: true},
		"겹친 구성원과 근거":       {members: []string{u1, u2, u1}, evidence: []string{"pr:a#1", "pr:a#1"}, want: true},
		"혼자 있는 방":          {members: []string{u1}, evidence: []string{"finding:1"}, want: true},
		"뒤의 구성원이 못 봄":      {members: []string{u1, u2}, evidence: []string{"pr:b#1"}},
		"앞의 구성원이 못 봄":      {members: []string{u3, u1, u2}, evidence: []string{"pr:a#1"}},
		"표지 둘 가운데 하나만 통과":  {members: []string{u1, u2}, evidence: []string{"finding:1"}},
		"근거 하나만 못 봄":       {members: []string{u1, u2}, evidence: []string{"doc:open", "pr:a#1", "pr:b#1"}},
		"없는 근거":            {members: []string{u1, u2}, evidence: []string{"doc:open", "doc:none"}},
		"외부에서 초대한 구성원":     {members: []string{u1, u2, "slack:T1/UGUEST"}, evidence: []string{"doc:open"}},
		"다른 워크스페이스의 같은 ID": {members: []string{u1, "slack:T2/U2"}, evidence: []string{"doc:open"}},
		"Slack이 아닌 계정":     {members: []string{u1, "github:u2"}, evidence: []string{"doc:open"}},
		"모두 모르는 구성원":       {members: []string{"slack:T1/UGUEST"}, evidence: []string{"doc:open"}},
		"빈 구성원":            {members: []string{}, evidence: []string{"doc:open"}},
		"빈 근거":             {members: []string{u1}, evidence: []string{}},
		"구성원 조회 실패":        {members: []string{u1, u2}, evidence: []string{"doc:open"}, failPeople: broken, err: broken},
		"근거 조회 실패":         {members: []string{u1, u2}, evidence: []string{"doc:open"}, failSeen: broken, err: broken},
		"행 보안이 없는 접속":      {members: []string{u1, u2}, evidence: []string{"doc:open"}, failSeen: ErrUnprotected, err: ErrUnprotected},
		"읽는 사이에 퇴사한 첫 구성원": {members: []string{u1, u2}, evidence: []string{"doc:open"}, failSeen: ErrUnknownSubject},
	} {
		t.Run(name, func(t *testing.T) {
			for _, short := range []bool{false, true} {
				db := db
				db.failPeople, db.failSeen, db.short = c.failPeople, c.failSeen, short
				got, err := Room{db, "slack:T1/"}.AllCanRead(t.Context(), c.members, c.evidence)
				if got != c.want || !errors.Is(err, c.err) {
					t.Errorf("%t, 기대값 %t, 오류 %v, 기대값 %v", got, c.want, err, c.err)
				}
			}
		})
	}
}

// TestRoom_EvidenceTypes는 새 객체 유형을 근거로 받는 목록에서 빠뜨리지 않게 함.
func TestRoom_EvidenceTypes(t *testing.T) {
	schema, err := os.ReadFile("../schema/ontology.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := defs.NewValidator(schema)
	if err != nil {
		t.Fatal(err)
	}
	set, err := v.LoadSet(os.DirFS(".."))
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for name, object := range set.Objects {
		kinds = append(kinds, object.IDPrefix)
		if got, want := evidenceTable(object.IDPrefix), "obj_"+defs.TableName(name); got != want {
			t.Errorf("%s의 표 %q, 기대값 %q", object.IDPrefix, got, want)
		}
	}
	slices.Sort(kinds)
	if got := slices.Sorted(slices.Values(evidenceTypes)); !slices.Equal(got, kinds) {
		t.Errorf("근거의 유형\n얻음 %q\n원함 %q", got, kinds)
	}
}
