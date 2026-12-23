package defs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

const fixtures = "../testdata/defs"

func newValidator(t *testing.T) *Validator {
	t.Helper()
	schema, err := os.ReadFile("../schema/ontology.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := NewValidator(schema)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func loadValid(t *testing.T) Set {
	t.Helper()
	set, err := newValidator(t).LoadSet(os.DirFS(filepath.Join(fixtures, "valid")))
	if err != nil {
		t.Fatal(err)
	}
	return set
}

// loadProblems는 LoadSet이 빈 Set과 Problems를 돌려주는지 확인하고 Problems를 꺼냄.
func loadProblems(t *testing.T, fsys fs.FS) Problems {
	t.Helper()
	set, err := newValidator(t).LoadSet(fsys)
	var ps Problems
	if !errors.As(err, &ps) {
		t.Fatalf("Problems가 아님: %v", err)
	}
	if !reflect.DeepEqual(set, Set{}) {
		t.Errorf("Set이 비어 있지 않음: %+v", set)
	}
	return ps
}

// where는 메시지를 뺀 "파일#위치: 코드" 목록임.
func where(ps Problems) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.File+"#"+p.Pointer+": "+p.Code)
	}
	return out
}

func yamlFile(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }

func objectYAML(name, prefix, properties string) *fstest.MapFile {
	return yamlFile("api_version: ontology.v1\nkind: object\nname: " + name +
		"\ndescription: 시험\nid_prefix: " + prefix +
		"\ncommon: {writer: source:github}\nproperties:\n" + properties)
}

const okProperty = "  full_name: {type: string, writer: source:github}\n"

func TestLoadSetValid(t *testing.T) {
	set := loadValid(t)
	if got, want := sortedKeys(set.Objects), []string{"Finding", "Person", "Team", "Unit"}; !slices.Equal(got, want) {
		t.Errorf("객체 %v, 원함 %v", got, want)
	}
	if got, want := sortedKeys(set.Links), []string{"member_of"}; !slices.Equal(got, want) {
		t.Errorf("링크 %v, 원함 %v", got, want)
	}
	finding := set.Objects["Finding"]
	if finding.Name != "Finding" || finding.IDPrefix != "finding" || finding.Common.Writer != "source:botrun" {
		t.Errorf("Finding 머리: %+v", finding)
	}
	if want := (&Freshness{EventP95: "1m", Reconcile: "1d"}); !reflect.DeepEqual(finding.Freshness, want) {
		t.Errorf("Finding freshness %+v", finding.Freshness)
	}
	if want := (&Freshness{EventP95: "5m"}); !reflect.DeepEqual(set.Objects["Person"].Freshness, want) {
		t.Errorf("Person freshness %+v", set.Objects["Person"].Freshness)
	}
	if set.Objects["Team"].Freshness != nil {
		t.Errorf("Team freshness %+v", set.Objects["Team"].Freshness)
	}
	for name, want := range map[string]Property{
		"label":       {Type: "enum", Values: []string{"correct", "wrong"}, Description: "사람이 붙인 판정", Writer: "action"},
		"outdated_7d": {Type: "bool", Writer: "derived"},
		"files":       {Type: "string", List: true, Writer: "source:botrun"},
		"detail":      {Type: "string", Writer: "source:botrun", Markings: []string{"security", "data:customer", "pii"}},
	} {
		if got := finding.Properties[name]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, 원함 %+v", name, got, want)
		}
	}
	want := Link{
		Name:        "member_of",
		Description: "사람은 팀에, 팀은 조직 단위에 속함",
		Writer:      "source:idp",
		Ends: []End{
			{From: []string{"Person"}, To: []string{"Team"}, Cardinality: "many_to_many"},
			{From: []string{"Team"}, To: []string{"Unit"}, Cardinality: "many_to_one"},
		},
		Properties: map[string]Property{
			"since": {Type: "date"},
			"role":  {Type: "enum", Values: []string{"lead", "member"}, Description: "팀 안 역할"},
		},
	}
	if got := set.Links["member_of"]; !reflect.DeepEqual(got, want) {
		t.Errorf("member_of: %+v", got)
	}
}

const prop = "/properties/full_name"

