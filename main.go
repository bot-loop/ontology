// ontology: software-factory의 저널을 객체와 링크로 읽는다. 읽기만 한다.
package main

import (
	"bytes"
	_ "embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"ontology/defs"
)

//go:embed schema/ontology.v1.json
var definitionSchema []byte

const usage = `사용법: ontology [-s schema.yaml] [-json | -csv] [-fail] [-wide | -share | -stat <숫자 속성 | 시각-시각:단위> | -ratio <조건> | -delta] (-d <저널 파일> | -C <프로젝트들의 폴더> [-sum]) <명령>
  check                             스키마의 표와 열이 저널에 있는지, 시각 속성과 숫자 속성이 정수 열인지 확인
                                    스키마가 읽지 않는 열과 times에 없는 _at 정수 열은 알림: 줄로 알리고 종료 코드는 그대로
  types                             객체 종류, 속성 설명, 링크 (저널 없이도 된다)
  list <종류> [조건 ...]            그 종류의 객체. 조건을 주면 모두 맞는 것만
  count <종류> <열>[,<열> ...] [조건 ...]  조건에 맞는 객체를 열의 값별로 센 수. 많은 값부터
  show <종류> <key>                 객체 하나의 속성과, 링크로 이어진 객체 (-d만)
  q [<이름> [매개변수=값 ...]]       스키마의 queries에 저장된 질의. 이름 없이 주면 목록 (저널 없이도 된다)
  act [<이름> [조건 ...]]             스키마의 actions에 적은 액션. 조건에 맞는 객체마다 채운 명령 줄을 찍기만 하고 실행하지 않는다
                                    이름 없이 주면 목록 (저널 없이도 된다)
  report                            저장된 질의 모두를 기본 매개변수로 차례로. 질의마다 "# 이름: 설명" 줄 뒤에 표 (-C만)
  version                           빌드 판과 -json 출력 모양의 판 번호(json_contract). 스키마와 저널 없이 된다
  lint types                        지금 폴더의 types/, links/ 정의를 ontology.v1로 검사 (-s와 저널 없이 된다)

조건은 속성=값, 또는 시각 속성과 숫자 속성을 >= <= > <로 견주는 'started_at>=2026-12-01', 'attempts>=2'다. 셸이 >와 <를 리다이렉션으로 읽으므로 따옴표로 감싼다.
속성!=값은 속성=값이 고르지 않는 객체 전부다. 값이 NULL인 객체도 들고, 'outcome!='는 결과가 있는 것이다. 'outcome!=escalated'는 사람에게 넘어가지 않은 실행이다.
시각 속성에 값 없이 쓴 ended_at=는 표에 빈 칸으로 찍히는 것(끝나지 않은 실행)이고 'ended_at!='는 시각이 있는 것이다.
견줄 값은 2026-12-01, 2026-12-01T09:00, 2026-12-01T09:00:00, 2026-12-01T09:00:00+09:00으로 적는다. 시간대를 안 적으면 이 기계의 시간대다.
7d처럼 날수를 적으면 지금부터 7일 전의 이 시각이다. 'started_at>=7d'는 지난 7일에 시작한 것이다.
4w처럼 주의 수를 적으면 28일 전이 든 주의 월요일 0시다. 'started_at>=4w'는 온 주 넷과 이번 주에 시작한 것이고 0w는 이번 주 월요일 0시다.
숫자 속성(스키마의 numbers)은 정수와 견준다.
조건 자리의 @waiting은 스키마의 segments에 적은 그 종류의 조건 묶음으로 펼쳐진다. list run @waiting은 list run outcome=published settled_at=과 같다.
계산 속성(스키마의 durations)은 두 시각의 차이에 붙인 이름이다. 'review_h>48'처럼 크기로 견주고 -stat review_h처럼 요약한다.
파생 속성(스키마의 derived)은 링크로 이어진 객체의 수, 합, 최소, 최대다. 숫자 속성처럼 조건, count의 열, -stat에 쓴다. list task 'runs>=2'는 실행이 둘 이상인 일감이다.
빈 값인 파생 속성(이어진 객체가 없는 min, max)은 시각 속성처럼 verify_tries=로 고르고 'verify_tries!='는 값이 있는 것이다.
조건의 속성 앞에 링크로 이어진 종류와 .을 붙이면 그 종류의 객체에 건다. list task 'run.outcome=escalated'는 사람에게 넘어간 실행이 있는 일감이다.
  같은 종류에 건 조건은 이어진 객체 하나가 모두 맞아야 한다. list run 'step.name=verify' 'step.ok=0'은 검증 단계가 실패한 실행이다. 링크는 한 번만 건넌다.
count의 열 가운데 시각 속성 하나는 started_at:day, started_at:week, started_at:month처럼 날, 주(월요일부터), 달로 묶는다. 이때는 날짜 순서로 나오고 객체가 없는 묶음도 0으로 나온다.
-C를 주면 그 폴더 바로 아래 폴더들의 .factory/journal.db를 모두 읽고, 어느 프로젝트의 것인지 함께 보여 준다. count는 프로젝트별로 센다.
-C에 -sum을 더하면 count가 프로젝트별 수를 값별로 더해 -d의 count와 같은 모양으로 낸다.
-wide를 주면 열을 둘 이상 준 count가 마지막 열의 값을 칸으로 펼쳐, 나머지 열의 값마다 한 줄로 낸다. 'started_at:week,outcome'이면 주마다 한 줄에 결과별 수다.
-share를 주면 -wide처럼 펼친 줄마다 합(total)과, 칸마다 그 합에 대한 백분율을 낸다. 분모는 조건이 정한다.
  -share count run started_at:week,settled outcome=published 'settled!='  주마다 결말이 난 검토 요청 가운데 병합(merged)된 비율
  -share count step started_at:week,ok name=verify attempt=1         주마다 첫 시도 검증의 통과(1) 비율
-stat attempts를 주면 count가 줄마다 count 뒤에 그 숫자 속성의 min, median, max, total을 낸다. 값이 없는 묶음은 네 칸이 빈 칸이다.
  -stat attempts count run started_at:week 'outcome!=' 'started_at>=4w'  주마다 실행당 시도 수의 중앙값과 최대
-stat settled_at-ended_at:h처럼 시각 속성 둘을 -로 잇고 단위(s, m, h, d)를 적으면 앞 시각에서 뒤 시각을 뺀 길이를 요약한다. 어느 한쪽이 빈 객체는 count에만 든다.
  -stat settled_at-ended_at:h count run settled_at:week settled=merged  주마다 병합된 검토 요청이 올린 뒤 기다린 시간
-ratio <조건>을 주면 count가 줄마다 count 뒤에 그 조건에도 맞는 객체의 수(match)와 count에 대한 백분율(ratio)을 낸다. 분자와 분모의 조건이 다른 비율이다.
  -ratio 'reverted_at!=' count run merged_at:week 'merge_sha!='  주마다 병합된 실행 가운데 되돌림이 확인된 비율
-delta를 주면 날, 주, 달로 묶은 count가 줄마다 count 뒤에 앞 묶음의 count를 뺀 값(delta)을 낸다. 첫 묶음은 빈 칸이다.
  -delta count run started_at:week outcome=escalated 'started_at>=4w'  주마다 사람에게 넘어간 수와 지난주보다 는 수
-json을 주면 list, show, count, types와 이름 없는 q, act가 표 대신 JSON 배열 하나를 낸다. 오류는 표준 오류에 {"error": "..."} 한 줄이다.
-csv를 주면 list와 count가 같은 칸의 표를 CSV(RFC 4180)로 낸다. 값의 줄바꿈과 탭을 그대로 두고, =, +, -, @, 탭, CR로 시작하는 글자 값 앞에는 '를 붙인다.
-fail을 주면 list와 count가 결과를 다 찍은 뒤 객체가 하나라도 있으면 종료 코드 3으로 끝난다. -ratio와 함께면 match가 하나라도 있을 때다. 오류는 1이다.
  -fail q waiting  기다리는 검토 요청이 있으면 3`

