package store

import (
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"ontology/defs"
)

func load(t *testing.T, files map[string]string) defs.Set {
	t.Helper()
	schema, err := os.ReadFile("../schema/ontology.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := defs.NewValidator(schema)
	if err != nil {
		t.Fatal(err)
	}
	fsys := fstest.MapFS{}
	for name, text := range files {
		fsys[name] = &fstest.MapFile{Data: []byte("api_version: ontology.v1\ndescription: d\n" + text)}
	}
	set, err := v.LoadSet(fsys)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

// complete는 표지가 빠진 비공개 객체를 거르는 조건. 정책의 글 안이라 작은따옴표가 둘임.
const complete = `(EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, ''repo:'')) OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))`

// objectPolicies는 객체 표의 정책 셋. work는 모든 행을 읽고 쓰는 역할.
func objectPolicies(table, work string) string {
	return strings.NewReplacer("TABLE", table, "COMPLETE", complete, "WORK", work).Replace(
		`SELECT keep_policy('TABLE', 'analyst', 'FOR SELECT TO ontology_analyst USING (markings = ''{}'' AND COMPLETE)');
SELECT keep_policy('TABLE', 'api', 'FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND COMPLETE) WITH CHECK (true)');
SELECT keep_policy('TABLE', 'work', 'FOR ALL TO WORK USING (true) WITH CHECK (true)');
`)
}

func expectGrants(t *testing.T, files map[string]string, want string) {
	t.Helper()
	if got := strings.TrimPrefix(Grants(load(t, files)), preamble); got != want {
		t.Errorf("얻음\n%s\n원함\n%s", got, want)
	}
}

func TestGrantsSplitsColumnsByWriter(t *testing.T) {
	expectGrants(t, map[string]string{"types/aa_bb.yaml": `kind: object
name: AaBb
id_prefix: ab
common: {writer: source:github}
properties:
  limit: {type: int, writer: source:github}
  label: {type: string, writer: action}
  other: {type: string, writer: source:doc_extract}
  score: {type: float, writer: derived}
`}, `
GRANT SELECT ON obj_aa_bb TO ontology_analyst, ontology_api, ontology_derive;
GRANT UPDATE ("label") ON obj_aa_bb TO ontology_api;
GRANT UPDATE ("score") ON obj_aa_bb TO ontology_derive;
GRANT SELECT,
    UPDATE ("other")
    ON obj_aa_bb TO ontology_sync_doc_extract;
GRANT SELECT,
    INSERT ("deleted_at", "id", "limit", "markings", "observed_at", "source_system", "source_version"),
    UPDATE ("deleted_at", "limit", "markings", "observed_at", "source_system", "source_version")
    ON obj_aa_bb TO ontology_sync_github;
`+objectPolicies("obj_aa_bb", "ontology_derive, ontology_sync_doc_extract, ontology_sync_github"))
}

func TestGrantsHidesMarkedColumnsFromDerive(t *testing.T) {
	expectGrants(t, map[string]string{"types/aa.yaml": `kind: object
name: Aa
id_prefix: a
common: {writer: action}
properties:
  login: {type: string, writer: action, markings: [pii]}
  name: {type: string, writer: action}
`}, `
GRANT SELECT ("valid_from", "deleted_at", "id", "markings", "name", "observed_at", "source_system", "source_version") ON obj_aa TO ontology_analyst, ontology_api, ontology_derive;
GRANT INSERT ("deleted_at", "id", "login", "markings", "name", "observed_at", "source_system", "source_version"),
    UPDATE ("deleted_at", "login", "markings", "name", "observed_at", "source_system", "source_version")
    ON obj_aa TO ontology_api;
`+objectPolicies("obj_aa", "ontology_derive"))
}

// recorded_at은 정의에 없는 열이라 열을 하나씩 적을 때 빠지기 쉬움.
func TestGrantsKeepsPartitionColumnReadable(t *testing.T) {
	expectGrants(t, map[string]string{"types/commit.yaml": `kind: object
name: Commit
id_prefix: commit
common: {writer: action}
properties:
  login: {type: string, writer: action, markings: [pii]}
`}, `
GRANT SELECT ("valid_from", "recorded_at", "deleted_at", "id", "markings", "observed_at", "source_system", "source_version") ON obj_commit TO ontology_analyst, ontology_api, ontology_derive;
GRANT INSERT ("deleted_at", "id", "login", "markings", "observed_at", "source_system", "source_version"),
    UPDATE ("deleted_at", "login", "markings", "observed_at", "source_system", "source_version")
    ON obj_commit TO ontology_api;
`+objectPolicies("obj_commit", "ontology_derive"))
}

func TestGrantsKeepsActionRecordsAppendOnly(t *testing.T) {
	expectGrants(t, map[string]string{
		"types/outcome.yaml": `kind: object
name: Outcome
id_prefix: outcome
common: {writer: action}
properties:
  score: {type: float, writer: derived}
`,
		"links/of.yaml": `kind: link
name: of
writer: action
ends: [{from: [Outcome], to: [Outcome], cardinality: many_to_one}]
`}, `
GRANT SELECT ON obj_outcome TO ontology_analyst, ontology_api, ontology_derive;
GRANT INSERT ("deleted_at", "id", "markings", "observed_at", "source_system", "source_version") ON obj_outcome TO ontology_api;
`+objectPolicies("obj_outcome", "ontology_derive")+`
GRANT SELECT ON link_of TO ontology_analyst, ontology_api, ontology_derive;
GRANT INSERT ("from_id", "to_id", "props", "source_version", "observed_at") ON link_of TO ontology_api;
SELECT keep_policy('link_of', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_outcome o WHERE o.id = link_of.from_id)) AND (EXISTS (SELECT FROM obj_outcome o WHERE o.id = link_of.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_of', 'work', 'FOR ALL TO ontology_derive USING (true) WITH CHECK (true)');
`)
}

func TestGrantsLetsLinkWriterDelete(t *testing.T) {
	const object = "kind: object\nname: Aa\nid_prefix: a\ncommon: {writer: action}\nproperties: {x: {type: string, writer: action}}\n"
	set := load(t, map[string]string{
		"types/aa.yaml": object,
		"types/bb.yaml": strings.NewReplacer("Aa", "Bb", "id_prefix: a", "id_prefix: b").Replace(object),
		"links/of.yaml": `kind: link
name: of
writer: source:idp
ends: [{from: [Bb, Aa], to: [Aa], cardinality: many_to_one}, {from: [Aa], to: [Bb], cardinality: many_to_one}]
`})
	const want = `GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_of TO ontology_sync_idp;
SELECT keep_policy('link_of', 'read', 'FOR ALL TO ontology_analyst, ontology_api USING ((EXISTS (SELECT FROM obj_aa o WHERE o.id = link_of.from_id) OR EXISTS (SELECT FROM obj_bb o WHERE o.id = link_of.from_id)) AND (EXISTS (SELECT FROM obj_aa o WHERE o.id = link_of.to_id) OR EXISTS (SELECT FROM obj_bb o WHERE o.id = link_of.to_id))) WITH CHECK (true)');
SELECT keep_policy('link_of', 'work', 'FOR ALL TO ontology_derive, ontology_sync_idp USING (true) WITH CHECK (true)');
`
	if got := Grants(set); !strings.HasSuffix(got, want) {
		t.Errorf("얻음\n%s\n원하는 끝\n%s", got, want)
	}
}