var invalidCases = []struct {
	name, file, pointer, code string
}{
	{"writer_missing", "types/repo.yaml", prop, "schema/required"},
	{"writer_list", "types/repo.yaml", prop + "/writer", "schema/type"},
	{"writer_two_values", "types/repo.yaml", prop + "/writer", "schema/pattern"},
	{"writer_unknown", "types/repo.yaml", prop + "/writer", "schema/pattern"},
	{"writer_source_unnamed", "types/repo.yaml", prop + "/writer", "schema/pattern"},
	{"writer_key_twice", "types/repo.yaml", "", "yaml"},
	{"property_twice", "types/repo.yaml", "", "yaml"},
	{"common_missing", "types/repo.yaml", "", "schema/required"},
	{"common_writer_missing", "types/repo.yaml", "/common", "schema/required"},
	{"common_writer_derived", "types/repo.yaml", "/common/writer", "schema/pattern"},
	{"common_redeclared", "types/repo.yaml", "/properties/id", "schema/false"},
	{"api_version_missing", "types/repo.yaml", "", "schema/required"},
	{"api_version_unknown", "types/repo.yaml", "/api_version", "schema/const"},
	{"kind_missing", "types/repo.yaml", "", "schema/required"},
	{"kind_unknown", "types/repo.yaml", "/kind", "schema/enum"},
	{"kind_in_wrong_dir", "links/repo.yaml", "/kind", "kind_mismatch"},
	{"name_shape", "types/repo.yaml", "/name", "schema/pattern"},
	{"name_file_differs", "types/repo.yaml", "/name", "name_mismatch"},
	{"field_unknown", "types/repo.yaml", "", "schema/additionalProperties"},
	{"property_name_shape", "types/repo.yaml", "/properties", "schema/additionalProperties"},
	{"type_missing", "types/repo.yaml", prop, "schema/required"},
	{"type_unknown", "types/repo.yaml", prop + "/type", "schema/enum"},
	{"enum_without_values", "types/repo.yaml", prop, "schema/required"},
	{"values_without_enum", "types/repo.yaml", prop + "/type", "schema/const"},
	{"enum_value_date", "types/repo.yaml", prop + "/values/0", "schema/value"},
	{"json_list", "types/repo.yaml", prop + "/type", "schema/enum"},
	{"deprecated_false", "types/repo.yaml", prop + "/deprecated", "schema/const"},
	{"link_property_deprecated", "links/self.yaml", "/properties/a", "schema/additionalProperties"},
	{"marking_unknown", "types/repo.yaml", prop + "/markings/0", "schema/enum"},
	{"freshness_zero", "types/repo.yaml", "/freshness/event_p95", "schema/pattern"},
	{"merge_key", "types/repo.yaml", prop + "/<<", "merge_key"},
	{"string_not_utf8", "types/repo.yaml", prop + "/values/0", "schema/value"},
	{"file_empty", "types/empty.yaml", "", "yaml"},
	{"file_two_documents", "types/repo.yaml", "", "yaml"},
	{"file_extension", "types/x.yml", "", "unexpected_file"},
	{"types_missing", "types", "", "no_types"},
	{"id_prefix_twice", "types/repo.yaml", "/id_prefix", "duplicate_id_prefix"},
	{"link_writer_missing", "links/self.yaml", "", "schema/required"},
	{"link_property_writer", "links/self.yaml", "/properties/a", "schema/additionalProperties"},
	{"link_cardinality_unknown", "links/self.yaml", "/ends/0/cardinality", "schema/enum"},
	{"link_from_unknown", "links/self.yaml", "/ends/0/from/0", "unknown_type"},
	{"link_to_unknown", "links/self.yaml", "/ends/0/to/0", "unknown_type"},
	{"link_end_twice", "links/self.yaml", "/ends/1", "duplicate_end"},
}

func TestInvalidDefinitions(t *testing.T) {
	for _, c := range invalidCases {
		t.Run(c.name, func(t *testing.T) {
			ps := loadProblems(t, os.DirFS(filepath.Join(fixtures, "invalid", c.name)))
			want := []string{c.file + "#" + c.pointer + ": " + c.code}
			if got := where(ps); !slices.Equal(got, want) {
				t.Errorf("%v, 원함 %v\n%v", got, want, ps)
			}
		})
	}
}

func TestInvalidDefinitionsCoverFixtures(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join(fixtures, "invalid"))
	if err != nil {
		t.Fatal(err)
	}
	var dirs, cases []string
	for _, e := range entries {
		dirs = append(dirs, e.Name())
	}
	for _, c := range invalidCases {
		cases = append(cases, c.name)
	}
	slices.Sort(dirs)
	slices.Sort(cases)
	if !slices.Equal(dirs, cases) {
		t.Errorf("예시 폴더 %v\n테스트 표 %v", dirs, cases)
	}
}

// 이름을 여기 글자로 적음. 구현의 목록을 돌면 구현에서 하나를 빼도 통과함.
var commonNames = []string{"id", "source_system", "source_version", "observed_at", "deleted_at", "markings"}