// errFound는 -fail을 준 list와 count가 결과를 다 찍은 뒤 객체가 하나라도 있을 때 돌려주는 표시다. main이 종료 코드 3으로 바꾼다.
var errFound = errors.New("결과가 있습니다 (-fail)")

// jsonContract는 README 「다른 도구가 받아 쓰기」에 적은 -json 출력 모양의 판이다. 키를 더하기만 하면 그대로 두고,
// 키를 빼거나 이름, 형, 뜻을 바꾸면 올린다. version이 낸다.
const jsonContract = 1

// errOut은 run이 사용법과 플래그 파서의 오류 줄을 쓰는 표준 오류다. -json 플래그가 json에 바로 적히므로
// 파서가 -json을 읽은 뒤에 쓰는 줄부터 버린다. 오류 JSON 한 줄과 섞이지 않게 한다.
// cli는 json을 보고 오류(표준 출력의 쓰기 오류 포함)를 {"error": ...} 한 줄로 쓸지 정한다.
type errOut struct {
	w    io.Writer
	json bool
}

func (e *errOut) Write(p []byte) (int, error) {
	if e.json {
		return len(p), nil
	}
	return e.w.Write(p)
}

// exitCode는 run의 결과를 종료 코드로 바꾼다. 성공은 0, errFound 하나뿐이면 3, 그 밖의 오류는 1이다.
// 3은 Go 런타임이 panic과 치명 오류(stack overflow)로 끝낼 때의 2와 겹치지 않는 수다. cron이 "결과 있음"과 "도구가 죽음"을 가른다.
// errFound가 쓰기 오류와 묶이면 1이다. 표를 다 쓰지 못했기 때문이다.
func exitCode(err error) int {
	switch err {
	case nil:
		return 0
	case errFound:
		return 3
	}
	return 1
}

// notices는 act가 건너뛴 객체를 알리는 곳이다. 표준 출력의 표와 섞이지 않게 표준 오류로 보낸다. 테스트가 바꿔 끼운다.
var notices io.Writer = os.Stderr

// objectJSON은 -json으로 내는 객체 하나다. Links는 show만 채운다.
type objectJSON struct {
	Project    string            `json:"project,omitempty"`
	Key        string            `json:"key"`
	Properties map[string]string `json:"properties"`
	Links      []Related         `json:"links,omitzero"`
}

func newObjectJSON(j journal, o Object, in Instance) objectJSON {
	props := make(map[string]string, len(o.Properties))
	for _, p := range o.Properties {
		props[p] = in.value(o, p)
	}
	return objectJSON{Project: j.project, Key: in.Key, Properties: props}
}

// tallyJSON은 -json으로 내는 count의 한 줄이다. -sum으로 프로젝트를 합친 줄에는 Project가 없다.
type tallyJSON struct {
	Project string `json:"project,omitempty"`
	Value   string `json:"value"`
	Count   int    `json:"count"`
}

// talliesJSON은 열을 둘 이상 준 count의 한 줄이다. Values는 명령에 적은 열의 순서다.
type talliesJSON struct {
	Project string   `json:"project,omitempty"`
	Values  []string `json:"values"`
	Count   int      `json:"count"`
}

// statJSON은 -stat을 준 count의 줄에 붙는 요약이다. 값이 없는 묶음은 넷 모두 null이다.
type statJSON struct {
	Min    *float64 `json:"min"`
	Median *float64 `json:"median"`
	Max    *float64 `json:"max"`
	Total  *float64 `json:"total"`
}

func newStatJSON(t Tally) statJSON {
	s, ok := t.Summary()
	if !ok {
		return statJSON{}
	}
	return statJSON{&s[0], &s[1], &s[2], &s[3]}
}

