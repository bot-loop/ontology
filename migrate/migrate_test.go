package migrate

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"ontology/defs"
)

func validator(t *testing.T) *defs.Validator {
	t.Helper()
	schema, err := os.ReadFile("../schema/ontology.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := defs.NewValidator(schema)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// load는 "types/repo.yaml" 같은 경로와 머리 뒤의 글로 정의 집합을 만듦.
func load(t *testing.T, files map[string]string) defs.Set {
	t.Helper()
	fsys := fstest.MapFS{}
	for name, text := range files {
		kind := "object"
		if strings.HasPrefix(name, "links/") {
			kind = "link"
		}
		fsys[name] = &fstest.MapFile{Data: []byte("api_version: ontology.v1\nkind: " + kind + "\ndescription: d\n" + text)}
	}
	set, err := validator(t).LoadSet(fsys)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

// repo는 속성만 다른 Repo 하나짜리 집합임. 속성은 flow 매핑의 안쪽 글.
func repo(t *testing.T, properties string) defs.Set {
	t.Helper()
	return load(t, map[string]string{"types/repo.yaml": object("Repo", "repo", properties)})
}

func object(name, prefix, properties string) string {
	return "name: " + name + "\nid_prefix: " + prefix + "\ncommon: {writer: action}\nproperties: {" + properties + "}\n"
}

func link(name, ends string) string {
	return "name: " + name + "\nwriter: action\nends: [" + ends + "]\n"
}

const header = "-- 정의 차이에서 만든 초안(cmd/migrate-gen). 문장을 더할 수 있고 있는 문장은 고치지 않음\n\n"

func expectDraft(t *testing.T, old, now defs.Set, applied, want []File) {
	t.Helper()
	got, err := Draft(old, now, applied, "x")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Errorf("얻음 %q\n원함 %q", got, want)
	}
}

func TestDraftCreatesTables(t *testing.T) {
	now := load(t, map[string]string{
		"types/pull_request.yaml": object("PullRequest", "pr", "user: {type: string, writer: action}, "+
			"n: {type: int, writer: action}, cost: {type: float, writer: action}, draft: {type: bool, writer: action}, "+
			"at: {type: timestamp, writer: action}, due: {type: date, writer: action}, raw: {type: json, writer: action}, "+
			`state: {type: enum, values: [open, "it's"], writer: action}, `+
			"tags: {type: enum, list: true, values: [a, b], writer: action, deprecated: true}"),
		"links/pr_in.yaml": link("pr_in", "{from: [PullRequest], to: [PullRequest], cardinality: many_to_one}") +
			"properties: {since: {type: date}}\n",
	})
	expectDraft(t, defs.Set{}, now, nil, []File{{"0001_x.sql", header + `CREATE TABLE obj_pull_request (
    id text PRIMARY KEY,
    source_system text NOT NULL,
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    deleted_at timestamptz,
    markings text[] NOT NULL,
    "at" timestamptz,
    "cost" double precision,
    "draft" boolean,
    "due" date,
    "n" bigint,
    "raw" jsonb,
    "state" text CONSTRAINT obj_pull_request_state_check CHECK ("state" IN ('open', 'it''s')),
    "tags" text[] CONSTRAINT obj_pull_request_tags_check CHECK ("tags" <@ ARRAY['a', 'b']::text[]),
    "user" text
);

COMMENT ON COLUMN obj_pull_request."tags" IS '쓰지 않음';

CREATE TABLE link_pr_in (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);

CREATE INDEX link_pr_in_to_id_idx ON link_pr_in (to_id);
`}})
}

func TestDraftExpands(t *testing.T) {
	old := repo(t, "kind: {type: enum, values: [a, b], writer: action}, name: {type: string, writer: action}, "+
		"free: {type: enum, values: [a], writer: action}, back: {type: string, writer: action, deprecated: true}")
	now := repo(t, "kind: {type: enum, values: [c, b, a], writer: action}, name: {type: string, writer: action, deprecated: true}, "+
		"free: {type: string, writer: action}, back: {type: string, writer: action}, "+
		"level: {type: enum, values: [x], writer: action}, count: {type: int, writer: action}")
	applied := []File{{"0001_a.sql", "SELECT 1;"}}
	expectDraft(t, old, now, applied, []File{
		{"0002_x.sql", header + `COMMENT ON COLUMN obj_repo."back" IS NULL;

ALTER TABLE obj_repo ADD COLUMN "count" bigint;

ALTER TABLE obj_repo DROP CONSTRAINT obj_repo_free_check;

ALTER TABLE obj_repo DROP CONSTRAINT obj_repo_kind_check;

ALTER TABLE obj_repo ADD CONSTRAINT obj_repo_kind_check CHECK ("kind" IN ('c', 'b', 'a')) NOT VALID;

ALTER TABLE obj_repo ADD COLUMN "level" text;

ALTER TABLE obj_repo ADD CONSTRAINT obj_repo_level_check CHECK ("level" IN ('x')) NOT VALID;

COMMENT ON COLUMN obj_repo."name" IS '쓰지 않음';
`},
		{"0003_x_validate.sql", header + `ALTER TABLE obj_repo VALIDATE CONSTRAINT obj_repo_kind_check;

ALTER TABLE obj_repo VALIDATE CONSTRAINT obj_repo_level_check;
`},
	})
}

func TestDraftWithoutSQL(t *testing.T) {
	old := repo(t, "kind: {type: enum, values: [a, b], writer: action}")
	now := repo(t, "kind: {type: enum, values: [b, a], writer: derived, markings: [pii], description: d}")
	expectDraft(t, old, now, nil, nil)
}

const self = "{from: [Repo], to: [Repo], cardinality: many_to_many}"

func TestDraftContracts(t *testing.T) {
	name := "name: {type: string, writer: action}"
	old := load(t, map[string]string{
		"types/repo.yaml":  object("Repo", "repo", name+", a: {type: int, writer: action, deprecated: true}"),
		"types/old.yaml":   object("Old", "old", "b: {type: string, writer: action}") + "deprecated: true\n",
		"links/twice.yaml": link("twice", self) + "deprecated: true\n",
	})
	now := load(t, map[string]string{
		"types/repo.yaml": object("Repo", "repo", name),
		"types/new.yaml":  object("New", "new", "c: {type: date, writer: action}"),
	})
	applied := []File{
		{"0001_a.sql", `COMMENT ON COLUMN obj_repo."a" IS '쓰지 않음'; COMMENT ON TABLE link_twice IS '쓰지 않음';`},
		{"0002_b.sql", "COMMENT ON TABLE obj_old\n  IS '쓰지 않음';"},
		{"0003_c.sql", `-- COMMENT ON COLUMN obj_repo."a" IS '쓰지 않음';` + "\nSELECT 1;"},
	}
	files, err := Draft(old, now, applied, "x")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || !strings.Contains(files[0].SQL, "CREATE TABLE obj_new (") {
		t.Fatalf("%q", files)
	}
	want := File{"0005_x_contract.sql", "-- bot-migrate: contract after=0002\n" + header + `DROP TABLE obj_old;

ALTER TABLE obj_repo DROP COLUMN "a";

DROP TABLE link_twice;
`}
	if files[1] != want {
		t.Errorf("%q\n원함 %q", files[1], want)
	}
}

func TestDraftRefuses(t *testing.T) {
	str := func(name string) string { return name + ": {type: string, writer: action}" }
	gone := func(name string) string { return name + ": {type: string, writer: action, deprecated: true}" }
	marked := []File{{"0001_a.sql", `COMMENT ON COLUMN obj_repo."a" IS '쓰지 않음'; COMMENT ON TABLE obj_old IS '쓰지 않음'; COMMENT ON TABLE link_l IS '쓰지 않음';`}}
	const a = "types/repo.yaml#/properties/a: "
	base := object("Repo", "repo", str("z"))
	for _, c := range []struct {
		name     string
		old, now map[string]string
		applied  []File
		want     string
	}{
		{"열 삭제", map[string]string{"types/repo.yaml": object("Repo", "repo", str("a")+", "+str("z"))},
			map[string]string{"types/repo.yaml": base}, marked, a + "dropped_at_once"},
		{"유형 삭제", map[string]string{"types/repo.yaml": base, "types/old.yaml": object("Old", "old", str("a"))},
			map[string]string{"types/repo.yaml": base}, marked, "types/old.yaml#: dropped_at_once"},
		{"링크 삭제", map[string]string{"types/repo.yaml": base, "links/l.yaml": link("l", self)},
			map[string]string{"types/repo.yaml": base}, marked, "links/l.yaml#: dropped_at_once"},
		{"표시한 파일이 없음", map[string]string{"types/repo.yaml": object("Repo", "repo", gone("a")+", "+str("z"))},
			map[string]string{"types/repo.yaml": base}, nil, a + "mark_missing"},
		{"열 이름 바꾸기", map[string]string{"types/repo.yaml": object("Repo", "repo", str("a"))},
			map[string]string{"types/repo.yaml": object("Repo", "repo", str("b"))}, marked, a + "renamed"},
		{"deprecated 열 이름 바꾸기", map[string]string{"types/repo.yaml": object("Repo", "repo", gone("a"))},
			map[string]string{"types/repo.yaml": object("Repo", "repo", str("b"))}, marked, a + "renamed"},
		{"id_prefix가 같은 유형 이름 바꾸기",
			map[string]string{"types/repo.yaml": base, "types/old.yaml": object("Old", "old", str("a")) + "deprecated: true\n"},
			map[string]string{"types/repo.yaml": base, "types/new.yaml": object("New", "old", str("b"))}, marked, "types/old.yaml#: renamed"},
		{"열이 같은 유형 이름 바꾸기",
			map[string]string{"types/repo.yaml": base, "types/old.yaml": object("Old", "old", str("a")) + "deprecated: true\n"},
			map[string]string{"types/repo.yaml": base, "types/new.yaml": object("New", "new", str("a"))}, marked, "types/old.yaml#: renamed"},
		{"링크 이름 바꾸기", map[string]string{"types/repo.yaml": base, "links/l.yaml": link("l", self) + "deprecated: true\n"},
			map[string]string{"types/repo.yaml": base, "links/m.yaml": link("m", self)}, marked, "links/l.yaml#: renamed"},
		{"형식 변경", map[string]string{"types/repo.yaml": object("Repo", "repo", str("a"))},
			map[string]string{"types/repo.yaml": object("Repo", "repo", "a: {type: int, writer: action}")}, nil, a + "type_changed"},
		{"목록으로 변경", map[string]string{"types/repo.yaml": object("Repo", "repo", str("a"))},
			map[string]string{"types/repo.yaml": object("Repo", "repo", "a: {type: string, list: true, writer: action}")}, nil, a + "type_changed"},
		{"허용 값 삭제", map[string]string{"types/repo.yaml": object("Repo", "repo", "a: {type: enum, values: [x, y], writer: action}")},
			map[string]string{"types/repo.yaml": object("Repo", "repo", "a: {type: enum, values: [x, z], writer: action}")}, nil, a + "values_narrowed"},
		{"문자열을 enum으로", map[string]string{"types/repo.yaml": object("Repo", "repo", str("a"))},
			map[string]string{"types/repo.yaml": object("Repo", "repo", "a: {type: enum, values: [x], writer: action}")}, nil, a + "values_narrowed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			old, now := load(t, c.old), load(t, c.now)
			files, err := Draft(old, now, c.applied, "x")
			var problems defs.Problems
			if !errors.As(err, &problems) || len(problems) != 1 || !strings.HasPrefix(err.Error(), c.want+": ") {
				t.Errorf("오류 %v, 원함 %s", err, c.want)
			}
			if files != nil {
				t.Errorf("거부했는데 파일을 만듦: %q", files)
			}
			if err := Check(old, now, c.applied, nil); err == nil || !strings.HasPrefix(err.Error(), c.want+": ") {
				t.Errorf("Check 오류 %v, 원함 %s", err, c.want)
			}
		})
	}
}

// 저장소의 정의 전부로 돌려 매핑 순회 순서가 섞여도 바이트가 같은지 봄.
func TestDraftOrderIsStable(t *testing.T) {
	now, err := validator(t).LoadSet(os.DirFS(".."))
	if err != nil {
		t.Fatal(err)
	}
	first, err := Draft(defs.Set{}, now, nil, "x")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Count(first[0].SQL, "CREATE TABLE "), len(now.Objects)+len(now.Links); got != want {
		t.Errorf("표 %d개, 원함 %d개", got, want)
	}
	for range 20 {
		again, err := Draft(defs.Set{}, now, nil, "x")
		if err != nil || !slices.Equal(first, again) {
			t.Fatalf("같은 정의에서 다른 초안이 나옴 (오류 %v)", err)
		}
	}
	// 거부 사유의 순서도 고정임.
	_, refused := Draft(now, defs.Set{}, nil, "x")
	for range 20 {
		if _, err := Draft(now, defs.Set{}, nil, "x"); err == nil || err.Error() != refused.Error() {
			t.Fatalf("같은 정의에서 다른 오류가 나옴: %v", err)
		}
	}
}

func TestDraftRejectsName(t *testing.T) {
	for _, name := range []string{"", "Add", "a-b", "../a"} {
		if _, err := Draft(defs.Set{}, repo(t, "a: {type: int, writer: action}"), nil, name); err == nil {
			t.Errorf("%q를 받음", name)
		}
	}
}

func TestCheck(t *testing.T) {
	old := repo(t, "a: {type: string, writer: action, deprecated: true}, z: {type: string, writer: action}")
	now := repo(t, "z: {type: string, writer: action}, n: {type: enum, values: [x], writer: action}")
	applied := []File{{"0001_a.sql", `COMMENT ON COLUMN obj_repo."a" IS '쓰지 않음';`}}
	// a와 n은 SQL 형식이 같아 이름 바꾸기로 보이므로 a를 다른 형식으로 둠.
	old.Objects["Repo"].Properties["a"] = defs.Property{Type: "int", Deprecated: true}
	drafts, err := Draft(old, now, applied, "x")
	if err != nil || len(drafts) != 3 {
		t.Fatalf("%q, 오류 %v", drafts, err)
	}
	if err := Check(old, now, applied, drafts); err != nil {
		t.Errorf("초안 그대로를 거부함: %v", err)
	}
	edit := func(i int, from, to string) []File {
		edited := slices.Clone(drafts)
		if !strings.Contains(edited[i].SQL, from) {
			t.Fatalf("%q에 %q가 없음", edited[i].SQL, from)
		}
		edited[i].SQL = strings.Replace(edited[i].SQL, from, to, 1)
		return edited
	}
	if err := Check(old, now, applied, edit(0, "ALTER TABLE", "-- 이유\nSELECT 1;\nALTER TABLE\n   ")); err != nil {
		t.Errorf("문장을 더한 초안을 거부함: %v", err)
	}
	const directive = "-- bot-migrate: contract after=0001\n"
	if err := Check(old, now, applied, edit(2, directive, "\n-- 이유\n  -- 들여 쓴 주석\n\n"+directive)); err != nil {
		t.Errorf("첫 SQL 앞의 주석 줄에 둔 축소 지시문을 거부함: %v", err)
	}
	for name, added := range map[string][]File{
		"파일 없음":     nil,
		"확장 빠짐":     drafts[1:],
		"검사 빠짐":     {drafts[0], drafts[2]},
		"축소 빠짐":     drafts[:2],
		"형식을 고침":    edit(0, `"n" text`, `"n" int`),
		"주석으로 바꿈":   edit(0, "ALTER TABLE", "-- ALTER TABLE"),
		"축소 지시문 없음": edit(2, directive, ""),
		// bot-migrate는 첫 SQL 뒤의 지시문을 읽지 않아 확장 파일로 적용함.
		"축소 지시문이 삭제 문장 아래":  {drafts[0], drafts[1], {drafts[2].Name, strings.TrimPrefix(drafts[2].SQL, directive) + directive}},
		"축소 지시문이 다른 SQL 아래": edit(2, directive, "SELECT 1;\n"+directive),
		"축소 지시문이 블록 주석 아래":  edit(2, directive, "/* 이유 */\n"+directive),
	} {
		if err := Check(old, now, applied, added); err == nil || !strings.Contains(err.Error(), "ALTER TABLE obj_repo") {
			t.Errorf("%s: 오류 %v", name, err)
		}
	}
}

func TestAdded(t *testing.T) {
	a, b := File{"0001_a.sql", "1"}, File{"0002_b.sql", "2"}
	if got, err := Added([]File{a}, []File{a, b}); err != nil || !slices.Equal(got, []File{b}) {
		t.Errorf("%v, 오류 %v", got, err)
	}
	for _, head := range [][]File{nil, {b}, {{a.Name, "3"}, b}, {{"0001_c.sql", a.SQL}}} {
		if _, err := Added([]File{a}, head); err == nil {
			t.Errorf("바뀐 병합 파일을 받음: %v", head)
		}
	}
}

func TestReadFiles(t *testing.T) {
	folder := func(names ...string) fstest.MapFS {
		fsys := fstest.MapFS{"types/repo.yaml": {}}
		for _, name := range names {
			fsys[Dir+"/"+name] = &fstest.MapFile{Data: []byte(name)}
		}
		return fsys
	}
	if got, err := ReadFiles(folder()); err != nil || got != nil {
		t.Errorf("폴더가 없을 때 %v, 오류 %v", got, err)
	}
	want := []File{{"0001_a.sql", "0001_a.sql"}, {"0002_b.sql", "0002_b.sql"}}
	if got, err := ReadFiles(folder("0002_b.sql", "0001_a.sql")); err != nil || !slices.Equal(got, want) {
		t.Errorf("%v, 오류 %v", got, err)
	}
	for _, names := range [][]string{{"0002_a.sql"}, {"0001_a.sql", "0003_b.sql"}, {"0001_a.sql", "0001_b.sql"},
		{"1_a.sql"}, {"0001_A.sql"}, {"0001_a.sql", "README.md"}, {"0001_a.sql/x"}} {
		if got, err := ReadFiles(folder(names...)); err == nil {
			t.Errorf("%v를 받음: %v", names, got)
		}
	}
}

// 스키마에 값 형식이 늘면 형식 표에도 더하게 함.
func TestSQLTypesCoverSchema(t *testing.T) {
	data, err := os.ReadFile("../schema/ontology.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Defs struct {
			ValueType struct{ Enum []defs.ValueType } `json:"value_type"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	got, want := slices.Sorted(maps.Keys(sqlTypes)), slices.Sorted(slices.Values(schema.Defs.ValueType.Enum))
	if !reflect.DeepEqual(got, want) {
		t.Errorf("형식 표 %v, 스키마 %v", got, want)
	}
}

func TestCheckNameFitsPostgres(t *testing.T) {
	table := "obj_" + strings.Repeat("a", 47)
	a, b := checkName(table, strings.Repeat("b", 62)+"1"), checkName(table, strings.Repeat("b", 62)+"2")
	if len(a) != 63 || len(b) != 63 || a == b {
		t.Errorf("%s, %s", a, b)
	}
	if got := checkName(table, "abcde"); got != table+"_abcde_check" {
		t.Errorf("63바이트 안의 이름을 줄임: %s", got)
	}
}