func TestCommonPropertiesAdded(t *testing.T) {
	for name, o := range loadValid(t).Objects {
		w := o.Common.Writer
		for prop, want := range map[string]Property{
			"id":             {Type: "string", Writer: w},
			"source_system":  {Type: "string", Writer: w},
			"source_version": {Type: "string", Writer: w},
			"observed_at":    {Type: "timestamp", Writer: w},
			"deleted_at":     {Type: "timestamp", Writer: w},
			"markings":       {Type: "string", List: true, Writer: w},
		} {
			if got, ok := o.Properties[prop]; !ok || !reflect.DeepEqual(got, want) {
				t.Errorf("%s.%s: %+v(있음 %v), 원함 %+v", name, prop, got, ok, want)
			}
		}
	}
}

func TestCommonNamesReserved(t *testing.T) {
	for _, name := range commonNames {
		t.Run(name, func(t *testing.T) {
			ps := loadProblems(t, fstest.MapFS{
				"types/repo.yaml": objectYAML("Repo", "repo", okProperty+"  "+name+": {type: string, writer: action}\n"),
			})
			want := []string{"types/repo.yaml#/properties/" + name + ": schema/false"}
			if got := where(ps); !slices.Equal(got, want) {
				t.Errorf("%v, 원함 %v", got, want)
			}
		})
	}
}

func TestProblemsCollectedAndSorted(t *testing.T) {
	fsys := fstest.MapFS{
		"types/b.yaml": objectYAML("B", "b", "  z: {type: uuid, writer: human}\n  a: {type: string}\n"),
		"types/a.yaml": objectYAML("Ab", "a", okProperty+"table: x\ncolumn: y\nindex: z\n"),
		"links/c.yaml": yamlFile("a: 1\na: 2\nb: 1\nb: 2\n"),
	}
	// types/b.yaml의 name B는 모양이 틀림.
	want := []string{
		"links/c.yaml#: yaml",
		"types/a.yaml#: schema/additionalProperties",
		"types/b.yaml#/name: schema/pattern",
		"types/b.yaml#/properties/a: schema/required",
		"types/b.yaml#/properties/z/type: schema/enum",
		"types/b.yaml#/properties/z/writer: schema/pattern",
	}
	first := loadProblems(t, fsys)
	if got := where(first); !slices.Equal(got, want) {
		t.Fatalf("%v, 원함 %v", got, want)
	}
	if got := strings.Count(first.Error(), "\n") + 1; got != len(want) {
		t.Errorf("한 줄에 하나가 아님:\n%s", first.Error())
	}
	for range 50 {
		if got := loadProblems(t, fsys); !slices.Equal(got, first) {
			t.Fatalf("돌릴 때마다 다름:\n%v\n%v", first, got)
		}
	}
}

func TestSetChecksWaitForFiles(t *testing.T) {
	ps := loadProblems(t, fstest.MapFS{
		"types/repo.yaml": objectYAML("Repo", "repo", "  full_name: {type: string}\n"),
		"links/self.yaml": yamlFile("api_version: ontology.v1\nkind: link\nname: self\ndescription: 시험\n" +
			"writer: action\nends:\n  - {from: [Repo], to: [Repo], cardinality: one_to_one}\n"),
	})
	want := []string{"types/repo.yaml#/properties/full_name: schema/required"}
	if got := where(ps); !slices.Equal(got, want) {
		t.Errorf("%v, 원함 %v", got, want)
	}
}

// 라이브러리의 중복 검사는 21개부터 해시를 쓰고 거기서 유한하지 않은 수에 panic을 냄.
func TestNonFiniteNumberRejected(t *testing.T) {
	var values []string
	for i := range 25 {
		values = append(values, "v"+strconv.Itoa(i))
	}
	for _, bad := range []string{".nan", ".inf", "-.inf"} {
		list := strings.Join(append(slices.Clone(values), bad), ", ")
		ps := loadProblems(t, fstest.MapFS{
			"types/repo.yaml": objectYAML("Repo", "repo", "  x: {type: enum, values: ["+list+"], writer: action}\n"),
		})
		want := []string{"types/repo.yaml#/properties/x/values/25: schema/value"}
		if got := where(ps); !slices.Equal(got, want) {
			t.Errorf("%s: %v, 원함 %v", bad, got, want)
		}
	}
}

