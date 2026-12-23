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
GRANT SELECT ON obj_aa_bb, obj_aa_bb_history TO ontology_api;
GRANT SELECT ON obj_aa_bb TO ontology_derive;
GRANT UPDATE ("label") ON obj_aa_bb TO ontology_api;
GRANT UPDATE ("score") ON obj_aa_bb TO ontology_derive;
GRANT SELECT,
    UPDATE ("other")
    ON obj_aa_bb TO ontology_sync_doc_extract;
GRANT SELECT,
    INSERT ("deleted_at", "id", "limit", "markings", "observed_at", "source_system", "source_version"),
    UPDATE ("deleted_at", "limit", "markings", "observed_at", "source_system", "source_version")
    ON obj_aa_bb TO ontology_sync_github;
`)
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
GRANT SELECT ON obj_aa, obj_aa_history TO ontology_api;
GRANT SELECT ("valid_from", "deleted_at", "id", "markings", "name", "observed_at", "source_system", "source_version") ON obj_aa TO ontology_derive;
GRANT INSERT ("deleted_at", "id", "login", "markings", "name", "observed_at", "source_system", "source_version"),
    UPDATE ("deleted_at", "login", "markings", "name", "observed_at", "source_system", "source_version")
    ON obj_aa TO ontology_api;
`)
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
GRANT SELECT ON obj_outcome, obj_outcome_history TO ontology_api;
GRANT SELECT ON obj_outcome TO ontology_derive;
GRANT INSERT ("deleted_at", "id", "markings", "observed_at", "source_system", "source_version") ON obj_outcome TO ontology_api;

GRANT SELECT ON link_of, link_of_history TO ontology_api;
GRANT SELECT ON link_of TO ontology_derive;
GRANT INSERT ("from_id", "to_id", "props", "source_version", "observed_at") ON link_of TO ontology_api;
`)
}

func TestGrantsLetsLinkWriterDelete(t *testing.T) {
	const object = "kind: object\nname: Aa\nid_prefix: a\ncommon: {writer: action}\nproperties: {x: {type: string, writer: action}}\n"
	set := load(t, map[string]string{
		"types/aa.yaml": object,
		"links/of.yaml": `kind: link
name: of
writer: source:idp
ends: [{from: [Aa], to: [Aa], cardinality: many_to_one}]
`})
	const want = `GRANT SELECT,
    INSERT ("from_id", "to_id", "props", "source_version", "observed_at"),
    UPDATE ("props", "source_version", "observed_at"),
    DELETE
    ON link_of TO ontology_sync_idp;
`
	if got := Grants(set); !strings.HasSuffix(got, want) {
		t.Errorf("얻음\n%s\n원하는 끝\n%s", got, want)
	}
}