// tallyStatJSON과 talliesStatJSON은 -stat을 준 count의 줄이다. JSON에서는 요약의 네 키가 count 뒤에 붙는다.
type tallyStatJSON struct {
	tallyJSON
	statJSON
}

type talliesStatJSON struct {
	talliesJSON
	statJSON
}

// statCells는 -stat을 준 count의 표에서 count 뒤에 붙는 네 칸이다. 값이 없는 묶음은 빈 칸이다.
func statCells(t Tally) []string {
	cells := make([]string, 4)
	if s, ok := t.Summary(); ok {
		for i, v := range s {
			cells[i] = strconv.FormatFloat(v, 'f', -1, 64)
		}
	}
	return cells
}

// ratioCells는 -ratio를 준 count의 표에서 count 뒤에 붙는 두 칸, 곧 조건에도 맞는 수와 count에 대한 백분율이다.
// 백분율은 -share처럼 정수로 반올림한다. count가 0인 묶음은 빈 칸이다.
func ratioCells(t Tally) []string {
	cell := ""
	if t.Count > 0 {
		cell = strconv.Itoa(int(math.Round(100*float64(t.Matches)/float64(t.Count)))) + "%"
	}
	return []string{strconv.Itoa(t.Matches), cell}
}

// typeJSON은 -json types의 원소, 곧 객체 종류 하나다. Links는 이 종류에서 나가는 링크다.
// 키는 늘 있고 빈 값은 [], {}, ""이다. 스키마 형의 YAML 태그와 JSON 계약이 엮이지 않게 따로 둔다.
type typeJSON struct {
	Type         string              `json:"type"`
	Table        string              `json:"table"`
	Key          string              `json:"key"`
	Properties   []string            `json:"properties"`
	Times        []string            `json:"times"`
	Numbers      []string            `json:"numbers"`
	Descriptions map[string]string   `json:"descriptions"`
	Segments     map[string][]string `json:"segments"`
	Derived      []derivedJSON       `json:"derived"`
	Durations    map[string]string   `json:"durations"`
	Links        []linkJSON          `json:"links"`
}

type derivedJSON struct {
	Name     string   `json:"name"`
	Of       string   `json:"of"`
	Agg      string   `json:"agg"`
	Property string   `json:"property"`
	Where    []string `json:"where"`
}

type linkJSON struct {
	Name   string `json:"name"`
	Column string `json:"column"`
	To     string `json:"to"`
}

// queryJSON과 actionJSON은 -json q, -json act의 원소다.
type queryJSON struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Params      map[string]string `json:"params"`
	Args        []string          `json:"args"`
}

type actionJSON struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	On          string   `json:"on"`
	When        []string `json:"when"`
	Command     string   `json:"command"`
	LatestPer   string   `json:"latest_per,omitempty"`
}

// list는 nil 슬라이스를 빈 슬라이스로 바꾼다. JSON에서 null 대신 []가 된다.
func list[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// dict는 nil 사전을 빈 사전으로 바꾼다. JSON에서 null 대신 {}가 된다.
func dict[V any](m map[string]V) map[string]V {
	if m == nil {
		return map[string]V{}
	}
	return m
}

func newTypesJSON(schema Schema) []typeJSON {
	var rows []typeJSON
	for _, typ := range schema.Types() {
		o := schema.Objects[typ]
		derived := []derivedJSON{}
		for _, d := range o.Derived {
			derived = append(derived, derivedJSON{d.Name, d.Of, d.Agg, d.Property, list(d.Where)})
		}
		links := []linkJSON{}
		for _, l := range schema.Links {
			if l.From == typ {
				links = append(links, linkJSON{l.Name, l.Column, l.To})
			}
		}
		rows = append(rows, typeJSON{typ, o.Table, o.Key, list(o.Properties), list(o.Times), list(o.Numbers),
			dict(o.Descriptions), dict(o.Segments), derived, dict(o.Durations), links})
	}
	return list(rows)
}

func writeJSON(out io.Writer, rows any) error {
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(rows)
}

// journal은 읽을 저널 하나다. project는 -C로 찾았을 때의 폴더 이름이다.
type journal struct {
	project string
	path    string
}

func journals(dbPath, all string) ([]journal, error) {
	switch {
	case dbPath != "" && all != "":
		return nil, errors.New("-d와 -C는 함께 쓸 수 없습니다")
	case dbPath != "":
		return []journal{{path: dbPath}}, nil
	case all == "":
		return nil, errors.New("-d로 저널 파일을, 또는 -C로 프로젝트들의 폴더를 알려 주세요")
	}
	paths, err := filepath.Glob(filepath.Join(all, "*", ".factory", "journal.db"))
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("%s 아래에 .factory/journal.db가 든 폴더가 없습니다", all)
	}
	var out []journal
	for _, p := range paths {
		out = append(out, journal{project: filepath.Base(filepath.Dir(filepath.Dir(p))), path: p})
	}
	return out, nil
}

