// Package migrate는 두 정의 집합의 차이를 마이그레이션 SQL 초안으로 바꿈.
// 규칙은 docs/design/migration-gen.md, 파일 형식은 bot-deploy의 docs/design/tasks/dp-migrate.md에 있음.
package migrate

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"ontology/defs"
)

// Dir은 정의 집합 폴더 아래의 마이그레이션 폴더.
const Dir = "migrations"

// File은 마이그레이션 파일 하나. 번호는 목록에서의 자리 + 1임.
type File struct {
	Name string // NNNN_이름.sql
	SQL  string
}

var (
	fileName  = regexp.MustCompile(`^[0-9]{4}_[a-z0-9_]+\.sql$`)
	draftName = regexp.MustCompile(`^[a-z0-9_]+$`)
)

// ReadFiles는 migrations/를 번호순으로 읽음. 폴더가 없으면 빈 목록임.
func ReadFiles(fsys fs.FS) ([]File, error) {
	entries, err := fs.ReadDir(fsys, Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var files []File
	for i, e := range entries {
		file := path.Join(Dir, e.Name())
		if !e.Type().IsRegular() || !fileName.MatchString(e.Name()) {
			return nil, fmt.Errorf("%s: 파일 이름이 NNNN_이름.sql이 아님", file)
		}
		if want := number(i + 1); e.Name()[:4] != want {
			return nil, fmt.Errorf("%s: 번호가 이어지지 않음. 기대값 %s", file, want)
		}
		data, err := fs.ReadFile(fsys, file)
		if err != nil {
			return nil, err
		}
		files = append(files, File{e.Name(), string(data)})
	}
	return files, nil
}

// Added는 head에서 base 뒤에 더한 파일을 돌려줌. base의 파일이 그대로 있지 않으면 오류임.
func Added(base, head []File) ([]File, error) {
	for i, f := range base {
		if i >= len(head) || head[i] != f {
			return nil, fmt.Errorf("%s/%s: 병합된 파일이 바뀌거나 없어짐. 고칠 것은 새 번호로 더함", Dir, f.Name)
		}
	}
	return head[len(base):], nil
}

// Draft는 old에서 now로 가는 SQL 초안을 만듦. applied는 old까지의 마이그레이션 파일임.
// 한 배포에 할 수 없는 차이가 있으면 defs.Problems를 돌려주고 파일은 만들지 않음.
func Draft(old, now defs.Set, applied []File, name string) ([]File, error) {
	if !draftName.MatchString(name) {
		return nil, fmt.Errorf("이름 %q: 영문 소문자, 숫자, 밑줄만 씀", name)
	}
	p, err := compare(old, now, applied)
	if err != nil {
		return nil, err
	}
	const header = "-- 정의 차이에서 만든 초안(cmd/migrate-gen). 문장을 더할 수 있고 있는 문장은 고치지 않음\n"
	var files []File
	add := func(suffix, first string, statements []string) {
		if len(statements) > 0 {
			files = append(files, File{
				Name: number(len(applied)+len(files)+1) + "_" + name + suffix + ".sql",
				SQL:  first + header + "\n" + strings.Join(statements, "\n\n") + "\n",
			})
		}
	}
	add("", "", p.expand)
	add("_validate", "", p.validate)
	add("_contract", p.directive()+"\n", p.contract)
	return files, nil
}

// Check는 초안의 문장이 added에 모두 있는지 확인함.
func Check(old, now defs.Set, applied, added []File) error {
	p, err := compare(old, now, applied)
	if err != nil {
		return err
	}
	var all, contract string
	for _, f := range added {
		all += body(f.SQL)
		if slices.Contains(preamble(f.SQL), p.directive()) {
			contract += body(f.SQL)
		}
	}
	var missing []string
	find := func(statements []string, text string) {
		for _, s := range statements {
			if !strings.Contains(text, fold(s)) {
				missing = append(missing, s)
			}
		}
	}
	find(p.expand, all)
	find(p.validate, all)
	find(p.contract, contract)
	if len(missing) > 0 {
		return fmt.Errorf("정의 차이의 SQL이 %s/의 새 파일에 없음:\n%s", Dir, strings.Join(missing, "\n"))
	}
	return nil
}

func number(n int) string { return fmt.Sprintf("%04d", n) }

func fold(s string) string { return strings.Join(strings.Fields(s), " ") }

// preamble은 첫 SQL보다 앞의 줄들. bot-migrate가 지시문을 읽는 범위와 같음.
func preamble(sql string) []string {
	lines := strings.Split(sql, "\n")
	first := slices.IndexFunc(lines, func(line string) bool {
		line = strings.TrimSpace(line)
		return line != "" && !strings.HasPrefix(line, "--")
	})
	if first < 0 {
		return lines
	}
	return lines[:first]
}

// body는 주석 줄을 뺀 SQL을 한 줄로 만듦.
func body(sql string) string {
	var lines []string
	for line := range strings.Lines(sql) {
		if !strings.HasPrefix(strings.TrimSpace(line), "--") {
			lines = append(lines, line)
		}
	}
	return " " + fold(strings.Join(lines, ""))
}

// plan은 두 정의 집합의 차이. 문장은 파일에 적는 순서임.
type plan struct {
	applied  []File
	expand   []string // 한 버전 전 서비스가 계속 돌 수 있는 변경
	validate []string // 확장이 쥔 잠금을 놓은 뒤 기존 행을 훑는 문장
	contract []string // 앞 배포에서 쓰지 않게 된 것의 삭제
	after    int      // contract가 가리키는 확장 파일의 번호
	problems defs.Problems
}

func (p *plan) directive() string { return "-- bot-migrate: contract after=" + number(p.after) }

func compare(old, now defs.Set, applied []File) (*plan, error) {
	p := &plan{applied: applied}
	for _, name := range names(old.Objects, now.Objects) {
		o, had := old.Objects[name]
		n, has := now.Objects[name]
		table := "obj_" + defs.TableName(name)
		file := "types/" + defs.TableName(name) + ".yaml"
		switch {
		case !had:
			p.createObject(table, n)
		case !has:
			p.drop(file, "", o.Deprecated, "TABLE "+table, "DROP TABLE "+table+";", added(old.Objects, now.Objects, func(c defs.Object) bool {
				return c.IDPrefix == o.IDPrefix || maps.Equal(columnTypes(c), columnTypes(o))
			}))
		default:
			p.columns(file, table, o.Properties, n.Properties)
		}
		if has {
			p.mark("TABLE "+table, o.Deprecated, n.Deprecated)
		}
	}
	for _, name := range names(old.Links, now.Links) {
		o, had := old.Links[name]
		n, has := now.Links[name]
		table := "link_" + name
		switch {
		case !had:
			p.createLink(table)
		case !has:
			p.drop("links/"+name+".yaml", "", o.Deprecated, "TABLE "+table, "DROP TABLE "+table+";", added(old.Links, now.Links, func(c defs.Link) bool {
				return reflect.DeepEqual(c.Ends, o.Ends)
			}))
		}
		if has {
			p.mark("TABLE "+table, o.Deprecated, n.Deprecated)
		}
	}
	if len(p.problems) > 0 {
		return nil, p.problems
	}
	return p, nil
}

func (p *plan) refuse(file, pointer, code, message string) {
	p.problems = append(p.problems, defs.Problem{File: file, Pointer: pointer, Code: code, Message: message})
}

// 공통 속성의 열. 여섯은 유형마다 같고 deleted_at만 비울 수 있음.
var commonColumns = []string{"id", "source_system", "source_version", "observed_at", "deleted_at", "markings"}

func (p *plan) createObject(table string, o defs.Object) {
	var columns []string
	for _, name := range commonColumns {
		column := name + " " + sqlType(o.Properties[name])
		switch name {
		case "id":
			column += " PRIMARY KEY"
		case "deleted_at":
		default:
			column += " NOT NULL"
		}
		columns = append(columns, column)
	}
	var marks []string
	for _, name := range names(o.Properties, nil) {
		if slices.Contains(commonColumns, name) {
			continue
		}
		prop := o.Properties[name]
		column := quoteName(name) + " " + sqlType(prop)
		if len(prop.Values) > 0 {
			column += " CONSTRAINT " + checkName(table, name) + " " + checkValues(name, prop)
		}
		columns = append(columns, column)
		if prop.Deprecated {
			marks = append(marks, unused(columnTarget(table, name)))
		}
	}
	p.expand = append(p.expand, "CREATE TABLE "+table+" (\n    "+strings.Join(columns, ",\n    ")+"\n);")
	p.expand = append(p.expand, marks...)
}

// createLink는 기본 키가 from_id 쪽을, 인덱스가 to_id 쪽을 받치는 표를 만듦.
func (p *plan) createLink(table string) {
	p.expand = append(p.expand,
		"CREATE TABLE "+table+` (
    from_id text NOT NULL,
    to_id text NOT NULL,
    props jsonb NOT NULL DEFAULT '{}',
    source_version text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (from_id, to_id)
);`,
		"CREATE INDEX "+table+"_to_id_idx ON "+table+" (to_id);")
}

func (p *plan) columns(file, table string, old, now map[string]defs.Property) {
	for _, name := range names(old, now) {
		o, had := old[name]
		n, has := now[name]
		pointer := "/properties/" + name
		column := columnTarget(table, name)
		alter := "ALTER TABLE " + table + " "
		check := checkName(table, name)
		switch {
		case !has:
			p.drop(file, pointer, o.Deprecated, column, alter+"DROP COLUMN "+quoteName(name)+";", added(old, now, func(c defs.Property) bool {
				return sqlType(c) == sqlType(o)
			}))
			continue
		case !had:
			p.expand = append(p.expand, alter+"ADD COLUMN "+quoteName(name)+" "+sqlType(n)+";")
			if len(n.Values) > 0 {
				p.addCheck(alter, check, name, n)
			}
		case sqlType(o) != sqlType(n):
			p.refuse(file, pointer, "type_changed", fmt.Sprintf("%s를 %s로 바꿀 수 없음. 새 속성을 더해 옮김", sqlType(o), sqlType(n)))
		case len(o.Values) == 0 && len(n.Values) > 0:
			p.refuse(file, pointer, "values_narrowed", "값 제한이 없던 열에 제한을 걸 수 없음. 새 속성을 더해 옮김")
		case len(n.Values) > 0 && slices.ContainsFunc(o.Values, func(v string) bool { return !slices.Contains(n.Values, v) }):
			p.refuse(file, pointer, "values_narrowed", "허용 값을 뺄 수 없음. 새 속성을 더해 옮김")
		// 여기까지 오면 옛 값은 모두 남았거나 제한이 통째로 없어짐. 값은 겹치지 않으므로 수로 견줌.
		case len(o.Values) != len(n.Values):
			p.expand = append(p.expand, alter+"DROP CONSTRAINT "+check+";")
			if len(n.Values) > 0 {
				p.addCheck(alter, check, name, n)
			}
		}
		p.mark(column, o.Deprecated, n.Deprecated)
	}
}

// addCheck는 있던 표에 CHECK를 더함. 행을 훑는 VALIDATE는 다음 파일로 미뤄 ALTER가 쥔 잠금이 짧게 끝남.
func (p *plan) addCheck(alter, check, name string, prop defs.Property) {
	p.expand = append(p.expand, alter+"ADD CONSTRAINT "+check+" "+checkValues(name, prop)+" NOT VALID;")
	p.validate = append(p.validate, alter+"VALIDATE CONSTRAINT "+check+";")
}

// drop은 앞 배포에서 deprecated였던 것만 지움. renamed는 이름을 바꾼 것으로 보이는 새 이름들임.
func (p *plan) drop(file, pointer string, deprecated bool, target, statement string, renamed []string) {
	switch after := p.markedAt(target); {
	case len(renamed) > 0:
		p.refuse(file, pointer, "renamed", "이름 바꾸기로 보임(새 이름 후보: "+strings.Join(renamed, ", ")+
			"). 새 이름을 먼저 더하고 값을 옮긴 뒤 옛것을 지움. 관계없는 둘이면 PR을 나눔")
	case !deprecated:
		p.refuse(file, pointer, "dropped_at_once", "한 번에 지울 수 없음. 앞 배포에서 deprecated: true로 바꿈")
	case after == 0:
		p.refuse(file, pointer, "mark_missing", Dir+"/에 "+unused(target)+" 문장이 없음")
	default:
		p.contract = append(p.contract, statement)
		p.after = max(p.after, after)
	}
}

func unused(target string) string { return "COMMENT ON " + target + " IS '쓰지 않음';" }

func (p *plan) mark(target string, old, now bool) {
	switch {
	case now && !old:
		p.expand = append(p.expand, unused(target))
	case old && !now:
		p.expand = append(p.expand, "COMMENT ON "+target+" IS NULL;")
	}
}

// markedAt은 쓰지 않는다고 표시한 마지막 파일의 번호. 없으면 0임.
func (p *plan) markedAt(target string) int {
	for i, f := range slices.Backward(p.applied) {
		if strings.Contains(body(f.SQL), " "+unused(target)) {
			return i + 1
		}
	}
	return 0
}

// added는 old에 없고 now에 있으면서 like인 이름들.
func added[V any](old, now map[string]V, like func(V) bool) []string {
	var found []string
	for _, name := range names(now, nil) {
		if _, had := old[name]; !had && like(now[name]) {
			found = append(found, name)
		}
	}
	return found
}

// names는 두 매핑의 키를 이름순으로 합침.
func names[V any](a, b map[string]V) []string {
	keys := slices.AppendSeq(slices.Collect(maps.Keys(a)), maps.Keys(b))
	slices.Sort(keys)
	return slices.Compact(keys)
}

func columnTypes(o defs.Object) map[string]string {
	types := map[string]string{}
	for name, prop := range o.Properties {
		types[name] = sqlType(prop)
	}
	return types
}

var sqlTypes = map[defs.ValueType]string{
	"string":    "text",
	"int":       "bigint",
	"float":     "double precision",
	"bool":      "boolean",
	"timestamp": "timestamptz",
	"date":      "date",
	"enum":      "text",
	"json":      "jsonb",
}

func sqlType(p defs.Property) string {
	t := sqlTypes[p.Type]
	if p.List {
		t += "[]"
	}
	return t
}

// quoteName은 속성 이름을 늘 따옴표로 감쌈. limit, user 같은 예약어도 속성 이름이 될 수 있음.
func quoteName(name string) string { return `"` + name + `"` }

func columnTarget(table, column string) string { return "COLUMN " + table + "." + quoteName(column) }

func checkValues(name string, p defs.Property) string {
	quoted := make([]string, len(p.Values))
	for i, v := range p.Values {
		quoted[i] = "'" + strings.ReplaceAll(v, "'", "''") + "'"
	}
	values := strings.Join(quoted, ", ")
	if p.List {
		return "CHECK (" + quoteName(name) + " <@ ARRAY[" + values + "]::text[])"
	}
	return "CHECK (" + quoteName(name) + " IN (" + values + "))"
}

// checkName은 제약 이름. Postgres가 63바이트에서 자르면 겹칠 수 있어 긴 이름은 해시로 줄임.
func checkName(table, column string) string {
	const limit = 63
	name := table + "_" + column
	if len(name+"_check") > limit {
		sum := sha256.Sum256([]byte(name))
		hash := "_" + hex.EncodeToString(sum[:4])
		name = name[:limit-len(hash+"_check")] + hash
	}
	return name + "_check"
}
