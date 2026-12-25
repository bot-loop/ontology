package api

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"ontology/authz"
	"ontology/cond"
	"ontology/defs"
)

const (
	maxSteps     = 4
	maxObjects   = 10_000
	defaultLimit = 100
)

// ask는 POST /v1/query의 본문. 필드의 뜻은 docs/design/query.md에 있음.
type ask struct {
	Subject  string   `json:"subject"`
	Type     string   `json:"type"`
	Where    []string `json:"where"`
	Follow   []follow `json:"follow"`
	Count    []string `json:"count"` // nil이면 객체, 빈 목록이면 전체 수
	Order    string   `json:"order"`
	Limit    int      `json:"limit"`
	Cursor   string   `json:"cursor"`
	TimeZone string   `json:"time_zone"`
}

type follow struct {
	Link    string   `json:"link"`
	Reverse bool     `json:"reverse"`
	To      string   `json:"to"`
	Depth   int      `json:"depth"`
	Where   []string `json:"where"`
}

// refusal은 부르는 쪽이 요청을 고쳐야 하는 거부. reason에는 요청에 든 글자와 정의의 이름만 넣음.
type refusal struct {
	status       int
	code, reason string
}

func (r refusal) Error() string { return r.code + ": " + r.reason }

func bad(format string, args ...any) error {
	return refusal{http.StatusBadRequest, "bad_request", fmt.Sprintf(format, args...)}
}

var (
	errTooManySteps   = refusal{status: http.StatusUnprocessableEntity, code: "too_many_steps"}
	errTooManyObjects = refusal{status: http.StatusUnprocessableEntity, code: "too_many_objects"}
)

// cursor는 다음 쪽이 시작하는 자리. 서명하지 않으므로 권한을 담지 않음.
type cursor struct {
	Query []byte    `json:"q"` // cursor와 limit을 뺀 질의의 해시
	At    time.Time `json:"at"`
	Key   *string   `json:"key"` // 마지막 객체의 정렬 값. 빈 값이면 nil
	ID    string    `json:"id"`
}

func (c cursor) encode() (string, error) {
	data, err := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(data), err
}

// hash는 쪽을 넘겨도 그대로여야 하는 부분의 해시. 주체도 듦.
func (q ask) hash() ([]byte, error) {
	q.Cursor, q.Limit = "", 0
	data, err := json.Marshal(q)
	sum := sha256.Sum256(data)
	return sum[:16], err
}

// plan은 요청 하나를 SQL로 바꾸는 데 필요한 것. 주체가 정해진 뒤 statement가 문장을 만듦.
type plan struct {
	set   defs.Set
	ask   ask
	limit int
	loc   *time.Location
	at    time.Time // 상대 시각을 세는 기준. 첫 쪽의 시각
	hash  []byte
	after *cursor // 첫 쪽이면 nil
}

func newPlan(set defs.Set, q ask, now time.Time) (plan, error) {
	p := plan{set: set, ask: q, limit: q.Limit, loc: time.UTC, at: now}
	if q.TimeZone != "" {
		loc, err := time.LoadLocation(q.TimeZone)
		if err != nil || q.TimeZone == "Local" {
			return plan{}, bad("시간대 %q를 모름. Asia/Seoul 같은 IANA 이름을 씀", q.TimeZone)
		}
		p.loc = loc
	}
	if q.Count != nil {
		if q.Order != "" || q.Cursor != "" {
			return plan{}, bad("count는 order, cursor와 함께 쓰지 못함")
		}
		return p, nil
	}
	if q.Limit < 0 || q.Limit > maxObjects {
		return plan{}, bad("limit은 1에서 %d까지임", maxObjects)
	}
	if q.Limit == 0 {
		p.limit = defaultLimit
	}
	var err error
	if p.hash, err = q.hash(); err != nil {
		return plan{}, err
	}
	if q.Cursor != "" {
		data, err := base64.RawURLEncoding.DecodeString(q.Cursor)
		if err != nil || json.Unmarshal(data, &p.after, json.RejectUnknownMembers(true)) != nil || p.after == nil || p.after.At.IsZero() {
			return plan{}, bad("cursor를 읽지 못함. 앞 응답의 next를 그대로 씀")
		}
		if !slices.Equal(p.after.Query, p.hash) {
			return plan{}, bad("cursor가 다른 질의의 것임. limit만 바꿀 수 있음")
		}
		p.at = p.after.At
	}
	return p, nil
}