// run은 명령 하나를 돌리고 결과를 out에, 사용법과 플래그 파서의 오류 줄을 stderr에 쓴다. 오류로 끝나도 그때까지 쓴 것은 out에 남는다.
// now는 조건의 상대 시각을 세는 기준이다. -C의 모든 저널이 같은 기준을 쓴다.
func run(args []string, out *bytes.Buffer, stderr *errOut, now time.Time) error {
	fs := flag.NewFlagSet("ontology", flag.ContinueOnError)
	schemaPath := fs.String("s", "schema.yaml", "스키마 파일")
	dbPath := fs.String("d", "", "software-factory의 저널 파일 (.factory/journal.db)")
	all := fs.String("C", "", "프로젝트 폴더들이 든 폴더")
	asJSON := &stderr.json
	fs.BoolVar(asJSON, "json", false, "list, show, count의 결과를 JSON 배열로")
	sum := fs.Bool("sum", false, "-C의 count에서 프로젝트별 수를 값별로 더한다")
	wide := fs.Bool("wide", false, "count에서 마지막 열의 값을 칸으로 펼친다")
	share := fs.Bool("share", false, "count에서 마지막 열의 값을 칸으로 펼치고 줄의 합과 그에 대한 백분율을 낸다")
	ratio := fs.String("ratio", "", "count에서 줄마다 이 조건에도 맞는 객체의 수와 count에 대한 백분율을 낸다")
	delta := fs.Bool("delta", false, "날, 주, 달로 묶은 count에서 줄마다 앞 묶음의 수를 뺀 값을 낸다")
	asCSV := fs.Bool("csv", false, "list와 count의 표를 CSV로")
	fail := fs.Bool("fail", false, "list와 count에서 결과가 하나라도 있으면 종료 코드 3으로 끝난다")
	stat := fs.String("stat", "", "count에서 줄마다 이 숫자 속성이나 두 시각 속성의 차이(settled_at-ended_at:h)의 최소, 중앙값, 최대, 합을 낸다")
	fs.SetOutput(stderr)
	// 표준 오류에 쓰지 못하면 알릴 곳이 없다. cli의 오류 줄과 같다.
	fs.Usage = func() { _, _ = fmt.Fprintln(stderr, usage) }
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.Arg(0) == "version" {
		return runVersion(fs, out)
	}
	if fs.Arg(0) == "lint" {
		return runLint(fs, out)
	}
	// 빈 -ratio는 주지 않은 것과 구별한다. 셸 변수가 빈 채로 넘어가면 비율 없는 count가 성공으로 끝나기 때문이다.
	emptyRatio := false
	fs.Visit(func(f *flag.Flag) { emptyRatio = emptyRatio || (f.Name == "ratio" && strings.TrimSpace(*ratio) == "") })
	if emptyRatio {
		return errors.New("-ratio에 조건을 적습니다 (예: -ratio 'reverted_at!=')")
	}
	schema, err := LoadSchema(*schemaPath)
	if err != nil {
		return err
	}
	if fs.Arg(0) == "q" {
		return runQuery(schema, args[:len(args)-fs.NArg()], fs.Args()[1:], *asJSON, out, stderr, now)
	}
	if fs.Arg(0) == "act" {
		return runAct(schema, fs, *dbPath, *all, out, now)
	}
	if fs.Arg(0) == "report" {
		var others []string
		fs.Visit(func(f *flag.Flag) {
			if f.Name != "s" && f.Name != "C" {
				others = append(others, "-"+f.Name)
			}
		})
		switch {
		case *all == "":
			return errors.New("report는 -C로 씁니다")
		case len(others) > 0:
			return fmt.Errorf("report에는 -s와 -C만 씁니다 (%s)", strings.Join(others, ", "))
		case fs.NArg() > 1:
			return errors.New("report는 인자를 받지 않습니다. 매개변수를 바꾸려면 q <이름> since=8w처럼 씁니다")
		}
		return runReport(schema, args[:len(args)-fs.NArg()], out, stderr, now)
	}
	if *asJSON && !slices.Contains([]string{"list", "show", "count", "types"}, fs.Arg(0)) {
		return errors.New("-json은 list, show, count, types와 이름 없는 q, act에만 씁니다")
	}
	if *sum && (*all == "" || fs.Arg(0) != "count") {
		return errors.New("-sum은 -C의 count에만 씁니다")
	}
	if *wide && (fs.Arg(0) != "count" || *asJSON || !strings.Contains(fs.Arg(2), ",")) {
		return errors.New("-wide는 열을 둘 이상 준 count의 표에만 씁니다 (-json과 함께 쓰지 않습니다)")
	}
	if *share && (fs.Arg(0) != "count" || *asJSON || *wide || !strings.Contains(fs.Arg(2), ",")) {
		return errors.New("-share는 열을 둘 이상 준 count의 표에만 씁니다 (-json, -wide와 함께 쓰지 않습니다)")
	}
	if *stat != "" && (fs.Arg(0) != "count" || *wide || *share) {
		return errors.New("-stat은 count에만 씁니다 (-wide, -share와 함께 쓰지 않습니다)")
	}
	if *ratio != "" && (fs.Arg(0) != "count" || *asJSON || *wide || *share || *stat != "") {
		return errors.New("-ratio는 count의 표에만 씁니다 (-json, -wide, -share, -stat과 함께 쓰지 않습니다)")
	}
	if *delta && (fs.Arg(0) != "count" || !strings.Contains(fs.Arg(2), ":") || *asJSON || *wide || *share || *stat != "" || *ratio != "") {
		return errors.New("-delta는 날, 주, 달로 묶은 열이 있는 count의 표에만 씁니다 (-json, -wide, -share, -stat, -ratio와 함께 쓰지 않습니다)")
	}
	if *asCSV && (*asJSON || (fs.Arg(0) != "list" && fs.Arg(0) != "count")) {
		return errors.New("-csv는 list와 count에만 씁니다 (-json과 함께 쓰지 않습니다)")
	}
	if *fail && fs.Arg(0) != "list" && fs.Arg(0) != "count" {
		return errors.New("-fail은 list와 count에만 씁니다")
	}
	if fs.NArg() == 1 && fs.Arg(0) == "types" && *asJSON {
		return writeJSON(out, newTypesJSON(schema))
	}
	if fs.NArg() == 1 && fs.Arg(0) == "types" {
		for _, typ := range schema.Types() {
			o := schema.Objects[typ]
			fmt.Fprintf(out, "%s\t%s.%s\t%s\n", typ, o.Table, o.Key, strings.Join(o.Properties, ", "))
			for _, c := range o.fields() {
				if text, ok := o.Descriptions[c]; ok {
					fmt.Fprintf(out, "  %s: %s\n", c, text)
				}
			}
			for _, name := range slices.Sorted(maps.Keys(o.Segments)) {
				fmt.Fprintf(out, "  @%s: %s\n", name, strings.Join(o.Segments[name], " "))
			}
		}
		for _, l := range schema.Links {
			fmt.Fprintf(out, "%s --%s--> %s\n", l.From, l.Name, l.To)
		}
		// 파생 속성은 링크로 정의하므로 링크 뒤에 적는다.
		for _, typ := range schema.Types() {
			for _, d := range schema.Objects[typ].Derived {
				of := d.Of
				if d.Property != "" {
					of += "." + d.Property
				}
				line := fmt.Sprintf("%s.%s = %s(%s)", typ, d.Name, d.Agg, of)
				if len(d.Where) > 0 {
					line += " where " + strings.Join(d.Where, " ")
				}
				fmt.Fprintln(out, line)
			}
			o := schema.Objects[typ]
			for _, name := range slices.Sorted(maps.Keys(o.Durations)) {
				fmt.Fprintf(out, "%s.%s = %s\n", typ, name, o.Durations[name])
			}
		}
		return nil
	}
	targets, err := journals(*dbPath, *all)
	if err != nil {
		fs.Usage()
		return err
	}
	// 여러 프로젝트를 볼 때는 줄마다 프로젝트 이름을 앞에 붙인다.
	prefix := func(j journal) string {
		if j.project == "" {
			return ""
		}
		return j.project + "\t"
	}
	var csvOut *csv.Writer
	if *asCSV {
		csvOut = csv.NewWriter(out)
		// 오류로 끝나도 그때까지 쓴 줄을 남긴다. 탭 표와 같다.
		defer csvOut.Flush()
	}
	// sheet는 o의 열 names에 든 values다. -csv에서는 글자 칸(시각 속성, 숫자 속성, 파생 속성이 아닌 칸)을 csvText로 바꾼다.
	// 탭 표에서는 값 그대로다. 늘 새 슬라이스를 돌려준다.
	sheet := func(o Object, names, values []string) []string {
		if csvOut == nil {
			return slices.Clone(values)
		}
		return csvText(values, func(i int) bool {
			return !slices.Contains(o.Times, names[i]) && !slices.Contains(o.numeric(), names[i])
		})
	}
	// lead는 list와 count의 줄 앞에 붙는 프로젝트 칸이다. 폴더 이름이라 글자 칸이다.
	lead := func(j journal) []string {
		if j.project == "" {
			return nil
		}
		if csvOut != nil {
			return csvText([]string{j.project}, func(int) bool { return true })
		}
		return []string{j.project}
	}
	// row는 list와 count의 표 한 줄을 쓴다. 두 형식이 같은 칸 목록을 받는다. -csv는 값을 CSV로 쓴다.
	// 탭 표는 raw(머리줄, key, project)를 그대로, cells만 oneLine을 거쳐 쓴다. v0.6의 탭 표와 같은 바이트다.
	// 찍힌 key로 show를 하고 찍힌 project로 폴더를 찾기 때문이다.
	row := func(raw, cells []string) {
		if csvOut != nil {
			// out은 bytes.Buffer라 쓰기 오류가 나지 않는다(Write의 err는 늘 nil). 남은 줄은 위의 defer가 쓴다.
			_ = csvOut.Write(slices.Concat(raw, cells))
			return
		}
		fmt.Fprintln(out, strings.Join(slices.Concat(raw, oneLine(cells)), "\t"))
	}

	switch {
	case fs.NArg() == 1 && fs.Arg(0) == "check":
		var failed error
		for _, j := range targets {
			var notices []string
			err := each(j, schema, now, func(store *Store) error {
				problems := store.Check()
				found, err := store.Notices()
				notices = found
				return errors.Join(problems, err)
			})
			// 알림은 종료 코드를 바꾸지 않는다. 오류가 있어도 먼저 찍는다.
			for _, n := range notices {
				fmt.Fprintln(out, prefix(j)+"알림: "+n)
			}
			if err != nil {
				failed = errors.Join(failed, fmt.Errorf("%s: %w", j.path, err))
				continue
			}
			fmt.Fprintln(out, prefix(j)+"스키마와 저널이 맞습니다")
		}
		return failed
	case fs.NArg() >= 2 && fs.Arg(0) == "list":
		o := schema.Objects[fs.Arg(1)]
		header := append([]string{"key"}, o.Properties...)
		if *all != "" {
			header = append([]string{"project"}, header...)
		}
		if !*asJSON {
			row(header, nil)
		}
		rows := []objectJSON{}
		found := 0
		for _, j := range targets {
			err := each(j, schema, now, func(store *Store) error {
				items, err := store.List(fs.Arg(1), fs.Args()[2:]...)
				found += len(items)
				for _, in := range items {
					if *asJSON {
						rows = append(rows, newObjectJSON(j, o, in))
						continue
					}
					cells := sheet(o, o.Columns(), append([]string{in.Key}, in.Values...))
					row(append(lead(j), cells[0]), cells[1:])
				}
				return err
			})
			if err != nil {
				return fmt.Errorf("%s: %w", j.path, err)
			}
		}
		if *asJSON {
			if err := writeJSON(out, rows); err != nil {
				return err
			}
		}
		return foundOrNil(*fail, found)
	case fs.NArg() >= 3 && fs.Arg(0) == "count":
		columns := strings.Split(fs.Arg(2), ",")
		o := schema.Objects[fs.Arg(1)]
		// names는 열의 이름이다. started_at:week의 묶음 단위를 뗀다.
		names := make([]string, len(columns))
		for i, c := range columns {
			names[i], _, _ = strings.Cut(c, ":")
		}
		var head []string
		if *all != "" && !*sum {
			head = []string{"project"}
		}
		spreads := *wide || *share
		if !*asJSON && !spreads {
			line := slices.Concat(head, columns, []string{"count"})
			if *stat != "" {
				line = append(line, "min", "median", "max", "total")
			}
			if *ratio != "" {
				line = append(line, "match", "ratio")
			}
			if *delta {
				line = append(line, "delta")
			}
			row(line, nil)
		}
		rows := []any{}
		// 펼친 표는 칸이 될 값을 모든 저널에서 모은 뒤에 찍는다.
		type counts struct {
			j       journal
			tallies []Tally
		}
		var spreading []counts
		emit := func(j journal, counted Counted) {
			if spreads {
				spreading = append(spreading, counts{j, counted.Tallies()})
				return
			}
			tallies := counted.Tallies()
			deltas := counted.Deltas(tallies)
			for i, t := range tallies {
				switch {
				case !*asJSON:
					line := append(sheet(o, names, t.Values), strconv.Itoa(t.Count))
					if *stat != "" {
						line = append(line, statCells(t)...)
					}
					if *ratio != "" {
						line = append(line, ratioCells(t)...)
					}
					if *delta {
						line = append(line, deltas[i])
					}
					row(lead(j), line)
				case len(t.Values) == 1 && *stat != "":
					rows = append(rows, tallyStatJSON{tallyJSON{j.project, t.Values[0], t.Count}, newStatJSON(t)})
				case len(t.Values) == 1:
					rows = append(rows, tallyJSON{Project: j.project, Value: t.Values[0], Count: t.Count})
				case *stat != "":
					rows = append(rows, talliesStatJSON{talliesJSON{j.project, t.Values, t.Count}, newStatJSON(t)})
				default:
					rows = append(rows, talliesJSON{Project: j.project, Values: t.Values, Count: t.Count})
				}
			}
		}
		var summed Counted
		found := 0
		for _, j := range targets {
			err := each(j, schema, now, func(store *Store) error {
				measure := func() (Counted, error) { return store.Measure(fs.Arg(1), fs.Arg(2), *stat, fs.Args()[3:]...) }
				if *ratio != "" {
					measure = func() (Counted, error) { return store.Ratio(fs.Arg(1), fs.Arg(2), *ratio, fs.Args()[3:]...) }
				}
				counted, err := measure()
				if err != nil {
					return err
				}
				// -ratio와 함께면 결과는 분자(match)다. 분모만 있는 줄은 "있음"이 아니다.
				for _, t := range counted.tallies {
					if *ratio != "" {
						found += t.Matches
					} else {
						found += t.Count
					}
				}
				if *sum {
					summed.Add(counted)
				} else {
					emit(j, counted)
				}
				return nil
			})
			if err != nil {
				return fmt.Errorf("%s: %w", j.path, err)
			}
		}
		// 합친 수는 모든 저널을 읽은 뒤에 낸다. 중간에 오류가 나면 일부만 더한 수를 내지 않는다.
		if *sum {
			emit(journal{}, summed)
		}
		if *asJSON {
			if err := writeJSON(out, rows); err != nil {
				return err
			}
			return foundOrNil(*fail, found)
		}
		if spreads {
			var heads []string
			for _, c := range spreading {
				for _, t := range c.tallies {
					heads = append(heads, t.Values[len(columns)-1])
				}
			}
			slices.Sort(heads)
			heads = slices.Compact(heads)
			lay, total := spread, []string{}
			if *share {
				// 합은 나머지 열 바로 뒤, 값의 칸보다 앞이라서 값이 total이라는 글자여도 자리로 구별된다.
				lay, total = shares, []string{"total"}
			}
			last := len(columns) - 1
			row(slices.Concat(head, columns[:last], total), sheet(o, slices.Repeat(names[last:], len(heads)), heads))
			for _, c := range spreading {
				for _, line := range lay(c.tallies, heads) {
					row(lead(c.j), slices.Concat(sheet(o, names[:last], line[:last]), line[last:]))
				}
			}
		}
		return foundOrNil(*fail, found)
	case fs.NArg() == 3 && fs.Arg(0) == "show":
		if *all != "" {
			return errors.New("show는 -d로 저널 하나를 정해서 씁니다")
		}
		return each(targets[0], schema, now, func(store *Store) error {
			in, related, err := store.Show(fs.Arg(1), fs.Arg(2))
			if err != nil {
				return err
			}
			if *asJSON {
				row := newObjectJSON(targets[0], schema.Objects[fs.Arg(1)], in)
				row.Links = append([]Related{}, related...)
				return writeJSON(out, []objectJSON{row})
			}
			fmt.Fprintf(out, "%s %s\n", fs.Arg(1), in.Key)
			for i, p := range schema.Objects[fs.Arg(1)].Properties {
				fmt.Fprintf(out, "  %s: %s\n", p, in.Values[i])
			}
			for _, r := range related {
				arrow := "<--"
				if r.Out {
					arrow = "-->"
				}
				fmt.Fprintf(out, "  %s %s %s: %s\n", arrow, r.Link, r.Type, strings.Join(r.Keys, ", "))
			}
			return nil
		})
	default:
		fs.Usage()
		return fmt.Errorf("명령 %q를 모릅니다", strings.Join(fs.Args(), " "))
	}
}

