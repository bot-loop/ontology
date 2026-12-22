package defs

import (
	"io/fs"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// 저장소 루트의 types/, links/가 검사를 받는 정의 집합임.
func domainFS() fs.FS { return os.DirFS("..") }

var (
	code      = regexp.MustCompile("`([A-Za-z0-9_]+)`")
	parens    = regexp.MustCompile(`\([^()]*\)`)
	mark      = regexp.MustCompile("`([a-z0-9_]+)`\\((action|derived)[,)]")
	span      = regexp.MustCompile(`^(\d+)(분|시간)`)
	direction = regexp.MustCompile(`([A-Za-z·]+) → ([^(]+?) \(([N1]:[NM1])([^)]*)\)`)
	orNames   = regexp.MustCompile(`·| 또는 `)
)

func codes(s string) []string {
	var names []string
	for _, m := range code.FindAllStringSubmatch(s, -1) {
		names = append(names, m[1])
	}
	return names
}

// docRows는 문서의 「## <title>」 절에서 첫 칸이 `이름`인 표 행을 칸으로 나눔.
func docRows(t *testing.T, title string) [][]string {
	t.Helper()
	data, err := os.ReadFile("../docs/design/domain-ontology.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(data), "\n## "+title+"\n")
	if !ok {
		t.Fatalf("문서에 %q 절이 없음", title)
	}
	section, _, _ = strings.Cut(section, "\n## ")
	var rows [][]string
	for line := range strings.Lines(section) {
		if strings.HasPrefix(line, "| `") {
			rows = append(rows, strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|"))
		}
	}
	return rows
}

// docDuration은 신선도 칸의 글을 정의의 기간 표기로 바꿈. 「없음」은 빈 글자.
func docDuration(t *testing.T, text string) string {
	t.Helper()
	text = strings.TrimSpace(parens.ReplaceAllString(text, ""))
	switch text {
	case "즉시", "실행 직후", "정의 병합 직후":
		return "1m"
	case "하루":
		return "1d"
	case "없음":
		return ""
	}
	m := span.FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("모르는 신선도 표기: %q", text)
	}
	return m[1] + map[string]string{"분": "m", "시간": "h"}[m[2]]
}

func TestDomainObjectsMatchDoc(t *testing.T) {
	set, err := newValidator(t).LoadSet(domainFS())
	if err != nil {
		t.Fatal(err)
	}
	rows := docRows(t, "객체 유형")
	// 표를 덜 읽고 통과하는 것을 막음.
	if len(rows) != 24 || len(set.Objects) != 24 {
		t.Fatalf("문서의 객체 유형 %d개, 정의 %d개. 둘 다 24여야 함", len(rows), len(set.Objects))
	}
	common := []string{"id", "source_system", "source_version", "observed_at", "deleted_at", "markings"}
	for _, row := range rows {
		name := codes(row[0])[0]
		o, ok := set.Objects[name]
		if !ok {
			t.Errorf("%s: 정의 파일이 없음", name)
			continue
		}
		// 괄호 안의 `값`은 속성 이름이 아님.
		want := codes(parens.ReplaceAllString(row[1], ""))
		got := slices.DeleteFunc(slices.Collect(maps.Keys(o.Properties)), func(p string) bool {
			return slices.Contains(common, p)
		})
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s 속성 = %v, 문서 = %v", name, got, want)
		}
		writer := Writer(strings.Trim(row[4], " `"))
		if o.Common.Writer != writer {
			t.Errorf("%s common.writer = %q, 문서 = %q", name, o.Common.Writer, writer)
		}
		marked := map[string]Writer{}
		for _, m := range mark.FindAllStringSubmatch(row[1], -1) {
			marked[m[1]] = Writer(m[2])
		}
		for _, p := range got {
			want, ok := marked[p]
			if !ok {
				want = writer
			}
			if w := o.Properties[p].Writer; w != want {
				t.Errorf("%s.%s writer = %q, 문서 = %q", name, p, w, want)
			}
		}
		p95, reconcile, _ := strings.Cut(row[3], " / ")
		freshness := Freshness{EventP95: docDuration(t, p95)}
		if reconcile != "" {
			freshness.Reconcile = docDuration(t, reconcile)
		}
		if o.Freshness == nil || *o.Freshness != freshness {
			t.Errorf("%s freshness = %+v, 문서 = %+v", name, o.Freshness, freshness)
		}
	}
}

func TestDomainLinksMatchDoc(t *testing.T) {
	set, err := newValidator(t).LoadSet(domainFS())
	if err != nil {
		t.Fatal(err)
	}
	cardinality := map[string]string{"N:1": "many_to_one", "1:N": "one_to_many", "N:M": "many_to_many", "1:1": "one_to_one"}
	// 문서가 「대상 객체」로만 적은 끝. action-types.md의 액션 대상과 create_issue의 근거 질의가 가리키는 유형임.
	targets := []string{"Repo", "Service", "PullRequest", "Issue", "Endpoint", "Alert", "IpBlock", "Mute"}

	seen := 0
	for _, row := range docRows(t, "링크 유형") {
		names := codes(row[0])
		segments := direction.FindAllStringSubmatch(row[1], -1)
		for i, name := range names {
			seen++
			link, ok := set.Links[name]
			if !ok {
				t.Errorf("%s: 정의 파일이 없음", name)
				continue
			}
			if writer := Writer(strings.Trim(row[3], " `")); link.Writer != writer {
				t.Errorf("%s writer = %q, 문서 = %q", name, link.Writer, writer)
			}
			var want []End
			var props []string
			for _, s := range segments {
				from := orNames.Split(s[1], -1)
				// 「`approval_of`, `execution_of` | Approval·Execution → ...」는 이름과 출발 유형이 차례로 짝임.
				if len(names) > 1 {
					from = from[i : i+1]
				}
				to := orNames.Split(s[2], -1)
				if s[2] == "대상 객체" {
					to = targets
				}
				want = append(want, End{From: from, To: to, Cardinality: cardinality[s[3]]})
				props = append(props, codes(s[4])...)
			}
			if len(want) == 0 || !slices.EqualFunc(link.Ends, want, func(a, b End) bool {
				return slices.Equal(a.From, b.From) && slices.Equal(a.To, b.To) && a.Cardinality == b.Cardinality
			}) {
				t.Errorf("%s 끝 = %+v, 문서 = %+v", name, link.Ends, want)
			}
			got := slices.Sorted(maps.Keys(link.Properties))
			slices.Sort(props)
			if !slices.Equal(got, props) {
				t.Errorf("%s 속성 = %v, 문서 = %v", name, got, props)
			}
		}
	}
	if seen != 29 || len(set.Links) != 29 {
		t.Errorf("문서의 링크 %d개, 정의 %d개. 둘 다 29여야 함", seen, len(set.Links))
	}
}

// domainCopy는 지금의 정의 집합을 고칠 수 있게 메모리로 옮김.
func domainCopy(t *testing.T) fstest.MapFS {
	t.Helper()
	files := fstest.MapFS{}
	for _, dir := range []string{typesDir, linksDir} {
		entries, err := fs.ReadDir(domainFS(), dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			data, err := fs.ReadFile(domainFS(), dir+"/"+e.Name())
			if err != nil {
				t.Fatal(err)
			}
			files[dir+"/"+e.Name()] = &fstest.MapFile{Data: data}
		}
	}
	return files
}

func TestDomainRejectsLinkWithoutEnd(t *testing.T) {
	const head = "api_version: ontology.v1\nkind: link\nname: pr_in\ndescription: d\nwriter: source:github\n"
	for name, c := range map[string]struct {
		change func(fstest.MapFS)
		want   []string
	}{
		"도착 유형 파일 없음": {
			func(f fstest.MapFS) { delete(f, "types/unit.yaml") },
			[]string{"links/member_of.yaml#/ends/1/to/0: unknown_type"},
		},
		"출발 유형 파일 없음": {
			func(f fstest.MapFS) { delete(f, "types/incident.yaml") },
			[]string{
				"links/block_for.yaml#/ends/0/to/0: unknown_type",
				"links/incident_from.yaml#/ends/0/from/0: unknown_type",
			},
		},
		"ends 없음": {
			func(f fstest.MapFS) { f["links/pr_in.yaml"] = yamlFile(head) },
			[]string{"links/pr_in.yaml#: schema/required"},
		},
		"ends가 빈 목록": {
			func(f fstest.MapFS) { f["links/pr_in.yaml"] = yamlFile(head + "ends: []\n") },
			[]string{"links/pr_in.yaml#/ends: schema/minItems"},
		},
		"to 없음": {
			func(f fstest.MapFS) {
				f["links/pr_in.yaml"] = yamlFile(head + "ends: [{from: [PullRequest], cardinality: many_to_one}]\n")
			},
			[]string{"links/pr_in.yaml#/ends/0: schema/required"},
		},
		"to가 빈 목록": {
			func(f fstest.MapFS) {
				f["links/pr_in.yaml"] = yamlFile(head + "ends: [{from: [PullRequest], to: [], cardinality: many_to_one}]\n")
			},
			[]string{"links/pr_in.yaml#/ends/0/to: schema/minItems"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			files := domainCopy(t)
			c.change(files)
			if got := where(loadProblems(t, files)); !slices.Equal(got, c.want) {
				t.Errorf("Problems = %q, 기대 %q", got, c.want)
			}
		})
	}
}
