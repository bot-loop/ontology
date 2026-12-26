// action_type.v1 액션 유형 정의를 읽고 검사함. 계약은 docs/design/tasks/on-action-schema.md에 있음.

package defs

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

const ActionAPIVersion = "action_type.v1"

type Action struct {
	ID            string      `yaml:"id"`
	Version       string      `yaml:"-"` // 파일 바이트의 SHA-256 앞 16자. LoadActions가 채움
	Description   string      `yaml:"description"`
	OwnerTeam     string      `yaml:"owner_team"`
	Risk          string      `yaml:"risk"`
	Executor      string      `yaml:"executor"`
	Target        Target      `yaml:"target"`
	Parameters    []Parameter `yaml:"parameters"` // 파일에 적은 순서
	Proposers     Proposers   `yaml:"proposers"`
	Validation    []Check     `yaml:"validation"`
	Submission    Submission  `yaml:"submission"`
	Effect        Effect      `yaml:"effect"`
	OntologyEdits []Edit      `yaml:"ontology_edits"`
	Revert        Revert      `yaml:"revert"`
	Limits        Limits      `yaml:"limits"`
	Audit         Audit       `yaml:"audit"`
}

type Target struct {
	Param      string `yaml:"param"`
	ObjectType string `yaml:"object_type"`
	Creates    bool   `yaml:"creates"`
}

// 타입이 쓰지 않는 필드는 빈 값임.
type Parameter struct {
	Name         string   `yaml:"name"`
	Type         string   `yaml:"type"`
	Required     bool     `yaml:"required"`
	Description  string   `yaml:"description"`
	MaxBytes     int64    `yaml:"max_bytes"`
	Min          int64    `yaml:"min"`
	Max          int64    `yaml:"max"` // duration이면 초
	Values       []string `yaml:"values"`
	ValuesFrom   string   `yaml:"values_from"`
	ObjectTypes  []string `yaml:"object_types"`
	MaxItems     int64    `yaml:"max_items"`
	MaxItemBytes int64    `yaml:"max_item_bytes"`
}

type Proposers struct {
	Bots  []string `yaml:"bots"`
	Roles []string `yaml:"roles"`
}

type Check struct {
	ID      string   `yaml:"id"` // 거부 코드 validation:<id>
	Rule    Rule     `yaml:"rule"`
	Stages  []string `yaml:"stages"`
	Message string   `yaml:"message"`
}

type Rule struct {
	Name string         `yaml:"name"`
	Args map[string]any `yaml:"args"` // string, int, []any(문자열)
}

// distinct, self_approval, idempotency_key, readback은 값이 하나뿐이라 구조체에 두지 않음.
type Submission struct {
	Approvals     int      `yaml:"approvals"`
	ApproverRoles []string `yaml:"approver_roles"`
	RoleScope     string   `yaml:"role_scope"`
	BindSHA       string   `yaml:"bind_sha"`
	ExpiresIn     int64    `yaml:"expires_in"` // 초
}

type Effect struct {
	Handler string `yaml:"handler"`
}

// Create, Update, Link 중 하나만 채워짐.
type Edit struct {
	Create string           `yaml:"create"`
	Update string           `yaml:"update"`
	Link   string           `yaml:"link"`
	Set    map[string]Value `yaml:"set"`
	From   Endpoint         `yaml:"from"`
	To     Endpoint         `yaml:"to"`
}

type Endpoint struct {
	Param   string `yaml:"param"`
	Created string `yaml:"created"`
}

type Value struct {
	Param    string `yaml:"param"`
	Now      bool   `yaml:"now"`
	NowPlus  string `yaml:"now_plus"`
	Proposal string `yaml:"proposal"`
	Const    any    `yaml:"const"` // string, int, bool
}

type Revert struct {
	Kind   string `yaml:"kind"`
	Action string `yaml:"action"`
}

type Limits struct {
	PerTargetOpenProposals int `yaml:"per_target_open_proposals"`
	PerDay                 int `yaml:"per_day"`
}

type Audit struct {
	SensitiveParams []string `yaml:"sensitive_params"`
	Record          []string `yaml:"record"`
}

const (
	actionsDir     = "actions"
	maxLineBytes   = 512
	maxValueBytes  = 1024
	maxTargetBytes = 1024
)