// runVersion은 빌드 판과 JSON 계약의 판 번호를 낸다. 스키마와 저널을 읽지 않는다.
func runVersion(fs *flag.FlagSet, out *bytes.Buffer) error {
	var others []string
	fs.Visit(func(f *flag.Flag) {
		if f.Name != "s" && f.Name != "json" {
			others = append(others, "-"+f.Name)
		}
	})
	switch {
	case len(others) > 0:
		return fmt.Errorf("version에는 -json만 씁니다 (%s)", strings.Join(others, ", "))
	case fs.NArg() > 1:
		return errors.New("version은 인자를 받지 않습니다")
	}
	build := "(devel)"
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		build = info.Main.Version
	}
	if fs.Lookup("json").Value.String() == "true" {
		enc := json.NewEncoder(out)
		enc.SetEscapeHTML(false)
		return enc.Encode(struct {
			Version  string `json:"version"`
			Contract int    `json:"json_contract"`
		}{build, jsonContract})
	}
	fmt.Fprintf(out, "ontology %s json_contract=%d\n", build, jsonContract)
	return nil
}

// foundOrNil은 -fail을 주었고 객체가 하나라도 있으면 errFound다.
// runLint는 지금 폴더의 정의 집합을 검사함. 정의가 잘못됐으면 defs.Problems를 돌려줌.
func runLint(fs *flag.FlagSet, out *bytes.Buffer) error {
	var others []string
	fs.Visit(func(f *flag.Flag) { others = append(others, "-"+f.Name) })
	if len(others) > 0 {
		return fmt.Errorf("lint에는 플래그를 쓰지 않습니다 (%s)", strings.Join(others, ", "))
	}
	if fs.NArg() != 2 || fs.Arg(1) != "types" {
		return errors.New("lint types로 씁니다")
	}
	v, err := defs.NewValidator(definitionSchema)
	if err != nil {
		return err
	}
	set, err := v.LoadSet(os.DirFS("."))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "객체 유형 %d개, 링크 유형 %d개 통과\n", len(set.Objects), len(set.Links))
	return err
}

