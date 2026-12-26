package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestJudge(t *testing.T) {
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	end, past := now.Add(time.Hour), now.Add(-time.Minute)
	entry := func(cidr string, expires time.Time) *Block { return &Block{"p", cidr, expires} }
	for name, c := range map[string]struct {
		expires time.Time
		removed *time.Time
		entry   *Block
		reason  string
		aligned time.Time  // 고친 만료 시각. 비면 그대로
		cleaned *time.Time // 대조 뒤의 해제 시각
	}{
		"같음":              {end, nil, entry("a", end), "", time.Time{}, nil},
		"실행이 늦은 만큼 이른 만료": {end, nil, entry("a", end.Add(-lateBy)), "", end.Add(-lateBy), nil},
		"목록에 없음":          {end, nil, nil, "missing", time.Time{}, nil},
		"다른 대역":           {end, nil, entry("b", end), "cidr", time.Time{}, nil},
		"더 긴 차단":          {end, nil, entry("a", end.Add(time.Second)), "expires_at", time.Time{}, nil},
		"더 짧은 차단":         {end, nil, entry("a", end.Add(-lateBy-time.Second)), "expires_at", time.Time{}, nil},
		"만료 뒤 목록에서 사라짐":   {past, nil, nil, "", time.Time{}, &now},
		"만료 시각이 됨":        {now, nil, nil, "", time.Time{}, &now},
		"만료 뒤에도 목록에 남음":   {past, nil, entry("a", past), "not_removed", time.Time{}, nil},
		"해제함":             {end, &past, nil, "", time.Time{}, &past},
		"해제했는데 목록에 남음":    {end, &past, entry("a", end), "not_removed", time.Time{}, &past},
	} {
		got, reason := judge(blockRow{CIDR: "a", ExpiresAt: c.expires, RemovedAt: c.removed}, c.entry, now)
		want := c.expires
		if !c.aligned.IsZero() {
			want = c.aligned
		}
		same := got.RemovedAt == c.cleaned || got.RemovedAt != nil && c.cleaned != nil && got.RemovedAt.Equal(*c.cleaned)
		if reason != c.reason || *got.ReadbackOK != (reason == "") || !got.ExpiresAt.Equal(want) || !same {
			t.Errorf("%s: %+v, 이유 %q, 표시 %t", name, got, reason, *got.ReadbackOK)
		}
	}
}

// 승인의 유효 시간을 늘리면 정상 차단이 다른 것으로 표시됨.
func TestLateBy_CoversApprovalValidity(t *testing.T) {
	actions, err := validator(t, "action_type.v1.json").LoadActions(os.DirFS("../.."), definitions(t))
	if err != nil {
		t.Fatal(err)
	}
	validity := actions["block_ip"].Submission.ExpiresIn
	if validity == 0 || time.Duration(validity)*time.Second >= lateBy {
		t.Errorf("block_ip의 expires_in %d초, lateBy %s", validity, lateBy)
	}
}

// 액션이 정의의 규칙대로 만든 IpBlock을 대조가 다른 ID로 찾으면 살아 있는 차단이 모두 missing이 됨.
func TestBlockID_MatchesDefinition(t *testing.T) {
	const proposal = "<proposal_id>"
	o, got := definitions(t).Objects["IpBlock"], blockID(proposal)
	if want := o.IDPrefix + ":" + proposal; got != want {
		t.Errorf("대조가 찾는 ID %q, id_prefix로 만든 ID %q", got, want)
	}
	if _, rule, _ := strings.Cut(o.Description, "ID는 "); rule != got {
		t.Errorf("대조가 찾는 ID %q, 정의에 적힌 규칙 %q", got, rule)
	}
}

func TestBlocklist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "list.json")
	list := Blocklist{Gateway: "edge-1", Path: path}
	if _, err := list.Blocks(t.Context()); err == nil {
		t.Error("없는 파일을 빈 목록으로 읽음")
	}
	for content, want := range map[string]int{
		`{"version":1,"entries":[]}`: 0,
		`{"version":1,"entries":[{"cidr":"198.51.100.7/32","expires_at":1800003600,"proposal_id":"prop-0001"}]}`: 1,
		``:                                      -1,
		`{"version":1}`:                         -1,
		`{"version":1,"entries":null}`:          -1,
		`{"version":2,"entries":[]}`:            -1,
		`{"version":1,"entries":[]}{}`:          -1,
		`{"version":1,"entries":[],"next":"2"}`: -1,
		`{"version":1,"entries":[{"cidr":"198.51.100.7/32","expires_at":1800003600`:                                                                         -1,
		`{"version":1,"entries":[{"cidr":"198.51.100.7/24","expires_at":1800003600,"proposal_id":"prop-0001"}]}`:                                            -1,
		`{"version":1,"entries":[{"cidr":"198.51.100.7/32","expires_at":0,"proposal_id":"prop-0001"}]}`:                                                     -1,
		`{"version":1,"entries":[{"cidr":"198.51.100.7/32","expires_at":1800003600}]}`:                                                                      -1,
		`{"version":1,"entries":[{"cidr":"198.51.100.7/32","expires_at":1,"proposal_id":"p"},{"cidr":"198.51.100.8/32","expires_at":1,"proposal_id":"p"}]}`: -1,
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := list.Blocks(t.Context())
		if (err != nil) != (want < 0) || err == nil && len(got) != want {
			t.Errorf("%s: %v, %v", content, got, err)
		}
	}
}
