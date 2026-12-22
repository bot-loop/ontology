package defs

import (
	"io/fs"
	"reflect"
	"slices"
	"testing"
	"testing/fstest"
)

// 저장소 actions/의 운영 정의를 검사함. action_test.go의 기준 파일은 운영 정의가 아님.

type firstAction struct {
	version       string
	risk          string
	executor      string
	approvals     int
	approverRoles []string
	roleScope     string
	revert        string // 없으면 빈 글자
}

// 정의 파일을 고치면 version도 함께 고침. 이미 나간 제안과 실행기 허용 목록이 이 값을 가리킴.
var firstActions = map[string]firstAction{
	"block_ip":               {"ab81c8a3d1eec975", "high", "guard", 2, []string{"security-approver"}, "global", "unblock_ip"},
	"unblock_ip":             {"a85fe978a9feedc4", "medium", "guard", 1, []string{"security-approver"}, "global", ""},
	"post_review_comment":    {"a664643c393e7804", "low", "publisher", 0, []string{}, "global", "dismiss_review_comment"},
	"dismiss_review_comment": {"e2dcb7b972a77f8c", "low", "guard", 1, []string{"member"}, "target_owner", ""},
	"create_issue":           {"6aa4853a8d67f1db", "medium", "guard", 1, []string{"member"}, "target_owner", "close_issue"},
	"close_issue":            {"4f39ec8b744ccb03", "medium", "guard", 1, []string{"member"}, "target_owner", ""},
	"promote_deploy":         {"8656ea2b88206f7f", "high", "guard", 2, []string{"release-approver"}, "target_owner", "rollback_deploy"},
	"rollback_deploy":        {"253a0d6b2ac8e359", "medium", "guard", 1, []string{"release-approver"}, "target_owner", ""},
	"mute_alert":             {"d0fba6d3dcb440c4", "medium", "guard", 1, []string{"oncall"}, "target_owner", "unmute_alert"},
	"unmute_alert":           {"096bbde2c5bc3eec", "medium", "guard", 1, []string{"oncall"}, "target_owner", ""},
}

// repoActions는 저장소의 actions/를 고칠 수 있는 사본으로 읽음.
func repoActions(t *testing.T) fstest.MapFS {
	t.Helper()
	files := fstest.MapFS{}
	entries, err := fs.ReadDir(domainFS(), actionsDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		file := actionsDir + "/" + e.Name()
		data, err := fs.ReadFile(domainFS(), file)
		if err != nil {
			t.Fatal(err)
		}
		files[file] = &fstest.MapFile{Data: data}
	}
	return files
}

func loadRepoActions(t *testing.T, fsys fs.FS) (map[string]Action, error) {
	t.Helper()
	set, err := newValidator(t).LoadSet(domainFS())
	if err != nil {
		t.Fatal(err)
	}
	return newActionValidator(t).LoadActions(fsys, set)
}

func TestActionsFirstSet(t *testing.T) {
	actions, err := loadRepoActions(t, domainFS())
	if err != nil {
		t.Fatal(err)
	}
	if len(actions) != len(firstActions) {
		t.Errorf("정의 %d개, 원함 %d개", len(actions), len(firstActions))
	}
	for id, want := range firstActions {
		a, ok := actions[id]
		if !ok {
			t.Errorf("%s가 없음", id)
			continue
		}
		s := a.Submission
		if a.Risk != want.risk || a.Executor != want.executor || s.Approvals != want.approvals ||
			!slices.Equal(s.ApproverRoles, want.approverRoles) || s.RoleScope != want.roleScope {
			t.Errorf("%s: risk %s, executor %s, 승인 %d %v %s, 원함 %+v",
				id, a.Risk, a.Executor, s.Approvals, s.ApproverRoles, s.RoleScope, want)
		}
		if a.Revert.Action != want.revert {
			t.Errorf("%s: 되돌리기 %q, 원함 %q", id, a.Revert.Action, want.revert)
		}
	}
}

func TestActionsVersionsPinned(t *testing.T) {
	actions, err := loadRepoActions(t, domainFS())
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range firstActions {
		if got := actions[id].Version; got != want.version {
			t.Errorf("%s: 버전 %s, 원함 %s", id, got, want.version)
		}
	}
	// 뜻이 같아도 바이트가 바뀌면 버전이 바뀜.
	files := repoActions(t)
	files["actions/block_ip.yaml"].Data = append(files["actions/block_ip.yaml"].Data, "# 주석\n"...)
	changed, err := loadRepoActions(t, files)
	if err != nil {
		t.Fatal(err)
	}
	if got := changed["block_ip"].Version; got == firstActions["block_ip"].version {
		t.Errorf("파일을 고쳐도 버전이 %s임", got)
	}
}