func foundOrNil(fail bool, found int) error {
	if fail && found > 0 {
		return errFound
	}
	return nil
}

// runQuery는 저장된 질의를 다룬다. 이름이 없으면 질의마다 이름, 설명, 인자를 한 줄로 찍는다. asJSON이면 JSON 배열이다.
// 이름이 있으면 명령줄의 옵션(flags) 뒤에 매개변수를 바꾼 인자를 붙여 run을 다시 부른다. 손으로 친 명령과 같은 출력과 오류다.
func runQuery(schema Schema, flags, rest []string, asJSON bool, out *bytes.Buffer, stderr *errOut, now time.Time) error {
	if len(rest) == 0 && asJSON {
		rows := []queryJSON{}
		for _, q := range schema.Queries {
			rows = append(rows, queryJSON{q.Name, q.Description, dict(q.Params), list(q.Args)})
		}
		return writeJSON(out, rows)
	}
	if len(rest) == 0 {
		for _, q := range schema.Queries {
			fmt.Fprintf(out, "%s\t%s\t%s\n", q.Name, q.Description, strings.Join(q.Args, " "))
		}
		return nil
	}
	i := slices.IndexFunc(schema.Queries, func(q Query) bool { return q.Name == rest[0] })
	if i < 0 {
		names := make([]string, len(schema.Queries))
		for j, q := range schema.Queries {
			names[j] = q.Name
		}
		return fmt.Errorf("저장된 질의 %q가 없습니다 (%s)", rest[0], strings.Join(names, ", "))
	}
	expanded, err := schema.Queries[i].expand(rest[1:])
	if err != nil {
		return err
	}
	return run(slices.Concat(flags, expanded), out, stderr, now)
}

