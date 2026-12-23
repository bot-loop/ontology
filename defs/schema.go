// Package defs는 ontology.v1 객체·링크 유형 정의 파일을 읽고 검사함.
// 계약은 docs/design/tasks/on-schema.md에 있음.
package defs

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
	"gopkg.in/yaml.v3"
)

const APIVersion = "ontology.v1"

type Writer string    // "source:<수집기>", "action", "derived"
type ValueType string // "string", "int", "float", "bool", "timestamp", "date", "enum", "json"

type Common struct {
	Writer Writer `yaml:"writer"`
}

type Freshness struct {
	EventP95  string `yaml:"event_p95"`
	Reconcile string `yaml:"reconcile"` // 없으면 빈 글자
}

// Deprecated는 이 배포부터 읽지도 쓰지도 않는다는 표시. 링크 속성에서는 Deprecated, Writer, Markings가 비어 있음.
type Property struct {
	Type        ValueType `yaml:"type"`
	List        bool      `yaml:"list"`
	Values      []string  `yaml:"values"`
	Description string    `yaml:"description"`
	Writer      Writer    `yaml:"writer"`
	Markings    []string  `yaml:"markings"`
	Deprecated  bool      `yaml:"deprecated"`
}

type Object struct {
	Name        string              `yaml:"name"`
	Description string              `yaml:"description"`
	IDPrefix    string              `yaml:"id_prefix"`
	Common      Common              `yaml:"common"`
	Deprecated  bool                `yaml:"deprecated"`
	Freshness   *Freshness          `yaml:"freshness"`  // 없으면 nil
	Properties  map[string]Property `yaml:"properties"` // LoadSet 뒤에는 공통 속성 여섯을 포함
}

type End struct {
	From        []string `yaml:"from"`
	To          []string `yaml:"to"`
	Cardinality string   `yaml:"cardinality"`
}

type Link struct {
	Name        string              `yaml:"name"`
	Description string              `yaml:"description"`
	Writer      Writer              `yaml:"writer"`
	Deprecated  bool                `yaml:"deprecated"`
	Ends        []End               `yaml:"ends"`
	Properties  map[string]Property `yaml:"properties"`
}

type Set struct {
	Objects map[string]Object // 키는 유형 이름
	Links   map[string]Link   // 키는 링크 이름
}

type Problem struct {
	File    string // 정의 집합 폴더 기준 경로. 예: types/finding.yaml
	Pointer string // 파일 안 위치(JSON Pointer). 파일 전체면 빈 글자
	Code    string // 계약의 「오류 코드」 표 값
	Message string
}

func (p Problem) String() string {
	return p.File + "#" + p.Pointer + ": " + p.Code + ": " + p.Message
}

type Problems []Problem

func (ps Problems) Error() string {
	lines := make([]string, len(ps))
	for i, p := range ps {
		lines[i] = p.String()
	}
	return strings.Join(lines, "\n")
}

type Validator struct {
	schema *jsonschema.Schema
}

// 스키마를 등록하는 주소. 식별자일 뿐이고 내려받지 않음.
const schemaURL = "https://github.com/bot-loop/ontology/schema/ontology.v1.json"

// denyLoader는 스키마가 바깥 파일이나 주소에 기대지 못하게 함.
type denyLoader struct{}

func (denyLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("바깥 스키마는 읽지 않음: %s", url)
}

func NewValidator(schema []byte) (*Validator, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schema))
	if err != nil {
		return nil, fmt.Errorf("스키마 JSON을 읽지 못함: %w", err)
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(denyLoader{})
	if err := c.AddResource(schemaURL, doc); err != nil {
		return nil, fmt.Errorf("스키마를 등록하지 못함: %w", err)
	}
	compiled, err := c.Compile(schemaURL)
	if err != nil {
		return nil, fmt.Errorf("스키마를 컴파일하지 못함: %w", err)
	}
	return &Validator{schema: compiled}, nil
}

const (
	typesDir = "types"
	linksDir = "links"
)