// auditTypes는 액션이 만들거나 고칠 수 없는 감사 기록 유형임.
var auditTypes = []string{"Proposal", "Approval", "Execution"}

// argCheck는 규칙 함수의 인자 값 하나가 종류에 맞는지 봄.
type argCheck func(params map[string]Parameter, v any) bool

type ruleSpec struct {
	stages []string // 이름순
	args   map[string]argCheck
}

// requiredParam은 v가 이름인 필수 파라미터를 찾음.
func requiredParam(params map[string]Parameter, v any) (Parameter, bool) {
	name, _ := v.(string)
	p, ok := params[name]
	return p, ok && p.Required
}

func paramOf(typ string) argCheck {
	return func(params map[string]Parameter, v any) bool {
		p, ok := requiredParam(params, v)
		return ok && p.Type == typ
	}
}

func refTo(objectType string) argCheck {
	return func(params map[string]Parameter, v any) bool {
		p, ok := requiredParam(params, v)
		return ok && p.Type == "object_ref" && slices.Equal(p.ObjectTypes, []string{objectType})
	}
}

var configRef = regexp.MustCompile(`^config\.[a-z][a-z0-9_]{0,63}$`)

func configArg(_ map[string]Parameter, v any) bool {
	s, ok := v.(string)
	return ok && configRef.MatchString(s)
}

func intIn(lowest, highest int) argCheck {
	return func(_ map[string]Parameter, v any) bool {
		n, ok := v.(int)
		return ok && n >= lowest && n <= highest
	}
}

func wordsOf(words ...string) argCheck {
	return func(_ map[string]Parameter, v any) bool {
		list, ok := v.([]any)
		if !ok || len(list) == 0 {
			return false
		}
		seen := map[string]bool{}
		for _, item := range list {
			s, ok := item.(string)
			if !ok || seen[s] || !slices.Contains(words, s) {
				return false
			}
			seen[s] = true
		}
		return true
	}
}

// signedOnly는 실행기에서도 도는 규칙임. 서명된 값, 첨부 바이트, 설정, 시계만 읽음.
func signedOnly(args map[string]argCheck) ruleSpec {
	return ruleSpec{stages: []string{"execute", "propose", "sign"}, args: args}
}

// readsStore는 객체 저장소나 제안 기록을 읽어 실행기에서는 돌 수 없는 규칙임.
func readsStore(args map[string]argCheck) ruleSpec {
	return ruleSpec{stages: []string{"propose", "sign"}, args: args}
}

var rules = map[string]ruleSpec{
	"cidr_not_in": signedOnly(map[string]argCheck{
		"param": paramOf("cidr"), "ranges": wordsOf("private", "reserved", "loopback", "link_local"),
	}),
	"cidr_prefix_min": signedOnly(map[string]argCheck{"param": paramOf("cidr"), "v4": intIn(1, 32), "v6": intIn(1, 128)}),
	"cidr_disjoint":   signedOnly(map[string]argCheck{"param": paramOf("cidr"), "config": configArg}),
	"in_config":       signedOnly(map[string]argCheck{"param": paramOf("string"), "config": configArg}),
	"attachment_items_max": signedOnly(map[string]argCheck{
		"param": paramOf("attachment"), "max": intIn(1, 1000),
	}),
	"outside_window": signedOnly(map[string]argCheck{"config": configArg}),

	"no_active_overlap": readsStore(map[string]argCheck{"param": paramOf("cidr")}),
	"pr_of_run":         readsStore(map[string]argCheck{"pr": refTo("PullRequest")}),
	"head_sha_current":  readsStore(map[string]argCheck{"pr": refTo("PullRequest"), "sha": paramOf("sha")}),
	"attachment_paths_changed": readsStore(map[string]argCheck{
		"param": paramOf("attachment"), "pr": refTo("PullRequest"),
	}),
	"once_per_run":      readsStore(map[string]argCheck{"pr": refTo("PullRequest")}),
	"no_open_duplicate": readsStore(map[string]argCheck{"param": paramOf("string")}),
	"evidence_not_marked": readsStore(map[string]argCheck{
		"param": paramOf("object_ref"), "markings": wordsOf("security", "data:customer", "pii"),
	}),
	"check_run_passed": readsStore(map[string]argCheck{
		"check_run": refTo("CheckRun"), "digest": paramOf("sha"), "max_age": intIn(1, 604800),
	}),
	"digest_running": readsStore(map[string]argCheck{
		"service": refTo("Service"), "env": paramOf("enum"), "digest": paramOf("sha"),
	}),
	"digest_deployed_before": readsStore(map[string]argCheck{
		"service": refTo("Service"), "env": paramOf("enum"), "digest": paramOf("sha"),
	}),
	"no_open_incident": readsStore(map[string]argCheck{
		"service": refTo("Service"), "severities": wordsOf("sev1", "sev2"),
	}),
	"matchers_single_alert": readsStore(map[string]argCheck{
		"matchers": paramOf("string_list"), "alert": refTo("Alert"),
	}),
	"slo_alert_has_incident": readsStore(map[string]argCheck{"alert": refTo("Alert")}),
	"active_mutes_max":       readsStore(map[string]argCheck{"alert": refTo("Alert"), "max": intIn(1, 1000)}),
	"mute_of_alert":          readsStore(map[string]argCheck{"mute": refTo("Mute"), "alert": refTo("Alert")}),
	"review_of_pr":           readsStore(map[string]argCheck{"review_id": paramOf("string"), "pr": refTo("PullRequest")}),
}