// runAct는 액션을 다룬다. 이름이 없으면 액션마다 이름, 종류, 설명, 조건, 명령 틀을 한 줄로 찍는다. -json이면 JSON 배열이다.
// 이름이 있으면 그 액션의 조건과 덧붙인 조건에 모두 맞는 객체마다 key와 채운 명령 줄을 찍는다. 명령은 실행하지 않는다.
func runAct(schema Schema, fs *flag.FlagSet, dbPath, all string, out *bytes.Buffer, now time.Time) error {
	var others []string
	asJSON := false
	fs.Visit(func(f *flag.Flag) {
		switch {
		case f.Name == "json" && fs.NArg() == 1:
			asJSON = f.Value.String() == "true"
		case f.Name != "s" && f.Name != "d" && f.Name != "C":
			others = append(others, "-"+f.Name)
		}
	})
	if len(others) > 0 {
		return fmt.Errorf("act에는 -s, -d, -C만 씁니다. 이름 없는 act는 -json도 받습니다 (%s)", strings.Join(others, ", "))
	}
	if asJSON {
		rows := []actionJSON{}
		for _, a := range schema.Actions {
			rows = append(rows, actionJSON{a.Name, a.Description, a.On, list(a.When), a.Command, a.LatestPer})
		}
		return writeJSON(out, rows)
	}
	if fs.NArg() == 1 {
		for _, a := range schema.Actions {
			fmt.Fprintf(out, "%s\t%s\t%s\t%s\t%s\n", a.Name, a.On, a.Description, strings.Join(a.When, " "), a.Command)
		}
		return nil
	}
	i := slices.IndexFunc(schema.Actions, func(a Action) bool { return a.Name == fs.Arg(1) })
	if i < 0 {
		names := make([]string, len(schema.Actions))
		for j, a := range schema.Actions {
			names[j] = a.Name
		}
		return fmt.Errorf("액션 %q가 없습니다 (%s)", fs.Arg(1), strings.Join(names, ", "))
	}
	a := schema.Actions[i]
	targets, err := journals(dbPath, all)
	if err != nil {
		return err
	}
	header := "key\tcommand"
	if all != "" {
		header = "project\t" + header
	}
	fmt.Fprintln(out, header)
	o := schema.Objects[a.On]
	for _, j := range targets {
		err := each(j, schema, now, func(store *Store) error {
			items, err := store.List(a.On, slices.Concat(a.When, fs.Args()[2:])...)
			if err == nil && a.LatestPer != "" {
				items, err = latestOnly(store, a.On, o, a.LatestPer, items)
			}
			for _, in := range items {
				if why := skipped(a, o, j.project, in); why != "" {
					where := ""
					if j.project != "" {
						where = fmt.Sprintf("프로젝트 %q, ", j.project)
					}
					// 알림을 쓰지 못하면 건너뛴 사실이 사라지므로 오류로 끝낸다.
					if _, werr := fmt.Fprintf(notices, "알림: 액션 %s: %s%s %q: %s 건너뜁니다\n", a.Name, where, a.On, in.Key, why); werr != nil {
						return errors.Join(err, werr)
					}
					continue
				}
				lead := ""
				if j.project != "" {
					lead = j.project + "\t"
				}
				fmt.Fprintln(out, lead+in.Key+"\t"+a.Fill(o, in))
			}
			return err
		})
		if err != nil {
			return fmt.Errorf("%s: %w", j.path, err)
		}
	}
	return nil
}