// LoadSet은 types/와 links/의 정의를 읽음. 정의가 잘못됐으면 빈 Set과 Problems를 돌려줌.
func (v *Validator) LoadSet(fsys fs.FS) (Set, error) {
	l := loader{v: v, fsys: fsys, set: Set{Objects: map[string]Object{}, Links: map[string]Link{}}}
	if err := l.dir(typesDir, "object", l.object); err != nil {
		return Set{}, err
	}
	if err := l.dir(linksDir, "link", l.link); err != nil {
		return Set{}, err
	}
	// 파일 오류로 빠진 유형 때문에 unknown_type이 덧붙지 않도록 파일이 모두 통과한 뒤에 봄.
	if len(l.problems) == 0 {
		l.checkSet()
	}
	if len(l.problems) > 0 {
		slices.SortFunc(l.problems, func(a, b Problem) int {
			return cmp.Or(
				cmp.Compare(a.File, b.File),
				cmp.Compare(a.Pointer, b.Pointer),
				cmp.Compare(a.Code, b.Code),
				cmp.Compare(a.Message, b.Message),
			)
		})
		return Set{}, l.problems
	}
	return l.set, nil
}

type loader struct {
	v        *Validator
	fsys     fs.FS
	set      Set
	problems Problems
}

func (l *loader) add(file, pointer, code, msg string) {
	// Problems.Error는 한 줄에 하나라서 여러 줄인 yaml 오류를 한 줄로 만듦.
	l.problems = append(l.problems, Problem{file, pointer, code, strings.Join(strings.Fields(msg), " ")})
}

// dir은 폴더 하나의 정의를 이름순으로 읽고, 통과한 파일을 decode에 넘김.
func (l *loader) dir(dir, wantKind string, decode func(file string, data []byte) error) error {
	entries, err := fs.ReadDir(l.fsys, dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: %w", dir, err)
	}
	if dir == typesDir && len(entries) == 0 {
		l.add(typesDir, "", "no_types", "객체 유형 정의가 없음")
	}
	for _, e := range entries {
		file := path.Join(dir, e.Name())
		if !e.Type().IsRegular() || path.Ext(e.Name()) != ".yaml" {
			l.add(file, "", "unexpected_file", "*.yaml 일반 파일만 둘 수 있음")
			continue
		}
		data, err := fs.ReadFile(l.fsys, file)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		doc, ok := l.parse(file, data)
		if !ok || !l.validate(file, doc) {
			continue
		}
		// 스키마를 통과했으므로 최상위는 매핑이고 kind가 있음.
		if got := doc.(map[string]any)["kind"]; got != wantKind {
			l.add(file, "/kind", "kind_mismatch", fmt.Sprintf("%s/에는 kind: %s만 둠", dir, wantKind))
			continue
		}
		if err := decode(file, data); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	}
	return nil
}

// parse는 파일을 YAML 문서 하나로 풂. 중복 키는 yaml.v3가 오류로 냄.
func (l *loader) parse(file string, data []byte) (any, bool) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var root, next yaml.Node
	if err := dec.Decode(&root); err != nil {
		if errors.Is(err, io.EOF) {
			l.add(file, "", "yaml", "빈 파일임")
		} else {
			l.add(file, "", "yaml", "YAML을 읽지 못함: "+err.Error())
		}
		return nil, false
	}
	switch err := dec.Decode(&next); {
	case errors.Is(err, io.EOF):
		if !l.checkNode(file, nil, &root) {
			return nil, false
		}
		var doc any
		if err := root.Decode(&doc); err != nil {
			l.add(file, "", "yaml", "YAML을 읽지 못함: "+err.Error())
			return nil, false
		}
		return doc, true
	case err != nil:
		l.add(file, "", "yaml", "YAML을 읽지 못함: "+err.Error())
	default:
		l.add(file, "", "yaml", "파일 하나에는 YAML 문서 하나만 둠")
	}
	return nil, false
}