// builder는 문장 하나의 매개변수와 WITH를 모음. 첫 매개변수는 주체의 표지임.
type builder struct {
	plan
	subject authz.Subject
	args    []any
	with    []string
	steps   int
}

// statement는 DB에 보낼 문장. typ은 결과로 나오는 객체의 유형.
type statement struct {
	sql  string
	args []any
	typ  string
}

// statement는 s에게 보이는 것만 읽는 문장을 만듦. 빈 Subject로 부르면 요청을 검사하기만 하는 셈임.
func (p plan) statement(s authz.Subject) (statement, error) {
	none := statement{}
	b := &builder{plan: p, subject: s, args: []any{s.Markings()}}
	at, ok := b.set.Objects[p.ask.Type]
	if !ok || at.Deprecated {
		return none, bad("없는 유형 %q", p.ask.Type)
	}
	where, err := b.where(at, p.ask.Where)
	if err != nil {
		return none, err
	}
	last := b.cte("SELECT o.id FROM " + table(at) + " o WHERE " + where)
	for _, f := range p.ask.Follow {
		if at, last, err = b.follow(at, last, f); err != nil {
			return none, err
		}
	}
	if p.ask.Count != nil {
		sql, err := b.count(at, last)
		return statement{sql, b.args, at.Name}, err
	}
	sql, err := b.page(at, last)
	return statement{sql, b.args, at.Name}, err
}

// arg는 값을 매개변수로 더하고 그 자리를 돌려줌.
func (b *builder) arg(value any, typ string) string {
	b.args = append(b.args, value)
	return fmt.Sprintf("$%d::%s", len(b.args), typ)
}

// cte는 ID만 담은 단계를 더하고 그 이름을 돌려줌.
func (b *builder) cte(query string) string {
	name := fmt.Sprintf("s%d", len(b.with))
	b.with = append(b.with, name+" AS MATERIALIZED ("+query+")")
	return name
}

// step은 링크를 건널 횟수를 더함. depth가 큰 수여도 넘치지 않게 남은 횟수와 견줌.
func (b *builder) step(n int) error {
	if n > maxSteps-b.steps {
		return errTooManySteps
	}
	b.steps += n
	return nil
}

// visible은 객체 표의 별명마다 거는 조건. 객체를 고르는 자리는 모두 이 함수를 거침.
func (b *builder) visible(alias string) string {
	return alias + ".deleted_at IS NULL AND " + b.subject.Filter(alias, 1)
}

func ident(name string) string { return pgx.Identifier{name}.Sanitize() }

func table(o defs.Object) string { return ident("obj_" + defs.TableName(o.Name)) }

// ends는 링크로 from에서 갈 수 있는 유형. 이름순.
func (b *builder) ends(l defs.Link, from string, reverse bool) []string {
	var out []string
	for _, end := range l.Ends {
		near, far := end.From, end.To
		if reverse {
			near, far = far, near
		}
		if slices.Contains(near, from) {
			out = append(out, far...)
		}
	}
	out = slices.DeleteFunc(out, func(name string) bool { return b.set.Objects[name].Deprecated })
	slices.Sort(out)
	return slices.Compact(out)
}

// sides는 링크 표에서 떠나는 쪽과 닿는 쪽의 열.
func sides(reverse bool) (near, far string) {
	if reverse {
		return "to_id", "from_id"
	}
	return "from_id", "to_id"
}