func TestActionsRevertMustExist(t *testing.T) {
	for id, want := range firstActions {
		if want.revert == "" {
			continue
		}
		t.Run(id, func(t *testing.T) {
			files := repoActions(t)
			file := actionFile(want.revert)
			if _, ok := files[file]; !ok {
				t.Fatalf("%s가 없음", file)
			}
			delete(files, file)
			actions, err := loadRepoActions(t, files)
			problems, _ := err.(Problems)
			if got := where(problems); actions != nil || !slices.Equal(got, []string{actionFile(id) + "#/revert/action: unknown_action"}) {
				t.Errorf("오류 %q(%v)", got, err)
			}
		})
	}
}

// 승인 팀은 pr로 정하고 철회할 리뷰는 review_id로 정함. 소속 확인이 빠지면 다른 저장소의 리뷰를 철회할 수 있음.
func TestActionsDismissChecksReviewOfPR(t *testing.T) {
	actions, err := loadRepoActions(t, domainFS())
	if err != nil {
		t.Fatal(err)
	}
	dismiss := actions["dismiss_review_comment"]
	if want := (Target{Param: "pr", ObjectType: "PullRequest"}); dismiss.Target != want {
		t.Fatalf("대상 %+v, 원함 %+v", dismiss.Target, want)
	}
	want := Check{
		ID:      "review_of_pr",
		Rule:    Rule{Name: "review_of_pr", Args: map[string]any{"review_id": "review_id", "pr": "pr"}},
		Stages:  []string{"propose", "sign"},
		Message: "봇이 그 PR에 올린 리뷰가 아님",
	}
	if !slices.ContainsFunc(dismiss.Validation, func(c Check) bool { return reflect.DeepEqual(c, want) }) {
		t.Errorf("dismiss_review_comment의 검증 %+v에 %+v가 없음", dismiss.Validation, want)
	}
}

// 승인 팀은 alert로 정하고 바뀌는 객체는 mute임. 소속 확인이 빠지면 다른 팀의 음소거를 해제할 수 있음.
func TestActionsUnmuteChecksMuteOfAlert(t *testing.T) {
	actions, err := loadRepoActions(t, domainFS())
	if err != nil {
		t.Fatal(err)
	}
	unmute := actions["unmute_alert"]
	if unmute.Target.Param != "alert" || len(unmute.OntologyEdits) != 1 || unmute.OntologyEdits[0].Update != "mute" {
		t.Fatalf("대상 %+v, 편집 %+v", unmute.Target, unmute.OntologyEdits)
	}
	want := Check{
		ID:      "mute_of_alert",
		Rule:    Rule{Name: "mute_of_alert", Args: map[string]any{"mute": "mute", "alert": "alert"}},
		Stages:  []string{"propose", "sign"},
		Message: "그 알림에 건 음소거가 아님",
	}
	if !slices.ContainsFunc(unmute.Validation, func(c Check) bool { return reflect.DeepEqual(c, want) }) {
		t.Errorf("unmute_alert의 검증 %+v에 %+v가 없음", unmute.Validation, want)
	}
}

// mute_of_alert가 읽는 링크는 mute_alert만 만듦. 다른 액션이 쓰면 소속을 바꿔 확인을 통과할 수 있음.
func TestActionsMuteOfWrittenByMuteAlert(t *testing.T) {
	actions, err := loadRepoActions(t, domainFS())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]Edit{}
	for id, a := range actions {
		for _, e := range a.OntologyEdits {
			if e.Link == "mute_of" {
				got[id] = append(got[id], e)
			}
		}
	}
	want := map[string][]Edit{
		"mute_alert": {{Link: "mute_of", From: Endpoint{Created: "Mute"}, To: Endpoint{Param: "alert"}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("mute_of를 쓰는 편집 %+v, 원함 %+v", got, want)
	}
}

// mute_alert가 만드는 Mute는 계산 열이 아닌 속성이 모두 채워져야 함.
func TestActionsMuteAlertFillsMute(t *testing.T) {
	set, err := newValidator(t).LoadSet(domainFS())
	if err != nil {
		t.Fatal(err)
	}
	actions, err := loadRepoActions(t, domainFS())
	if err != nil {
		t.Fatal(err)
	}
	edits := actions["mute_alert"].OntologyEdits
	if len(edits) == 0 || edits[0].Create != "Mute" {
		t.Fatalf("첫 편집이 Mute 만들기가 아님: %+v", edits)
	}
	values := edits[0].Set
	common := Object{Properties: map[string]Property{}}
	addCommon(&common)
	for name, p := range set.Objects["Mute"].Properties {
		if _, ok := common.Properties[name]; ok || p.Writer != "action" {
			continue
		}
		if _, ok := values[name]; !ok {
			t.Errorf("Mute.%s를 채우지 않음", name)
		}
	}
	if want := (Value{Param: "matchers"}); values["scope"] != want {
		t.Errorf("scope = %+v, 원함 %+v", values["scope"], want)
	}
}