// RuleNames는 등록된 규칙 함수 이름을 이름순으로 돌려줌.
func RuleNames() []string {
	return sortedKeys(rules)
}

// LoadActions는 actions/의 정의를 읽고 set의 유형·링크와 맞춰 봄. 키는 액션 id.
// 정의가 잘못됐으면 nil과 Problems를 돌려줌.
func (v *Validator) LoadActions(fsys fs.FS, set Set) (map[string]Action, error) {
	entries, err := fs.ReadDir(fsys, actionsDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", actionsDir, err)
	}
	l := &loader{v: v, fsys: fsys, set: set}
	if len(entries) == 0 {
		l.add(actionsDir, "", "no_actions", "액션 유형 정의가 없음")
	}
	actions := map[string]Action{}
	for _, e := range entries {
		file := path.Join(actionsDir, e.Name())
		if !e.Type().IsRegular() || path.Ext(e.Name()) != ".yaml" {
			l.add(file, "", "unexpected_file", "*.yaml 일반 파일만 둘 수 있음")
			continue
		}
		data, err := fs.ReadFile(fsys, file)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		doc, ok := l.parse(file, data)
		if !ok || !l.validate(file, doc) {
			continue
		}
		var a Action
		if err := yaml.Unmarshal(data, &a); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		if e.Name() != a.ID+".yaml" {
			l.add(file, "/id", "name_mismatch", fmt.Sprintf("id에 맞는 파일 이름은 %s.yaml임", a.ID))
			continue
		}
		sum := sha256.Sum256(data)
		a.Version = hex.EncodeToString(sum[:8])
		actions[a.ID] = a
	}
	// 깨진 정의 때문에 unknown_action 같은 오류가 덧붙지 않도록 파일이 모두 통과한 뒤에 봄.
	if len(l.problems) == 0 {
		for _, id := range sortedKeys(actions) {
			c := actionChecker{loader: l, file: actionFile(id), a: actions[id], params: map[string]Parameter{}}
			c.parameters()
			c.target()
			c.validation()
			c.edits()
			c.revert(actions)
			c.paramNames("/audit/sensitive_params", c.a.Audit.SensitiveParams)
			c.paramNames("/audit/record", c.a.Audit.Record)
		}
	}
	if len(l.problems) > 0 {
		return nil, sorted(l.problems)
	}
	return actions, nil
}

func actionFile(id string) string {
	return path.Join(actionsDir, id+".yaml")
}

func sorted(ps Problems) Problems {
	slices.SortFunc(ps, func(a, b Problem) int { return strings.Compare(a.String(), b.String()) })
	return ps
}

// actionChecker는 스키마로 볼 수 없는 규칙을 정의 하나에 대해 검사함.
type actionChecker struct {
	*loader
	file   string
	a      Action
	params map[string]Parameter // parameters가 채움
}

func (c *actionChecker) fail(pointer, code, format string, args ...any) {
	c.add(c.file, pointer, code, fmt.Sprintf(format, args...))
}