func TestMergeKeyAndNonUTF8Forms(t *testing.T) {
	for name, c := range map[string]struct {
		properties string
		want       []string
	}{
		"alias": {"  a: &p {type: string, writer: action}\n  b: {<<: *p}\n",
			[]string{"types/repo.yaml#/properties/b/<<: merge_key"}},
		"explicit_tag": {"  a: {? !!merge \"<<\" : {type: string}, writer: action}\n",
			[]string{"types/repo.yaml#/properties/a/<<: merge_key"}},
		"tag_only_key": {"  a: {!!merge type: string, writer: action}\n",
			[]string{"types/repo.yaml#/properties/a/type: merge_key"}},
		"every_merge_key": {"  a: {<<: {type: string}, writer: action}\n  b: {<<: {type: string}, writer: action}\n",
			[]string{"types/repo.yaml#/properties/a/<<: merge_key", "types/repo.yaml#/properties/b/<<: merge_key"}},
		"in_list": {"  a: {type: enum, values: [x, {<<: {a: 1}}], writer: action}\n",
			[]string{"types/repo.yaml#/properties/a/values/1/<<: merge_key"}},
		"binary_key": {"  !!binary /w==: {type: string, writer: action}\n",
			[]string{"types/repo.yaml#/properties: schema/value"}},
		"binary_description": {"  a: {type: string, writer: action, description: !!binary /w==}\n",
			[]string{"types/repo.yaml#/properties/a/description: schema/value"}},
		"quoted_key_is_not_merge": {"  a: {\"<<\": {type: string}, type: string, writer: action}\n",
			[]string{"types/repo.yaml#/properties/a: schema/additionalProperties"}},
		"broken_base64": {"  a: {type: string, writer: action, description: !!binary '*'}\n",
			[]string{"types/repo.yaml#: yaml"}},
	} {
		t.Run(name, func(t *testing.T) {
			ps := loadProblems(t, fstest.MapFS{"types/repo.yaml": objectYAML("Repo", "repo", c.properties)})
			if got := where(ps); !slices.Equal(got, c.want) {
				t.Errorf("%v, 원함 %v\n%v", got, c.want, ps)
			}
		})
	}
}

// !!binary라도 UTF-8이면 보통 문자열임.
func TestBinaryUTF8Accepted(t *testing.T) {
	set, err := newValidator(t).LoadSet(fstest.MapFS{"types/repo.yaml": objectYAML("Repo", "repo",
		"  a: {type: string, writer: action, description: !!binary 7ZWc}\n")})
	if err != nil {
		t.Fatal(err)
	}
	if got := set.Objects["Repo"].Properties["a"].Description; got != "한" {
		t.Errorf("%q", got)
	}
}

func TestLoadSetWithoutLinks(t *testing.T) {
	set, err := newValidator(t).LoadSet(fstest.MapFS{"types/repo.yaml": objectYAML("Repo", "repo", okProperty)})
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Objects) != 1 || len(set.Links) != 0 {
		t.Errorf("%+v", set)
	}
}

type brokenFile struct {
	fstest.MapFS
	name string
}

func (b brokenFile) ReadFile(name string) ([]byte, error) {
	if name == b.name {
		return nil, fs.ErrPermission
	}
	return b.MapFS.ReadFile(name)
}

func TestReadErrorIsNotProblem(t *testing.T) {
	fsys := brokenFile{fstest.MapFS{"types/repo.yaml": objectYAML("Repo", "repo", okProperty)}, "types/repo.yaml"}
	_, err := newValidator(t).LoadSet(fsys)
	var ps Problems
	if !errors.Is(err, fs.ErrPermission) || errors.As(err, &ps) || !strings.Contains(err.Error(), "types/repo.yaml") {
		t.Errorf("경로를 감싼 읽기 오류가 아님: %v", err)
	}
}

func TestNewValidatorRejects(t *testing.T) {
	// 기본 로더라면 읽고 통과할 실제 파일을 가리킴.
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, []byte(`{"type": "object"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, schema := range map[string]string{
		"broken_json":   `{"type": `,
		"trailing_json": `{} {}`,
		"bad_keyword":   `{"type": 1}`,
		"external_ref":  `{"$ref": "file://` + filepath.ToSlash(outside) + `"}`,
	} {
		if _, err := NewValidator([]byte(schema)); err == nil {
			t.Errorf("%s: 오류가 없음", name)
		}
	}
}

func TestPointerEscaped(t *testing.T) {
	if got := pointer([]string{"a/b", "c~d"}); got != "/a~1b/c~0d" {
		t.Errorf("%q", got)
	}
}

func TestTableName(t *testing.T) {
	for in, want := range map[string]string{"Repo": "repo", "PullRequest": "pull_request", "IpBlock": "ip_block"} {
		if got := TableName(in); got != want {
			t.Errorf("TableName(%s) = %s, 원함 %s", in, got, want)
		}
	}
}