// checkNode는 푼 값에서는 드러나지 않거나 스키마가 거르지 못하는 입력을 거부함.
// 병합 키는 풀면 사라지고, !!binary는 UTF-8이 아닌 바이트를 문자열로 만듦.
func (l *loader) checkNode(file string, at []string, n *yaml.Node) bool {
	ok := true
	switch n.Kind {
	case yaml.DocumentNode:
		for _, child := range n.Content {
			ok = l.checkNode(file, at, child) && ok
		}
	case yaml.SequenceNode:
		for i, child := range n.Content {
			ok = l.checkNode(file, append(at, strconv.Itoa(i)), child) && ok
		}
	case yaml.MappingNode:
		// 문자열이 아닌 키(!!binary 포함)가 있는 매핑은 스키마가 거부하므로 값만 내려감.
		for i := 0; i < len(n.Content); i += 2 {
			key, value := n.Content[i], n.Content[i+1]
			// 태그 없는 <<의 태그도 !!merge임. 따옴표를 친 "<<"는 보통 키임.
			// !!merge type처럼 태그만 붙은 키는 yaml.v3가 보통 키로 풀지만 함께 거부함.
			if key.Kind == yaml.ScalarNode && key.ShortTag() == "!!merge" {
				l.add(file, pointer(append(at, key.Value)), "merge_key", "YAML 병합 키(<<)와 !!merge 태그를 붙인 키는 쓸 수 없음")
				ok = false
			}
			ok = l.checkNode(file, append(at, key.Value), value) && ok
		}
	case yaml.ScalarNode:
		var s string
		// base64가 깨진 값은 뒤의 Decode가 yaml 오류로 냄.
		if n.ShortTag() == "!!binary" && n.Decode(&s) == nil && !utf8.ValidString(s) {
			l.add(file, pointer(at), "schema/value", "JSON에 없는 값임: UTF-8이 아닌 문자열")
			ok = false
		}
	}
	return ok
}

// validate는 푼 값을 JSON으로 바꾸지 않고 스키마에 넘김.
// 따옴표 없는 날짜나 문자열이 아닌 키가 다른 값으로 바뀌지 않고 오류가 되게 함.
func (l *loader) validate(file string, doc any) bool {
	if l.nonFinite(file, nil, doc) {
		return false
	}
	err := l.v.schema.Validate(doc)
	if err == nil {
		return true
	}
	var verr *jsonschema.ValidationError
	if !errors.As(err, &verr) {
		l.add(file, "", "schema", "스키마 검사에 실패함: "+err.Error())
		return false
	}
	l.leaves(file, verr, message.NewPrinter(language.English))
	return false
}

// nonFinite는 .nan과 .inf를 스키마 검사 전에 걸러냄.
// jsonschema/v6 v6.0.3은 21개 이상인 목록의 중복 검사에서 이 값을 만나면 panic을 냄.
func (l *loader) nonFinite(file string, at []string, v any) bool {
	found := false
	switch v := v.(type) {
	case map[string]any:
		for k, child := range v {
			found = l.nonFinite(file, append(at, k), child) || found
		}
	case []any:
		for i, child := range v {
			found = l.nonFinite(file, append(at, strconv.Itoa(i)), child) || found
		}
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			l.add(file, pointer(at), "schema/value", fmt.Sprintf("JSON에 없는 값임: %v", v))
			return true
		}
	}
	return found
}

func (l *loader) leaves(file string, e *jsonschema.ValidationError, p *message.Printer) {
	if len(e.Causes) > 0 {
		for _, c := range e.Causes {
			l.leaves(file, c, p)
		}
		return
	}
	code, msg := "schema", "스키마에 맞지 않음: "
	switch k := e.ErrorKind.(type) {
	case *kind.FalseSchema:
		code, msg = "schema/false", "공통 속성은 `common.writer`로만 정함"
	case *kind.InvalidJsonValue:
		code, msg = "schema/value", "JSON에 없는 값임: "+k.LocalizedString(p)
	default:
		if extra, ok := k.(*kind.AdditionalProperties); ok {
			slices.Sort(extra.Properties) // 매핑 순회 순서라 그대로 두면 메시지가 매번 달라짐
		}
		if kp := k.KeywordPath(); len(kp) > 0 {
			code = "schema/" + kp[0]
		}
		msg += k.LocalizedString(p)
	}
	l.add(file, pointer(e.InstanceLocation), code, msg)
}