func (c *actionChecker) maxBytes(pointer, s string, limit int) {
	if len(s) > limit {
		c.fail(pointer, "too_long", "%d바이트 이하여야 하는데 %d바이트임", limit, len(s))
	}
}

// param은 at에 적은 이름의 파라미터를 찾음. 없으면 unknown_parameter를 남김.
func (c *actionChecker) param(at, name string) (Parameter, bool) {
	p, ok := c.params[name]
	if !ok {
		c.fail(at, "unknown_parameter", "없는 파라미터임: %s", name)
	}
	return p, ok
}

func (c *actionChecker) paramNames(at string, names []string) {
	for i, name := range names {
		c.param(fmt.Sprintf("%s/%d", at, i), name)
	}
}

func (c *actionChecker) knownType(at, name string) (Object, bool) {
	o, ok := c.set.Objects[name]
	if !ok {
		c.fail(at, "unknown_type", "없는 객체 유형임: %s", name)
	}
	return o, ok
}

func (c *actionChecker) parameters() {
	c.maxBytes("/description", c.a.Description, maxLineBytes)
	for i, p := range c.a.Parameters {
		at := fmt.Sprintf("/parameters/%d", i)
		if _, ok := c.params[p.Name]; ok {
			c.fail(at+"/name", "duplicate_parameter", "앞에 나온 파라미터 이름임: %s", p.Name)
		} else {
			c.params[p.Name] = p
		}
		c.maxBytes(at+"/description", p.Description, maxLineBytes)
		for j, v := range p.Values {
			c.maxBytes(fmt.Sprintf("%s/values/%d", at, j), v, maxValueBytes)
		}
		for j, name := range p.ObjectTypes {
			c.knownType(fmt.Sprintf("%s/object_types/%d", at, j), name)
		}
		if p.Type == "int" && p.Min > p.Max {
			c.fail(at+"/min", "empty_range", "min %d이 max %d보다 큼", p.Min, p.Max)
		}
	}
}

func (c *actionChecker) target() {
	t := c.a.Target
	_, known := c.knownType("/target/object_type", t.ObjectType)
	p, ok := c.param("/target/param", t.Param)
	if !ok {
		return
	}
	textual := slices.Contains([]string{"enum", "cidr", "sha", "object_ref"}, p.Type) ||
		p.Type == "string" && p.MaxBytes <= maxTargetBytes
	switch {
	case !p.Required || !textual:
		c.fail("/target/param", "target_param",
			"대상 파라미터는 필수이고 %d바이트 이하 string, enum, cidr, sha, object_ref 중 하나여야 함", maxTargetBytes)
	case known && !t.Creates && (p.Type != "object_ref" || !slices.Equal(p.ObjectTypes, []string{t.ObjectType})):
		c.fail("/target/param", "target_param", "이미 있는 객체의 대상 파라미터는 %s 하나만 받는 object_ref여야 함", t.ObjectType)
	}
}

func (c *actionChecker) validation() {
	ids := map[string]bool{}
	for i, check := range c.a.Validation {
		at := fmt.Sprintf("/validation/%d", i)
		if ids[check.ID] {
			c.fail(at+"/id", "duplicate_check", "앞에 나온 검증 id임: %s", check.ID)
		}
		ids[check.ID] = true
		c.maxBytes(at+"/message", check.Message, maxLineBytes)
		spec, ok := rules[check.Rule.Name]
		if !ok {
			c.fail(at+"/rule/name", "unknown_rule", "등록되지 않은 규칙 함수임: %s", check.Rule.Name)
			continue
		}
		for _, name := range sortedKeys(spec.args) {
			if _, ok := check.Rule.Args[name]; !ok {
				c.fail(at+"/rule/args", "rule_args", "%s의 인자 %s가 없음", check.Rule.Name, name)
			}
		}
		for _, name := range sortedKeys(check.Rule.Args) {
			fits, ok := spec.args[name]
			switch {
			case !ok:
				c.fail(at+"/rule/args", "rule_args", "%s는 인자 %s를 받지 않음", check.Rule.Name, name)
			case !fits(c.params, check.Rule.Args[name]):
				c.fail(at+"/rule/args/"+pointerEscape.Replace(name), "rule_arg",
					"%s의 인자 %s에 맞지 않는 값임: %v", check.Rule.Name, name, check.Rule.Args[name])
			}
		}
		if !slices.Equal(slices.Sorted(slices.Values(check.Stages)), spec.stages) {
			c.fail(at+"/stages", "rule_stages", "%s의 단계는 %s임", check.Rule.Name, strings.Join(spec.stages, ", "))
		}
	}
}

