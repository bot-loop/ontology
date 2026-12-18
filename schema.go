package main

import (
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Object는 객체 종류 하나다. 표의 행을 Key 열의 값으로 묶어 객체로 본다.
type Object struct {
	Table      string   `yaml:"table"`
	Key        string   `yaml:"key"`
	Properties []string `yaml:"properties"`
	Times      []string `yaml:"times"`   // 밀리초 시각으로 읽을 속성
	Numbers    []string `yaml:"numbers"` // 정수로 견줄 속성. 저장소에서 정수로 선언된 열이어야 한다
	// Descriptions는 key와 속성의 뜻을 적은 한 줄 글이다. 단위가 있는 속성은 단위를 이 글에 적는다.
	Descriptions map[string]string `yaml:"descriptions"`
	Derived      []Derived         `yaml:"derived"`
	// Durations는 같은 객체의 두 시각의 차이에 붙인 이름이다. 값은 -stat과 같은 "settled_at-ended_at:h"다.
	// 크기 비교 조건과 -stat에 쓴다.
	Durations map[string]string `yaml:"durations"`
	// Segments는 조건 목록에 붙인 이름이다. 조건 자리의 "@이름"이 그 목록으로 펼쳐진다.
	Segments map[string][]string `yaml:"segments"`
}

// Columns는 표의 열인 이름, 곧 key와 속성이다. 이 이름만 SQL에 열 이름으로 들어간다.
func (o Object) Columns() []string {
	return append([]string{o.Key}, o.Properties...)
}

// Derived는 이 객체를 가리키는 링크로 이어진 객체들을 센 수나 그 숫자 속성의 합, 최소, 최대다.
// 저널에는 없고 질의할 때 계산한다. 정수라서 조건, count의 열, -stat에 숫자 속성처럼 쓴다.
type Derived struct {
	Name     string   `yaml:"name"`
	Of       string   `yaml:"of"`       // 이 객체를 가리키는 링크의 출발 종류
	Agg      string   `yaml:"agg"`      // count, sum, min, max
	Property string   `yaml:"property"` // sum, min, max가 모을 Of의 숫자 속성
	Where    []string `yaml:"where"`    // Of의 조건. 모두 맞는 객체만 모은다
}

// aggregates는 파생 속성의 집계와 그 SQL이다. %s는 모을 열이다. 이어진 객체가 없으면 count와 sum은 0, min과 max는 빈 값이다.
var aggregates = map[string]string{"count": "COUNT(DISTINCT %s)", "sum": "COALESCE(SUM(%s), 0)", "min": "MIN(%s)", "max": "MAX(%s)"}

// fields는 조건과 count의 열에 쓸 수 있는 이름, 곧 key, 속성, 파생 속성이다.
func (o Object) fields() []string {
	names := o.Columns()
	for _, d := range o.Derived {
		names = append(names, d.Name)
	}
	return names
}

// derived는 이름이 name인 파생 속성이다.
func (o Object) derived(name string) (Derived, bool) {
	i := slices.IndexFunc(o.Derived, func(d Derived) bool { return d.Name == name })
	if i < 0 {
		return Derived{}, false
	}
	return o.Derived[i], true
}

// numeric은 크기로 견주고 -stat으로 요약할 수 있는 이름, 곧 숫자 속성과 파생 속성이다.
func (o Object) numeric() []string {
	return slices.Concat(o.Numbers, o.fields()[len(o.Columns()):])
}

// Link는 From 객체의 Column 값이 To 객체의 key라는 뜻이다.
type Link struct {
	Name   string `yaml:"name"`
	From   string `yaml:"from"`
	Column string `yaml:"column"`
	To     string `yaml:"to"`
}

// Schema는 저장소의 표를 객체와 링크로 읽는 방법이다.
type Schema struct {
	Objects map[string]Object `yaml:"objects"`
	Links   []Link            `yaml:"links"`
	Queries []Query           `yaml:"queries"`
	Actions []Action          `yaml:"actions"`
}

// Action은 조건(When)에 맞는 On 종류의 객체마다 낼 명령의 틀이다. 명령은 찍기만 하고 실행하지 않는다.
// Command의 {이름}은 그 객체의 key나 속성 값으로 바뀐다.
type Action struct {
	Name        string   `yaml:"name"`
	Description string   `yaml:"description"`
	On          string   `yaml:"on"`
	When        []string `yaml:"when"`
	Command     string   `yaml:"command"`
	// LatestPer가 있으면 그 속성 값이 같은 객체 가운데 key가 가장 큰 것(가장 최근)만 본다.
	// 그것이 When에 맞을 때만 명령을 낸다. 같은 일감이 다시 돌았으면 옛 실행은 제안하지 않기 위해서다.
	LatestPer string `yaml:"latest_per"`
}

// validate는 액션 하나의 모양을 본다. 조건 없는 액션은 모든 객체에 명령을 내므로 When을 비우지 않는다.
func (a Action) validate(s Schema) error {
	if !queryName.MatchString(a.Name) {
		return fmt.Errorf("이름은 소문자, 숫자, -, _로 적습니다")
	}
	if strings.TrimSpace(a.Description) == "" || strings.ContainsAny(a.Description, "\r\n") {
		return fmt.Errorf("description을 한 줄로 적습니다")
	}
	o, ok := s.Objects[a.On]
	if !ok {
		return fmt.Errorf("on %q: 객체 종류가 아닙니다 (%s)", a.On, strings.Join(s.Types(), ", "))
	}
	if len(a.When) == 0 {
		return fmt.Errorf("when에 조건을 하나 이상 적습니다")
	}
	// 상대 시각은 질의할 때의 지금으로 센다. 여기서는 모양만 본다.
	if _, err := s.filters(a.On, a.When, time.Now()); err != nil {
		return fmt.Errorf("when: %w", err)
	}
	if a.LatestPer != "" && !slices.Contains(o.Properties, a.LatestPer) {
		return fmt.Errorf("latest_per %q: %s의 속성(%s)입니다", a.LatestPer, a.On, strings.Join(o.Properties, ", "))
	}
	if strings.TrimSpace(a.Command) == "" || strings.ContainsAny(a.Command, "\r\n") {
		return fmt.Errorf("command를 한 줄로 적습니다")
	}
	for _, b := range braces.FindAllString(a.Command, -1) {
		m := placeholder.FindStringSubmatch(b)
		if m == nil || m[0] != b || !slices.Contains(o.Columns(), m[1]) {
			return fmt.Errorf("command의 %s: 자리표시자는 %s의 key나 속성(%s)입니다", b, a.On, strings.Join(o.Columns(), ", "))
		}
	}
	if p := quotedPlaceholder(a.Command); p != "" {
		return fmt.Errorf("command의 %s: 자리표시자를 따옴표, 백틱, $( 안이나 $, \\ 바로 뒤에 두지 않습니다. 값을 감싸는 따옴표는 act가 붙입니다", p)
	}
	return nil
}

// quotedPlaceholder는 command에서 따옴표 밖의 한 낱말 자리에 있지 않은 첫 자리표시자다. 없으면 빈 글자다.
// shellQuote는 값을 작은따옴표로 감싸므로 틀의 따옴표 안에 들어가면 두 따옴표가 짝을 이뤄 값이 따옴표 밖으로 나온다.
// 백틱과 $( 안은 값이 명령으로 실행되고, $ 뒤는 변수 이름, \ 뒤는 shellQuote의 여는 따옴표가 글자가 된다.
func quotedPlaceholder(command string) string {
	var quote byte // 열린 ', ", ` 하나. 없으면 0
	depth := 0     // 닫히지 않은 $(의 수
	for i := 0; i < len(command); i++ {
		if m := placeholder.FindStringIndex(command[i:]); m != nil && m[0] == 0 {
			if quote != 0 || depth > 0 || (i > 0 && strings.ContainsRune(`$\`, rune(command[i-1]))) {
				return command[i : i+m[1]]
			}
			i += m[1] - 1
			continue
		}
		c := command[i]
		switch {
		case quote == '\'':
			if c == '\'' {
				quote = 0
			}
		case c == '\\':
			// 다음 글자는 이스케이프된다. 다음이 자리표시자이면 위에서 거부하도록 건너뛰지 않는다.
			if i+1 < len(command) && command[i+1] != '{' {
				i++
			}
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"' || c == '`':
			quote = c
		case c == '$' && i+1 < len(command) && command[i+1] == '(':
			depth++
			i++
		case c == ')' && depth > 0:
			depth--
		}
	}
	return ""
}

// Fill은 객체 하나로 채운 명령 줄이다. 값은 shellQuote로 감싼다.
func (a Action) Fill(o Object, in Instance) string {
	return placeholder.ReplaceAllStringFunc(a.Command, func(m string) string { return shellQuote(in.value(o, m[1:len(m)-1])) })
}

// shellSafe는 셸이 따옴표 없이도 한 낱말로 그대로 읽는 글자다.
var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

// shellQuote는 값을 셸의 한 낱말로 만든다. shellSafe가 아닌 글자가 들거나 빈 값이면 작은따옴표로 감싼다.
// 값 안의 작은따옴표는 따옴표를 닫고 역슬래시로 이스케이프한 작은따옴표를 넣은 뒤 다시 연다.
func shellQuote(v string) string {
	if shellSafe.MatchString(v) {
		return v
	}
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

// Query는 이름 붙인 명령이다. Args는 명령줄에서 -d나 -C 뒤에 적는 인자 그대로이고, 그 안의 {이름}은 매개변수의 값으로 바뀐다.
// Params는 매개변수와 기본값이다.
type Query struct {
	Name        string            `yaml:"name"`
	Description string            `yaml:"description"`
	Params      map[string]string `yaml:"params"`
	Args        []string          `yaml:"args"`
}

var (
	queryName   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	placeholder = regexp.MustCompile(`\{([a-z0-9_]+)\}`)
	braces      = regexp.MustCompile(`\{[^{}]*\}`) // 자리표시자 자리. 안의 이름이 placeholder 모양이어야 한다
)

// validate는 질의 하나의 모양을 본다. 저널과 스키마를 고르는 -d, -C, -s는 부르는 사람이 정하므로 정의에 두지 않는다.
func (q Query) validate() error {
	if !queryName.MatchString(q.Name) {
		return fmt.Errorf("이름은 소문자, 숫자, -, _로 적습니다")
	}
	if strings.TrimSpace(q.Description) == "" || len(q.Args) == 0 {
		return fmt.Errorf("description과 args를 적습니다")
	}
	used := map[string]bool{}
	for _, a := range q.Args {
		if err := allowedArg(a); err != nil {
			return fmt.Errorf("args의 %w", err)
		}
		for _, b := range braces.FindAllString(a, -1) {
			if !placeholder.MatchString(b) {
				return fmt.Errorf("args의 %s: 자리표시자 이름은 소문자, 숫자, _로 적습니다", b)
			}
		}
		for _, m := range placeholder.FindAllStringSubmatch(a, -1) {
			if _, declared := q.Params[m[1]]; !declared {
				return fmt.Errorf("args의 {%s}가 params에 없습니다", m[1])
			}
			used[m[1]] = true
		}
	}
	for p := range q.Params {
		if !used[p] {
			return fmt.Errorf("params의 %s를 args에서 쓰지 않습니다", p)
		}
	}
	if _, err := q.fill(q.Params); err != nil {
		return fmt.Errorf("기본값으로 %w", err)
	}
	return nil
}

// allowedArg는 질의의 인자 하나가 저널과 스키마를 고르는 옵션(-d, -C, -s)이나 q, report가 아닌지 본다.
// q와 report는 질의가 질의를 부르는 재귀가 된다. report는 그 질의를 다시 돌려 스택이 넘칠 때까지 되부른다.
func allowedArg(a string) error {
	flagName, _, _ := strings.Cut(strings.TrimLeft(a, "-"), "=")
	if a == "q" || (strings.HasPrefix(a, "-") && slices.Contains([]string{"d", "C", "s"}, flagName)) {
		return fmt.Errorf("%q: -d, -C, -s, q는 질의의 인자에 넣지 않습니다", a)
	}
	if a == "report" {
		return fmt.Errorf("%q: report는 저장된 질의를 모두 돌리므로 질의의 인자에 넣지 않습니다", a)
	}
	// -fail은 부르는 사람이 정한다. 질의에 들면 report가 결과 있는 그 질의에서 멈춘다.
	if strings.HasPrefix(a, "-") && flagName == "fail" {
		return fmt.Errorf("%q: -fail은 명령줄에서만 주고 질의의 인자에 넣지 않습니다", a)
	}
	return nil
}

// expand는 "이름=값" 목록으로 매개변수를 바꾼 인자를 돌려준다. 주지 않은 매개변수는 기본값이다.
func (q Query) expand(given []string) ([]string, error) {
	values := maps.Clone(q.Params)
	for _, g := range given {
		name, value, ok := strings.Cut(g, "=")
		if _, declared := q.Params[name]; !ok || !declared {
			return nil, fmt.Errorf("질의 %s: %q는 매개변수(%s)의 이름=값이 아닙니다", q.Name, g, strings.Join(slices.Sorted(maps.Keys(q.Params)), ", "))
		}
		values[name] = value
	}
	out, err := q.fill(values)
	if err != nil {
		return nil, fmt.Errorf("질의 %s: %w", q.Name, err)
	}
	return out, nil
}

// fill은 args의 {이름}을 values의 값으로 바꾼다. 바꾼 인자도 allowedArg로 본다. 값이 인자 하나 전체를 차지하면 옵션이나 명령 자리에 들어가기 때문이다.
func (q Query) fill(values map[string]string) ([]string, error) {
	out := make([]string, len(q.Args))
	for i, a := range q.Args {
		out[i] = placeholder.ReplaceAllStringFunc(a, func(m string) string { return values[m[1:len(m)-1]] })
		if err := allowedArg(out[i]); err != nil {
			return nil, fmt.Errorf("매개변수를 바꾼 인자 %w", err)
		}
	}
	return out, nil
}

// 스키마의 이름은 SQL에 그대로 들어가므로 이 모양만 받는다.
var ident = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// LoadSchema는 스키마 파일을 읽고 이름과 참조가 맞는지 확인한다.
func LoadSchema(path string) (Schema, error) {
	var s Schema
	f, err := os.Open(path)
	if err != nil {
		return s, err
	}
	defer func() { _ = f.Close() }() // 읽기만 한 파일
	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	if err := dec.Decode(&s); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	return s, s.validate()
}

func (s Schema) validate() error {
	if len(s.Objects) == 0 {
		return fmt.Errorf("objects가 비어 있습니다")
	}
	for name, o := range s.Objects {
		for _, id := range append([]string{name, o.Table, o.Key}, o.Properties...) {
			if !ident.MatchString(id) {
				return fmt.Errorf("객체 %s: 이름 %q는 쓸 수 없습니다 (소문자, 숫자, _)", name, id)
			}
		}
		for _, t := range o.Times {
			if !slices.Contains(o.Properties, t) {
				return fmt.Errorf("객체 %s: times의 %q가 properties에 없습니다", name, t)
			}
		}
		for _, n := range o.Numbers {
			if !slices.Contains(o.Properties, n) || slices.Contains(o.Times, n) {
				return fmt.Errorf("객체 %s: numbers의 %q는 properties에 있고 times에 없어야 합니다", name, n)
			}
		}
		for d, expr := range o.Durations {
			if !ident.MatchString(d) || slices.Contains(o.fields(), d) {
				return fmt.Errorf("객체 %s: durations의 %q는 key, 속성, 파생 속성과 겹치지 않는 소문자, 숫자, _ 이름이어야 합니다", name, d)
			}
			if _, _, _, err := span(o, expr); err != nil {
				return fmt.Errorf("객체 %s: durations의 %s: %w", name, d, err)
			}
		}
		for d, text := range o.Descriptions {
			if _, isDuration := o.Durations[d]; !slices.Contains(o.fields(), d) && !isDuration {
				return fmt.Errorf("객체 %s: descriptions의 %q가 key나 properties에 없습니다", name, d)
			}
			// types는 한 줄에 이름 하나를 찍는다.
			if strings.ContainsAny(text, "\r\n") {
				return fmt.Errorf("객체 %s: descriptions의 %q는 한 줄로 적습니다", name, d)
			}
		}
	}
	for _, l := range s.Links {
		from, ok := s.Objects[l.From]
		if _, toOK := s.Objects[l.To]; !ok || !toOK {
			return fmt.Errorf("링크 %s: 객체 %q 또는 %q가 없습니다", l.Name, l.From, l.To)
		}
		if !ident.MatchString(l.Name) || !slices.Contains(from.Columns(), l.Column) {
			return fmt.Errorf("링크 %s: 열 %q가 객체 %s의 key나 properties에 없습니다", l.Name, l.Column, l.From)
		}
	}
	for _, typ := range s.Types() {
		for i, d := range s.Objects[typ].Derived {
			if err := s.validateDerived(typ, i, d); err != nil {
				return fmt.Errorf("객체 %s: 파생 속성 %s: %w", typ, d.Name, err)
			}
		}
	}
	names := map[string]bool{}
	for _, q := range s.Queries {
		if names[q.Name] {
			return fmt.Errorf("질의 %s: 이름이 겹칩니다", q.Name)
		}
		names[q.Name] = true
		if err := q.validate(); err != nil {
			return fmt.Errorf("질의 %s: %w", q.Name, err)
		}
	}
	// 묶음의 조건은 링크 조건, 파생 속성, 계산 속성을 쓸 수 있어 그 확인이 끝난 뒤에 읽어 본다.
	for _, typ := range s.Types() {
		for name, conditions := range s.Objects[typ].Segments {
			if err := s.validateSegment(typ, name, conditions); err != nil {
				return fmt.Errorf("객체 %s: 조건 묶음 @%s: %w", typ, name, err)
			}
		}
	}
	// 액션의 조건은 묶음(@이름)도 쓰므로 묶음 확인 뒤에 본다.
	actions := map[string]bool{}
	for _, a := range s.Actions {
		if actions[a.Name] {
			return fmt.Errorf("액션 %s: 이름이 겹칩니다", a.Name)
		}
		actions[a.Name] = true
		if err := a.validate(s); err != nil {
			return fmt.Errorf("액션 %s: %w", a.Name, err)
		}
	}
	return nil
}

func (s Schema) validateSegment(typ, name string, conditions []string) error {
	if !ident.MatchString(name) {
		return fmt.Errorf("이름은 소문자, 숫자, _로 적습니다")
	}
	if len(conditions) == 0 {
		return fmt.Errorf("조건이 없습니다")
	}
	for _, c := range conditions {
		if strings.HasPrefix(c, "@") {
			return fmt.Errorf("%q: 묶음 안에서 다른 묶음을 쓰지 않습니다", c)
		}
	}
	// 상대 시각은 질의할 때의 지금으로 센다. 여기서는 모양만 본다.
	_, err := s.filters(typ, conditions, time.Now())
	return err
}

func (s Schema) validateDerived(typ string, i int, d Derived) error {
	o := s.Objects[typ]
	if !ident.MatchString(d.Name) {
		return fmt.Errorf("이름은 소문자, 숫자, _로 적습니다")
	}
	if slices.Contains(o.fields()[:len(o.Columns())+i], d.Name) {
		return fmt.Errorf("이름이 key나 속성이나 다른 파생 속성과 겹칩니다")
	}
	if _, err := s.inward(typ, d.Of); err != nil {
		return err
	}
	target := s.Objects[d.Of]
	if _, known := aggregates[d.Agg]; !known {
		return fmt.Errorf("agg %q를 모릅니다 (count, sum, min, max)", d.Agg)
	}
	if (d.Agg == "count") != (d.Property == "") {
		return fmt.Errorf("property는 sum, min, max에만 적습니다")
	}
	if d.Property != "" && !slices.Contains(target.Numbers, d.Property) {
		return fmt.Errorf("property %q가 %s의 숫자 속성(%s)이 아닙니다", d.Property, d.Of, strings.Join(target.Numbers, ", "))
	}
	for _, c := range d.Where {
		name := conditionName(c)
		if _, ok := target.derived(name); ok || strings.Contains(name, ".") {
			return fmt.Errorf("where의 %q: 다른 파생 속성과 링크를 건너는 조건은 쓰지 않습니다", c)
		}
		// 상대 시각은 질의할 때의 지금으로 센다. 여기서는 모양만 본다.
		if _, err := s.condition(d.Of, c, time.Now()); err != nil {
			return fmt.Errorf("where: %w", err)
		}
	}
	return nil
}

// inward는 종류 from에서 종류 to를 가리키는 링크다. 하나여야 한다.
func (s Schema) inward(to, from string) (Link, error) {
	var found []Link
	for _, l := range s.Links {
		if l.From == from && l.To == to {
			found = append(found, l)
		}
	}
	if len(found) != 1 {
		return Link{}, fmt.Errorf("of %q: %s를 가리키는 링크가 하나인 종류가 아닙니다", from, to)
	}
	return found[0], nil
}

// Types는 객체 종류 이름을 순서대로 돌려준다.
func (s Schema) Types() []string {
	names := make([]string, 0, len(s.Objects))
	for name := range s.Objects {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