var pointerEscape = strings.NewReplacer("~", "~0", "/", "~1")

func pointer(tokens []string) string {
	var b strings.Builder
	for _, t := range tokens {
		b.WriteString("/" + pointerEscape.Replace(t))
	}
	return b.String()
}

func (l *loader) object(file string, data []byte) error {
	var o Object
	if err := yaml.Unmarshal(data, &o); err != nil {
		return err
	}
	if !l.nameMatches(file, TableName(o.Name)) {
		return nil
	}
	addCommon(&o)
	l.set.Objects[o.Name] = o
	return nil
}

func (l *loader) link(file string, data []byte) error {
	var link Link
	if err := yaml.Unmarshal(data, &link); err != nil {
		return err
	}
	if l.nameMatches(file, link.Name) {
		l.set.Links[link.Name] = link
	}
	return nil
}

func (l *loader) nameMatches(file, stem string) bool {
	if path.Base(file) == stem+".yaml" {
		return true
	}
	l.add(file, "/name", "name_mismatch", fmt.Sprintf("name에 맞는 파일 이름은 %s.yaml임", stem))
	return false
}

// addCommon은 공통 속성 여섯을 채움. 여섯의 쓰는 쪽은 common.writer 하나임.
func addCommon(o *Object) {
	w := o.Common.Writer
	o.Properties["id"] = Property{Type: "string", Writer: w}
	o.Properties["source_system"] = Property{Type: "string", Writer: w}
	o.Properties["source_version"] = Property{Type: "string", Writer: w}
	o.Properties["observed_at"] = Property{Type: "timestamp", Writer: w}
	o.Properties["deleted_at"] = Property{Type: "timestamp", Writer: w}
	o.Properties["markings"] = Property{Type: "string", List: true, Writer: w}
}

// checkSet은 파일 하나만 봐서는 알 수 없는 것을 검사함.
func (l *loader) checkSet() {
	prefixes := map[string]string{}
	for _, name := range sortedKeys(l.set.Objects) {
		prefix := l.set.Objects[name].IDPrefix
		if first, ok := prefixes[prefix]; ok {
			l.add(path.Join(typesDir, TableName(name)+".yaml"), "/id_prefix", "duplicate_id_prefix",
				fmt.Sprintf("id_prefix %s는 %s가 이미 씀", prefix, first))
			continue
		}
		prefixes[prefix] = name
	}
	for _, name := range sortedKeys(l.set.Links) {
		l.checkEnds(path.Join(linksDir, name+".yaml"), l.set.Links[name].Ends)
	}
}

func (l *loader) checkEnds(file string, ends []End) {
	seen := map[[2]string]bool{}
	for i, end := range ends {
		l.checkTypes(file, fmt.Sprintf("/ends/%d/from", i), end.From)
		l.checkTypes(file, fmt.Sprintf("/ends/%d/to", i), end.To)
		var dup []string
		for _, from := range end.From {
			for _, to := range end.To {
				if seen[[2]string{from, to}] {
					dup = append(dup, from+" -> "+to)
				}
				seen[[2]string{from, to}] = true
			}
		}
		if len(dup) > 0 {
			l.add(file, fmt.Sprintf("/ends/%d", i), "duplicate_end", "앞에 나온 끝 짝임: "+strings.Join(dup, ", "))
		}
	}
}

func (l *loader) checkTypes(file, at string, names []string) {
	for j, name := range names {
		if _, ok := l.set.Objects[name]; !ok {
			l.add(file, fmt.Sprintf("%s/%d", at, j), "unknown_type", "없는 객체 유형임: "+name)
		}
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// TableName은 PullRequest를 pull_request로 바꿈. 파일 이름과 표 이름이 함께 씀.
func TableName(objectName string) string {
	var b strings.Builder
	for i, r := range objectName {
		if i > 0 && unicode.IsUpper(r) {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}