func (c *actionChecker) edits() {
	created := map[string]bool{}
	for i, e := range c.a.OntologyEdits {
		at := fmt.Sprintf("/ontology_edits/%d", i)
		switch {
		case e.Create != "":
			c.create(at, e, created)
		case e.Update != "":
			c.update(at, e)
		default:
			c.link(at, e, created)
		}
	}
}

func (c *actionChecker) create(at string, e Edit, created map[string]bool) {
	twice := created[e.Create]
	// 만들 수 없는 유형이어도 기록해 둠. 뒤의 링크에 not_created가 덧붙지 않게 함.
	created[e.Create] = true
	o, ok := c.knownType(at+"/create", e.Create)
	switch {
	case !ok:
		return
	case slices.Contains(auditTypes, e.Create):
		c.fail(at+"/create", "edit_audit", "감사 기록 유형은 만들 수 없음: %s", e.Create)
		return
	case o.Common.Writer != "action":
		c.fail(at+"/create", "edit_writer", "%s의 쓰는 쪽은 %s라서 액션이 만들 수 없음", e.Create, o.Common.Writer)
		return
	case o.Deprecated:
		c.fail(at+"/create", "edit_deprecated", "deprecated 유형은 만들 수 없음: %s", e.Create)
		return
	case twice:
		c.fail(at+"/create", "duplicate_create", "같은 유형을 두 번 만들 수 없음: %s", e.Create)
	}
	c.setProperties(at+"/set", o, e.Set)
}

func (c *actionChecker) update(at string, e Edit) {
	p, ok := c.param(at+"/update", e.Update)
	if !ok {
		return
	}
	if p.Type != "object_ref" || !p.Required || len(p.ObjectTypes) != 1 {
		c.fail(at+"/update", "edit_type", "update는 object_types가 하나인 필수 object_ref 파라미터여야 함: %s", e.Update)
		return
	}
	name := p.ObjectTypes[0]
	o, ok := c.set.Objects[name]
	if !ok {
		return // parameters가 unknown_type을 남김
	}
	if slices.Contains(auditTypes, name) {
		c.fail(at+"/update", "edit_audit", "감사 기록 유형은 고칠 수 없음: %s", name)
		return
	}
	if o.Deprecated {
		c.fail(at+"/update", "edit_deprecated", "deprecated 유형은 고칠 수 없음: %s", name)
		return
	}
	c.setProperties(at+"/set", o, e.Set)
}

// setProperties는 create와 update의 set을 유형의 속성과 맞춰 봄.
func (c *actionChecker) setProperties(at string, o Object, values map[string]Value) {
	common := Object{Properties: map[string]Property{}}
	addCommon(&common)
	for _, name := range sortedKeys(values) {
		at := at + "/" + name
		if _, ok := common.Properties[name]; ok {
			c.fail(at, "edit_common", "공통 속성은 액션이 쓸 수 없음: %s", name)
			continue
		}
		prop, ok := o.Properties[name]
		switch {
		case !ok:
			c.fail(at, "unknown_property", "%s에 없는 속성임: %s", o.Name, name)
		case prop.Writer != "action":
			c.fail(at, "edit_writer", "%s.%s의 쓰는 쪽은 %s라서 액션이 쓸 수 없음", o.Name, name, prop.Writer)
		case prop.Deprecated:
			c.fail(at, "edit_deprecated", "deprecated 속성은 쓸 수 없음: %s.%s", o.Name, name)
		default:
			c.value(at, prop, values[name])
		}
	}
}