// follow는 단계 last의 객체에서 링크를 따라 닿은 유형과 그 단계를 돌려줌.
func (b *builder) follow(at defs.Object, last string, f follow) (defs.Object, string, error) {
	none := defs.Object{}
	link, ok := b.set.Links[f.Link]
	if !ok || link.Deprecated {
		return none, "", bad("없는 링크 %q", f.Link)
	}
	ends := b.ends(link, at.Name, f.Reverse)
	to := f.To
	switch {
	case len(ends) == 0:
		return none, "", bad("%s에서 %s로 갈 수 없음. 방향은 reverse로 바꿈", at.Name, f.Link)
	case to == "" && len(ends) > 1:
		return none, "", bad("%s로 갈 수 있는 유형이 여럿임. to에 하나를 적음: %s", f.Link, strings.Join(ends, ", "))
	case to == "":
		to = ends[0]
	case !slices.Contains(ends, to):
		return none, "", bad("%s에서 %s로 %q에 갈 수 없음: %s", at.Name, f.Link, to, strings.Join(ends, ", "))
	}
	depth := f.Depth
	if depth == 0 {
		depth = 1
	}
	if depth < 0 {
		return none, "", bad("depth는 1부터임")
	}
	if depth > 1 && to != at.Name {
		return none, "", bad("depth가 2 이상이면 양 끝이 같은 유형이어야 함: %s는 %s에서 %s로 감", f.Link, at.Name, to)
	}
	if err := b.step(depth); err != nil {
		return none, "", err
	}
	target := b.set.Objects[to]
	where, err := b.where(target, f.Where)
	if err != nil {
		return none, "", err
	}
	near, far := sides(f.Reverse)
	hop := func(from, where string) string {
		return b.cte(fmt.Sprintf("SELECT DISTINCT o.id FROM %s s JOIN %s l ON l.%s = s.id JOIN %s o ON o.id = l.%s WHERE %s",
			from, ident("link_"+link.Name), near, table(target), far, where))
	}
	if depth == 1 {
		return target, hop(last, where), nil
	}
	// 지나가는 객체에는 조건을 걸지 않으므로 다 건넌 뒤에 거름
	var reached []string
	for range depth {
		last = hop(last, b.visible("o"))
		reached = append(reached, "SELECT id FROM "+last)
	}
	return target, b.cte(fmt.Sprintf("SELECT o.id FROM (%s) u JOIN %s o ON o.id = u.id WHERE %s",
		strings.Join(reached, " UNION "), table(target), where)), nil
}

// where는 별명 o인 객체에 거는 조건들. 보이는지도 함께 봄.
func (b *builder) where(o defs.Object, conditions []string) (string, error) {
	var parts, others []string
	linked := map[string][]string{}
	for _, c := range conditions {
		name, _, _ := cond.Split(c)
		// 값에도 .이 들 수 있어 유형은 연산자 앞의 이름에서만 찾음
		if other, _, ok := strings.Cut(name, "."); ok {
			if linked[other] == nil {
				others = append(others, other)
			}
			linked[other] = append(linked[other], strings.TrimPrefix(c, other+"."))
			continue
		}
		part, err := b.condition("o", o, c)
		if err != nil {
			return "", err
		}
		parts = append(parts, part)
	}
	for _, other := range others {
		part, err := b.linked(o, other, linked[other])
		if err != nil {
			return "", err
		}
		parts = append(parts, part)
	}
	return strings.Join(append(parts, b.visible("o")), " AND "), nil
}

// linked는 링크 하나로 이어진 other 객체 가운데 조건에 모두 맞는 것이 있는지 봄.
func (b *builder) linked(o defs.Object, other string, conditions []string) (string, error) {
	target, ok := b.set.Objects[other]
	if !ok || target.Deprecated {
		return "", bad("없는 유형 %q", other)
	}
	var names []string
	var reverse bool
	for _, name := range slices.Sorted(maps.Keys(b.set.Links)) {
		l := b.set.Links[name]
		if l.Deprecated {
			continue
		}
		// 양 끝이 같은 유형이면 CLI처럼 from에서 to로 감
		forward := slices.Contains(b.ends(l, o.Name, false), other)
		if forward || slices.Contains(b.ends(l, o.Name, true), other) {
			names, reverse = append(names, name), !forward
		}
	}
	if len(names) != 1 {
		if len(names) == 0 {
			return "", bad("%s와 %s를 잇는 링크가 없음", o.Name, other)
		}
		return "", bad("%s와 %s를 잇는 링크가 여럿이라 follow로 물음: %s", o.Name, other, strings.Join(names, ", "))
	}
	if err := b.step(1); err != nil {
		return "", err
	}
	near, far := sides(reverse)
	var parts []string
	for _, c := range conditions {
		if name, _, _ := cond.Split(c); strings.Contains(name, ".") {
			return "", bad("조건 %q: 링크는 한 번만 건넘. 더 가려면 follow를 씀", other+"."+c)
		}
		part, err := b.condition("ox", target, c)
		if err != nil {
			return "", err
		}
		parts = append(parts, part)
	}
	return fmt.Sprintf("EXISTS (SELECT FROM %s l JOIN %s ox ON ox.id = l.%s WHERE l.%s = o.id AND %s)",
		ident("link_"+names[0]), table(target), far, near, strings.Join(append(parts, b.visible("ox")), " AND ")), nil
}