// skipped는 act가 이 객체의 명령 줄을 내지 않는 까닭이다. 없으면 빈 글자다.
// key, project, 채울 값에 제어 문자(탭, 줄바꿈 등)가 들면 표의 칸이 밀리거나 줄이 나뉘어 cut이나 awk로 고른 칸이 값 안의 글자가 된다.
// 채울 값이 -로 시작하면 shellQuote로 감싸도 명령이 옵션으로 읽는다.
// latestOnly는 items 가운데 per 값이 같은 kind 객체들 중 key가 가장 큰 것만 남긴다.
// key는 정수끼리는 수로, 글자끼리는 사전순으로 견주고, 정수가 글자보다 앞이다. per 값이 빈 객체는 묶지 않고 각각 둔다.
func latestOnly(store *Store, kind string, o Object, per string, items []Instance) ([]Instance, error) {
	all, err := store.List(kind)
	if err != nil {
		return nil, err
	}
	later := func(a, b string) bool {
		x, errX := strconv.ParseInt(a, 10, 64)
		y, errY := strconv.ParseInt(b, 10, 64)
		switch {
		case errX == nil && errY == nil:
			return x > y
		case (errX == nil) != (errY == nil):
			return errY == nil // 글자 key가 정수 key보다 뒤다
		}
		return a > b
	}
	latest := map[string]string{}
	for _, in := range all {
		g := in.value(o, per)
		if k, ok := latest[g]; g != "" && (!ok || later(in.Key, k)) {
			latest[g] = in.Key
		}
	}
	return slices.DeleteFunc(items, func(in Instance) bool {
		g := in.value(o, per)
		return g != "" && latest[g] != in.Key
	}), nil
}

func skipped(a Action, o Object, project string, in Instance) string {
	control := func(v string) bool { return strings.ContainsFunc(v, unicode.IsControl) }
	switch {
	case control(project):
		return "project에 제어 문자가 있어"
	case control(in.Key):
		return "key에 제어 문자가 있어"
	}
	for _, m := range placeholder.FindAllStringSubmatch(a.Command, -1) {
		v := in.value(o, m[1])
		if control(v) {
			return m[0] + "의 값에 제어 문자가 있어"
		}
		if strings.HasPrefix(v, "-") {
			return m[0] + "의 값이 -로 시작해"
		}
	}
	return ""
}

// runReport는 저장된 질의마다 "# 이름: 설명" 줄을 찍고 기본 매개변수로 q <이름>처럼 돌린다. 질의 사이에 빈 줄 하나를 둔다.
// 질의 하나가 오류로 끝나면 거기서 멈춘다. 그때까지 쓴 것은 out에 남는다.
func runReport(schema Schema, flags []string, out *bytes.Buffer, stderr *errOut, now time.Time) error {
	for i, q := range schema.Queries {
		if i > 0 {
			fmt.Fprintln(out)
		}
		fmt.Fprintf(out, "# %s: %s\n", q.Name, q.Description)
		expanded, err := q.expand(nil)
		if err == nil {
			err = run(slices.Concat(flags, expanded), out, stderr, now)
		}
		if err != nil {
			return fmt.Errorf("질의 %s: %w", q.Name, err)
		}
	}
	return nil
}

// each는 저널 하나를 열어 fn을 돌리고 닫는다.
func each(j journal, schema Schema, now time.Time, fn func(*Store) error) (err error) {
	store, err := OpenStore(j.path, schema, now)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	return fn(store)
}

// csvText는 -csv의 글자 칸 values에서 =, +, -, @, 탭, CR로 시작하는 값 앞에 '를 붙인 사본이다. isText(i)가 거짓인 칸은 그대로다.
// 스프레드시트가 그런 칸을 수식으로 읽어 저널에 적힌 글자(=HYPERLINK(...))가 실행되기 때문이다. OWASP CSV Injection의 권고다.
func csvText(values []string, isText func(i int) bool) []string {
	out := slices.Clone(values)
	for i, v := range out {
		if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) && isText(i) {
			out[i] = "'" + v
		}
	}
	return out
}

// oneLine은 표로 찍을 때 줄이 깨지지 않게 줄바꿈과 탭을 공백으로 바꾼다.
func oneLine(values []string) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = strings.Join(strings.Fields(v), " ")
	}
	return out
}

// cli는 명령 하나를 돌려 결과를 stdout에, 오류를 stderr에 쓰고 종료 코드를 돌려준다.
func cli(args []string, stdout, stderr io.Writer, now time.Time) int {
	var out bytes.Buffer
	diag := &errOut{w: stderr}
	err := run(args, &out, diag, now)
	if _, werr := stdout.Write(out.Bytes()); werr != nil {
		err = errors.Join(err, werr)
	}
	code := exitCode(err)
	if code != 1 {
		return code
	}
	// 표준 오류에 쓰지 못하면 알릴 곳이 없다. 종료 코드는 그대로 1이다.
	if diag.json {
		enc := json.NewEncoder(stderr)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(map[string]string{"error": err.Error()})
		return code
	}
	_, _ = fmt.Fprintln(stderr, "오류:", err)
	return code
}

func main() {
	os.Exit(cli(os.Args[1:], os.Stdout, os.Stderr, time.Now()))
}