func (c *actionChecker) value(at string, prop Property, v Value) {
	var fits bool
	switch {
	case v.Param != "":
		p, ok := c.param(at+"/param", v.Param)
		if !ok {
			return
		}
		fits = paramFits(p, prop)
	case v.Now:
		fits = !prop.List && prop.Type == "timestamp"
	case v.NowPlus != "":
		p, ok := c.param(at+"/now_plus", v.NowPlus)
		if !ok {
			return
		}
		if p.Type != "duration" || !p.Required {
			c.fail(at+"/now_plus", "edit_type", "now_plus는 필수 duration 파라미터여야 함: %s", v.NowPlus)
			return
		}
		fits = !prop.List && prop.Type == "timestamp"
	case v.Proposal != "":
		fits = !prop.List && prop.Type == "string"
	default:
		fits = constFits(v.Const, prop)
	}
	if !fits {
		c.fail(at, "edit_type", "속성 형식 %s(list: %t)에 넣을 수 없는 값임", prop.Type, prop.List)
	}
}

func paramFits(p Parameter, prop Property) bool {
	switch p.Type {
	case "attachment":
		return false
	case "string_list":
		return prop.List && prop.Type == "string"
	case "int", "duration":
		return !prop.List && prop.Type == "int"
	case "enum":
		// values_from은 값을 알 수 없어 string 속성에만 넣음.
		missing := func(v string) bool { return !slices.Contains(prop.Values, v) }
		return !prop.List && (prop.Type == "string" ||
			prop.Type == "enum" && p.ValuesFrom == "" && !slices.ContainsFunc(p.Values, missing))
	}
	return !prop.List && prop.Type == "string"
}

func constFits(v any, prop Property) bool {
	if prop.List {
		return false
	}
	switch v := v.(type) {
	case string:
		return prop.Type == "string" || prop.Type == "enum" && slices.Contains(prop.Values, v)
	case int:
		return prop.Type == "int"
	case bool:
		return prop.Type == "bool"
	}
	return false
}

func (c *actionChecker) link(at string, e Edit, created map[string]bool) {
	link, known := c.set.Links[e.Link]
	switch {
	case !known:
		c.fail(at+"/link", "unknown_link", "없는 링크임: %s", e.Link)
	case link.Writer != "action":
		c.fail(at+"/link", "edit_writer", "%s의 쓰는 쪽은 %s라서 액션이 쓸 수 없음", e.Link, link.Writer)
	case link.Deprecated:
		c.fail(at+"/link", "edit_deprecated", "deprecated 링크는 쓸 수 없음: %s", e.Link)
	}
	from := c.end(at+"/from", e.From, created)
	to := c.end(at+"/to", e.To, created)
	if slices.ContainsFunc(from, func(t string) bool { return slices.Contains(auditTypes, t) }) {
		c.fail(at+"/from", "edit_audit", "감사 기록 유형에서 나가는 링크는 쓸 수 없음")
		return
	}
	if !known {
		return
	}
	var missing []string
	for _, f := range from {
		for _, t := range to {
			_, fromKnown := c.set.Objects[f]
			_, toKnown := c.set.Objects[t]
			if fromKnown && toKnown && !slices.ContainsFunc(link.Ends, func(end End) bool {
				return slices.Contains(end.From, f) && slices.Contains(end.To, t)
			}) {
				missing = append(missing, f+" -> "+t)
			}
		}
	}
	if len(missing) > 0 {
		c.fail(at, "link_end", "%s에 없는 끝 짝임: %s", e.Link, strings.Join(missing, ", "))
	}
}

// end는 링크 끝이 가리키는 객체 유형을 돌려줌. 끝이 틀렸으면 nil.
func (c *actionChecker) end(at string, end Endpoint, created map[string]bool) []string {
	if end.Created != "" {
		if !created[end.Created] {
			c.fail(at+"/created", "not_created", "앞에서 만들지 않은 유형임: %s", end.Created)
			return nil
		}
		return []string{end.Created}
	}
	p, ok := c.param(at+"/param", end.Param)
	if !ok {
		return nil
	}
	if p.Type != "object_ref" {
		c.fail(at+"/param", "edit_type", "링크 끝의 파라미터는 object_ref여야 함: %s", end.Param)
		return nil
	}
	// created 끝의 유형은 create가 이미 봄.
	for _, name := range p.ObjectTypes {
		if c.set.Objects[name].Deprecated {
			c.fail(at+"/param", "edit_deprecated", "deprecated 유형은 링크 끝에 쓸 수 없음: %s", name)
		}
	}
	return p.ObjectTypes
}