// commonProperties는 정의마다 같은 공통 속성. 참이면 조건, 정렬, 세기에 쓸 수 있음.
var commonProperties = map[string]bool{
	"id": true, "source_system": true, "observed_at": true, "source_version": false, "deleted_at": false, "markings": false,
}

// property는 조건, 정렬, 세기에 쓸 수 있는 속성. 가림 속성은 값을 알아낼 수 있어 없는 속성으로 답함.
func property(o defs.Object, name string) (defs.Property, error) {
	p, ok := o.Properties[name]
	usable, common := commonProperties[name]
	if !ok || p.Deprecated || len(p.Markings) > 0 || common && !usable {
		return defs.Property{}, bad("%s에 없는 속성 %q", o.Name, name)
	}
	return p, nil
}

// condition은 "속성<연산자>값" 하나를 읽음. 값은 모두 매개변수로 넘김.
func (b *builder) condition(alias string, o defs.Object, c string) (string, error) {
	name, op, value := cond.Split(c)
	if op == "" {
		return "", bad("조건 %q를 읽지 못함. 속성 뒤에 %s와 값을 적음", c, strings.Join(cond.Operators, ", "))
	}
	p, err := property(o, name)
	if err != nil {
		return "", err
	}
	if p.Type == "json" {
		return "", bad("조건 %q: json 속성에는 조건을 걸지 못함", c)
	}
	column := alias + "." + ident(name)
	equality := op == "=" || op == "!="
	if value == "" && equality {
		empty := column + " IS NULL"
		switch {
		case p.List:
			empty = "coalesce(cardinality(" + column + "), 0) = 0"
		case p.Type == "string" || p.Type == "enum":
			empty = "coalesce(" + column + ", '') = ''"
		}
		if op == "!=" {
			return "NOT (" + empty + ")", nil
		}
		return empty, nil
	}
	if p.List || p.Type == "string" || p.Type == "enum" || p.Type == "bool" {
		if !equality {
			return "", bad("조건 %q: %s에는 =와 !=만 씀", c, name)
		}
	}
	if p.Type == "timestamp" || p.Type == "date" {
		if p.List {
			return "", bad("조건 %q: 시각의 목록에는 조건을 걸지 못함", c)
		}
		return b.timeCondition(column, p.Type, c)
	}
	param, err := b.value(p.Type, value)
	if err != nil {
		return "", bad("조건 %q: %v", c, err)
	}
	switch {
	case p.List && op == "=":
		return param + " = ANY (" + column + ")", nil
	case p.List:
		return "(" + param + " = ANY (" + column + ")) IS NOT TRUE", nil
	case op == "!=":
		return column + " IS DISTINCT FROM " + param, nil
	}
	return column + " " + op + " " + param, nil
}

// value는 시각이 아닌 값 하나를 속성의 형식으로 읽어 매개변수로 더함.
func (b *builder) value(typ defs.ValueType, value string) (string, error) {
	switch typ {
	case "int":
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return "", fmt.Errorf("정수 %q를 읽지 못함", value)
		}
		return b.arg(n, "bigint"), nil
	case "float":
		n, err := strconv.ParseFloat(value, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return "", fmt.Errorf("수 %q를 읽지 못함", value)
		}
		return b.arg(n, "double precision"), nil
	case "bool":
		if value != "true" && value != "false" {
			return "", errors.New("값은 true나 false임")
		}
		return b.arg(value == "true", "boolean"), nil
	}
	return b.arg(value, "text"), nil
}

