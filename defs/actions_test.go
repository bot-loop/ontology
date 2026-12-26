package defs

import (
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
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
	"open_pr":                {"a1650f9d1a11a2b2", "medium", "guard", 1, []string{"member"}, "target_owner", ""},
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

// actionDocRows는 action-types.md의 「<heading>」 절에 있는 두 칸 표를 첫 칸으로 찾게 함.
func actionDocRows(t *testing.T, heading string) map[string]string {
	t.Helper()
	data, err := os.ReadFile("../docs/design/action-types.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(data), "\n"+heading+"\n")
	if !ok {
		t.Fatalf("문서에 %q 절이 없음", heading)
	}
	section, _, _ = strings.Cut(section, "\n##")
	rows := map[string]string{}
	for line := range strings.Lines(section) {
		if cells := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|"); len(cells) == 2 {
			rows[strings.TrimSpace(cells[0])] = strings.TrimSpace(cells[1])
		}
	}
	return rows
}

func createIssueEvidence(t *testing.T, a Action) []string {
	t.Helper()
	i := slices.IndexFunc(a.Parameters, func(p Parameter) bool { return p.Name == "evidence" })
	if i < 0 {
		t.Fatalf("파라미터 evidence가 없음: %+v", a.Parameters)
	}
	return a.Parameters[i].ObjectTypes
}

func TestActionsCreateIssueMatchesDoc(t *testing.T) {
	actions, err := loadRepoActions(t, domainFS())
	if err != nil {
		t.Fatal(err)
	}
	create := actions["create_issue"]
	rows := actionDocRows(t, "### `create_issue` 이슈 생성")

	m := regexp.MustCompile("`evidence`\\(object_ref ([A-Za-z·]+)\\)").FindStringSubmatch(rows["파라미터"])
	if m == nil {
		t.Fatalf("문서의 파라미터 칸에 evidence가 없음: %q", rows["파라미터"])
	}
	if got, want := createIssueEvidence(t, create), strings.Split(m[1], "·"); !slices.Equal(got, want) {
		t.Errorf("evidence 유형 %v, 문서 %v", got, want)
	}

	// 괄호 안은 제안하는 경우의 설명임.
	want := strings.Split(parens.ReplaceAllString(rows["제안"], ""), ", ")
	if got := append(slices.Clone(create.Proposers.Bots), "사람 누구나"); !slices.Equal(got, want) {
		t.Errorf("제안자 %v, 문서 %v", got, want)
	}
	if got := create.Proposers.Roles; !slices.Equal(got, []string{"member"}) {
		t.Errorf("제안하는 역할 %v, 원함 [member]", got)
	}
}

// 문서가 제목 상한을 글자 수로 적으면 정의가 받는 입력과 달라짐.
func TestActionsTitleLimitMatchesDoc(t *testing.T) {
	actions, err := loadRepoActions(t, domainFS())
	if err != nil {
		t.Fatal(err)
	}
	for action, section := range map[string]string{"create_issue": "### `create_issue` 이슈 생성", "open_pr": "### `open_pr` PR 열기"} {
		params := actions[action].Parameters
		i := slices.IndexFunc(params, func(p Parameter) bool { return p.Name == "title" })
		if i < 0 {
			t.Fatalf("%s에 파라미터 title이 없음", action)
		}
		want := fmt.Sprintf("`title`(string %d바이트)", params[i].MaxBytes)
		if row := actionDocRows(t, section)["파라미터"]; !strings.Contains(row, want) {
			t.Errorf("%s: 문서의 파라미터 칸에 %q가 없음: %q", action, want, row)
		}
	}
}

// 화면 QA 초안은 사람만 제안함. BotRun은 실패한 TC도 execution_status가 success라 근거로 받지 않음.
func TestActionsCreateIssueUIQAByHuman(t *testing.T) {
	actions, err := loadRepoActions(t, domainFS())
	if err != nil {
		t.Fatal(err)
	}
	create := actions["create_issue"]
	evidence := createIssueEvidence(t, create)

	rows := actionDocRows(t, "#### 화면 QA 실패의 제안")
	for key, want := range map[string]string{
		"제안하는 봇":      "`ui-qa`를 `proposers.bots`에 넣지 않음",
		"실패를 가리키는 유형": "`BotRun`. 지금은 `evidence`에 넣지 않음",
	} {
		if rows[key] != want {
			t.Errorf("문서의 %q = %q, 원함 %q", key, rows[key], want)
		}
	}
	if slices.Contains(create.Proposers.Bots, "ui-qa") {
		t.Errorf("ui-qa가 제안자 봇에 있음: %v", create.Proposers.Bots)
	}
	if slices.Contains(evidence, "BotRun") {
		t.Errorf("BotRun이 evidence에 있음: %v", evidence)
	}

	// 사람이 넣을 수 있다고 적은 유형은 정의가 받아야 함.
	byHuman := codes(rows["사람이 넣는 근거"])
	if !slices.Equal(byHuman, []string{"Endpoint", "Thread"}) {
		t.Errorf("문서의 사람이 넣는 근거 = %v", byHuman)
	}
	for _, typ := range byHuman {
		if !slices.Contains(evidence, typ) {
			t.Errorf("%s가 evidence에 없음: %v", typ, evidence)
		}
	}
}

// 파라미터 이름과 상한, 설정 이름은 bot-guard의 open_pr 핸들러와 설정이 그대로 읽음.
func TestActionsOpenPRMatchesHandler(t *testing.T) {
	actions, err := loadRepoActions(t, domainFS())
	if err != nil {
		t.Fatal(err)
	}
	open := actions["open_pr"]
	if want := (Target{Param: "repo", ObjectType: "PullRequest", Creates: true}); open.Target != want {
		t.Errorf("대상 %+v, 원함 %+v", open.Target, want)
	}
	var params []string
	for _, p := range open.Parameters {
		params = append(params, fmt.Sprintf("%s %s %d %t", p.Name, p.Type, p.MaxBytes, p.Required))
	}
	if want := []string{
		"repo string 200 true", "base string 200 true", "title string 480 true",
		"body attachment 65536 true", "changes attachment 262144 true",
	}; !slices.Equal(params, want) {
		t.Errorf("파라미터 %q, 원함 %q", params, want)
	}
	if want := []Check{{
		ID:      "repo_allowed",
		Rule:    Rule{Name: "in_config", Args: map[string]any{"param": "repo", "config": "config.pr_repos"}},
		Stages:  []string{"propose", "sign", "execute"},
		Message: "PR을 열 수 있는 저장소가 아님",
	}}; !reflect.DeepEqual(open.Validation, want) {
		t.Errorf("검증 %+v, 원함 %+v", open.Validation, want)
	}
	if open.Effect.Handler != "open_pr" {
		t.Errorf("핸들러 %q, 원함 open_pr", open.Effect.Handler)
	}
	// none이면 승인한 뒤 기준 브랜치가 움직여도 핸들러가 비교할 값이 없음.
	if open.Submission.BindSHA != "repo_head" {
		t.Errorf("bind_sha %q, 원함 repo_head", open.Submission.BindSHA)
	}
	// PR을 제안하는 봇이 없어 사람만 제안함.
	if want := (Proposers{Roles: []string{"member"}}); !reflect.DeepEqual(open.Proposers, want) {
		t.Errorf("제안자 %+v, 원함 %+v", open.Proposers, want)
	}
	if got := actionDocRows(t, "### `open_pr` PR 열기")["제안"]; got != "사람 누구나" {
		t.Errorf("문서의 제안 = %q, 원함 사람 누구나", got)
	}
}