func (c *actionChecker) revert(actions map[string]Action) {
	r := c.a.Revert
	if r.Action != "" {
		other, ok := actions[r.Action]
		switch {
		case !ok:
			c.fail("/revert/action", "unknown_action", "없는 액션임: %s", r.Action)
		case r.Action == c.a.ID:
			c.fail("/revert/action", "revert_self", "자기 자신으로 되돌릴 수 없음")
		case other.Target.ObjectType != c.a.Target.ObjectType:
			c.fail("/revert/action", "revert_target", "%s의 대상 유형 %s가 %s와 다름",
				r.Action, other.Target.ObjectType, c.a.Target.ObjectType)
		}
	}
	expires := r.Kind == "expiry" || r.Kind == "action_and_expiry"
	if expires && !slices.ContainsFunc(c.a.Parameters, func(p Parameter) bool { return p.Type == "duration" && p.Required }) {
		c.fail("/revert/kind", "revert_expiry", "만료로 되돌리려면 필수 duration 파라미터가 있어야 함")
	}
}

var handlerName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// ReadHandlers는 핸들러 이름이 한 줄에 하나인 목록을 읽음.
func ReadHandlers(data []byte) ([]string, error) {
	var names []string
	for i, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if !handlerName.MatchString(line) {
			return nil, fmt.Errorf("%d번째 줄이 핸들러 이름이 아님: %q", i+1, line)
		}
		if slices.Contains(names, line) {
			return nil, fmt.Errorf("%d번째 줄이 앞에 나온 이름임: %s", i+1, line)
		}
		names = append(names, line)
	}
	return names, nil
}

// ReadBots는 <봇 id>/bot.yaml의 actions를 읽음. 키는 봇 id.
func ReadBots(fsys fs.FS) (map[string][]string, error) {
	files, err := fs.Glob(fsys, "*/bot.yaml")
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, errors.New("<봇 id>/bot.yaml이 하나도 없음")
	}
	bots := map[string][]string{}
	for _, file := range files {
		data, err := fs.ReadFile(fsys, file)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		// 병합 키와 둘째 문서는 봇의 actions를 여기서 읽은 것과 다르게 만들 수 있어 정의 파일과 같은 검사로 거부함.
		var l loader
		if _, ok := l.parse(file, data); !ok {
			return nil, l.problems
		}
		var bot struct {
			ID      string    `yaml:"id"`
			Actions *[]string `yaml:"actions"`
		}
		if err := yaml.Unmarshal(data, &bot); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		if bot.ID != path.Dir(file) {
			return nil, fmt.Errorf("%s: id %q가 폴더 이름과 다름", file, bot.ID)
		}
		if bot.Actions == nil {
			return nil, fmt.Errorf("%s: actions가 없음", file)
		}
		bots[bot.ID] = *bot.Actions
	}
	return bots, nil
}

// CheckHandlers는 guard가 실행하는 액션의 핸들러가 목록에 있는지 봄.
func CheckHandlers(actions map[string]Action, handlers []string) Problems {
	var ps Problems
	for _, id := range sortedKeys(actions) {
		a := actions[id]
		if a.Executor == "guard" && !slices.Contains(handlers, a.Effect.Handler) {
			ps = append(ps, Problem{actionFile(id), "/effect/handler", "unknown_handler",
				"핸들러 목록에 없음: " + a.Effect.Handler})
		}
	}
	return sorted(ps)
}

// CheckBots는 제안하는 봇의 정의가 있고 그 actions에 액션이 있는지 봄.
func CheckBots(actions map[string]Action, bots map[string][]string) Problems {
	var ps Problems
	for _, id := range sortedKeys(actions) {
		for j, bot := range actions[id].Proposers.Bots {
			at := fmt.Sprintf("/proposers/bots/%d", j)
			allowed, ok := bots[bot]
			switch {
			case !ok:
				ps = append(ps, Problem{actionFile(id), at, "unknown_bot", "봇 정의가 없음: " + bot})
			case !slices.Contains(allowed, id):
				ps = append(ps, Problem{actionFile(id), at, "bot_action_missing",
					fmt.Sprintf("%s의 actions에 %s가 없음", bot, id)})
			}
		}
	}
	return sorted(ps)
}