// timeCondition은 값이 가리키는 구간을 통째로 넣거나 뺌. <=는 구간의 끝까지, >는 구간이 끝난 뒤부터임.
func (b *builder) timeCondition(column string, typ defs.ValueType, c string) (string, error) {
	_, op, value := cond.Split(c)
	from, to, err := cond.TimeRange(value, b.at.In(b.loc), b.loc)
	if err != nil {
		return "", bad("조건 %q: 시각을 읽지 못함. 2026-12-01, 2026-12-01T09:00, 2026-12-01T09:00:00+09:00, 7d, 4w처럼 적음", c)
	}
	sqlType := "timestamptz"
	if typ == "date" {
		if strings.Contains(value, "T") {
			return "", bad("조건 %q: 날짜 속성에는 시각을 적지 못함", c)
		}
		y, m, d := from.Date()
		from, sqlType = time.Date(y, m, d, 0, 0, 0, 0, time.UTC), "date"
		to = from.AddDate(0, 0, 1)
	}
	switch op {
	case ">=":
		return column + " >= " + b.arg(from, sqlType), nil
	case ">":
		return column + " >= " + b.arg(to, sqlType), nil
	case "<=":
		return column + " < " + b.arg(to, sqlType), nil
	case "<":
		return column + " < " + b.arg(from, sqlType), nil
	}
	within := "(" + column + " >= " + b.arg(from, sqlType) + " AND " + column + " < " + b.arg(to, sqlType) + ")"
	if op == "!=" {
		return within + " IS NOT TRUE", nil
	}
	return within, nil
}

// key는 정렬과 세기에 쓰는 식. 글자는 DB의 언어 설정과 상관없는 순서로 봄.
func key(name string, p defs.Property) string {
	column := "o." + ident(name)
	if p.Type == "string" || p.Type == "enum" {
		return column + ` COLLATE "C"`
	}
	return column
}

var sqlTypes = map[defs.ValueType]string{
	"string": "text", "enum": "text", "int": "bigint", "float": "double precision", "bool": "boolean", "timestamp": "timestamptz", "date": "date",
}

// page는 단계 last의 객체 한 쪽과, 상한을 볼 전체 수를 읽는 문장.
// 첫 열은 전체 수이고 객체가 없거나 상한을 넘으면 나머지가 NULL인 행 하나만 나옴.
func (b *builder) page(o defs.Object, last string) (string, error) {
	name, descending := strings.CutPrefix(b.ask.Order, "-")
	if b.ask.Order == "" {
		name = "id"
	}
	p, err := property(o, name)
	if err != nil {
		return "", err
	}
	if p.List || p.Type == "json" {
		return "", bad("order %q: 목록과 json으로는 정렬하지 못함", b.ask.Order)
	}
	by, direction, beyond := key(name, p), "ASC", ">"
	if descending {
		direction, beyond = "DESC", "<"
	}
	after := ""
	if c := b.after; c != nil {
		id := `o.id COLLATE "C" > ` + b.arg(c.ID, "text")
		if c.Key == nil {
			after = " AND " + by + " IS NULL AND " + id
		} else {
			value := b.arg(*c.Key, "text") + "::" + sqlTypes[p.Type]
			after = fmt.Sprintf(" AND (%[1]s %[2]s %[3]s OR %[1]s = %[3]s AND %[4]s OR %[1]s IS NULL)", by, beyond, value, id)
		}
	}
	properties, join := shown(o)
	return fmt.Sprintf(`WITH %[1]s,
found AS MATERIALIZED (SELECT id FROM %[2]s LIMIT %[3]d),
h AS (SELECT count(*) AS total FROM found),
page AS (SELECT o.id, %[4]s AS key, row_number() OVER (ORDER BY %[4]s %[5]s NULLS LAST, o.id COLLATE "C") AS n
	FROM h, found f JOIN %[6]s o ON o.id = f.id WHERE h.total <= %[7]d%[8]s ORDER BY n LIMIT %[9]d)
SELECT h.total, p.id, o.observed_at, %[10]s, row_to_json((SELECT r FROM (SELECT %[11]s) r))::text, p.key::text
	FROM h LEFT JOIN page p ON true LEFT JOIN %[6]s o ON o.id = p.id%[12]s ORDER BY p.n`,
		strings.Join(b.with, ",\n"), last, maxObjects+1, by, direction, table(o), maxObjects, after, b.limit+1,
		stale(o), properties, join), nil
}

// shown은 응답에 넣는 속성의 열과 가림 속성을 읽는 조인.
func shown(o defs.Object) (columns, join string) {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(o.Properties)) {
		p := o.Properties[name]
		if _, common := commonProperties[name]; common || p.Deprecated {
			continue
		}
		switch {
		case len(p.Markings) == 0:
			out = append(out, "o."+ident(name))
		case o.Name == "Person":
			out = append(out, "a."+ident(name))
			join = " LEFT JOIN LATERAL person_accounts(o.id) a ON true"
		default: // 읽을 DB 함수가 없음
			out = append(out, "NULL AS "+ident(name))
		}
	}
	return strings.Join(out, ", "), join
}

// count는 단계 last의 객체를 열의 값마다 세는 문장. 열이 없으면 언제나 한 줄임.
func (b *builder) count(o defs.Object, last string) (string, error) {
	var columns, names, outer []string
	grouped := false
	for i, column := range b.ask.Count {
		if slices.Contains(b.ask.Count[:i], column) {
			return "", bad("count에 열 %q가 두 번 있음", column)
		}
		name, unit, period := strings.Cut(column, ":")
		p, err := property(o, name)
		if err != nil {
			return "", err
		}
		if p.List || p.Type == "json" {
			return "", bad("열 %q: 목록과 json은 세지 못함", column)
		}
		by := key(name, p)
		if period {
			if p.Type != "timestamp" || unit != "day" && unit != "week" && unit != "month" {
				return "", bad("열 %q를 읽지 못함. 시각 속성 뒤에 :day, :week, :month를 적음", column)
			}
			if grouped {
				return "", bad("날, 주, 달로 묶는 열은 하나만 적음")
			}
			grouped = true
			by = fmt.Sprintf("date_trunc('%s', %s AT TIME ZONE %s)::date", unit, by, b.arg(b.loc.String(), "text"))
		}
		alias := fmt.Sprintf("c%d", i)
		names, columns, outer = append(names, alias), append(columns, by+" AS "+alias+", "), append(outer, "g."+alias)
	}
	group, order := "", ""
	if len(names) > 0 {
		group = " GROUP BY " + strings.Join(names, ", ")
		order = " ORDER BY " + strings.Join(outer, ", ")
	}
	return fmt.Sprintf(`WITH %s
SELECT json_build_array(%s)::text, g.count, g.observed_at, g.stale
	FROM (SELECT %scount(*) AS count, min(o.observed_at) AS observed_at, bool_or(%s) AS stale
		FROM %s s JOIN %s o ON o.id = s.id%s LIMIT %d) g%s`,
		strings.Join(b.with, ",\n"), strings.Join(outer, ", "), strings.Join(columns, ""), stale(o),
		last, table(o), group, maxObjects+1, order), nil
}

// stillRead는 재대조가 계속 다시 읽는 객체의 조건. collect/reconcile과 collect/ops가 객체를 고르는 조건과 같음.
// false인 유형은 한 번 쓰고 나면 다시 읽지 않는 기록임.
var stillRead = map[string]string{
	"Repo": "true", "Service": "true", "Issue": "true", "Person": "true", "Team": "true", "Unit": "true", "Endpoint": "true", "Doc": "true", "Bot": "true",
	"PullRequest": "coalesce(o.state, '') IN ('open', '')",
	"CheckRun":    "o.status IS DISTINCT FROM 'completed'",
	"Alert":       "o.resolved_at IS NULL",
	"Incident":    "o.resolved_at IS NULL",
	"Deploy":      "o.finished_at IS NULL",
	"IpBlock":     "o.removed_at IS NULL",
	"Mute":        "o.until > now()",
	"Commit":      "false", "Finding": "false", "BotRun": "false", "Thread": "false",
	"Proposal": "false", "Approval": "false", "Execution": "false", "Outcome": "false",
}

// stale은 별명 o인 객체가 재대조 주기의 두 배 동안 출처와 맞춰지지 않았는지 보는 식. 다시 읽지 않는 객체는 NULL.
func stale(o defs.Object) string {
	reads, known := stillRead[o.Name]
	if !known || o.Freshness == nil || o.Freshness.Reconcile == "" {
		return "NULL::boolean"
	}
	// 정의의 스키마가 기간을 <정수><m|h|d>로 제한함
	every := o.Freshness.Reconcile
	unit := map[byte]string{'m': "minutes", 'h': "hours", 'd': "days"}[every[len(every)-1]]
	return fmt.Sprintf("CASE WHEN %s THEN o.observed_at < now() - 2 * interval '%s %s' END", reads, every[:len(every)-1], unit)
}
