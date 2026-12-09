// ontology: software-factory의 저널을 객체와 링크로 읽는다. 읽기만 한다.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const usage = `사용법: ontology [-s schema.yaml] (-d <저널 파일> | -C <프로젝트들의 폴더>) <명령>
  check                             스키마의 표와 열이 저널에 있는지 확인
  types                             객체 종류와 링크 (저널 없이도 된다)
  list <종류> [속성=값 ...]         그 종류의 객체. 조건을 주면 모두 맞는 것만
  count <종류> <열> [속성=값 ...]   조건에 맞는 객체를 그 열의 값별로 센 수. 많은 값부터
  show <종류> <key>                 객체 하나의 속성과, 링크로 이어진 객체 (-d만)

-C를 주면 그 폴더 바로 아래 폴더들의 .factory/journal.db를 모두 읽고, 어느 프로젝트의 것인지 함께 보여 준다. count는 프로젝트별로 센다.`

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

// run은 명령 하나를 돌리고 결과를 out에 쓴다. 오류로 끝나도 그때까지 쓴 것은 out에 남는다.
func run(args []string, out *bytes.Buffer) error {
	fs := flag.NewFlagSet("ontology", flag.ContinueOnError)
	schemaPath := fs.String("s", "schema.yaml", "스키마 파일")
	dbPath := fs.String("d", "", "software-factory의 저널 파일 (.factory/journal.db)")
	all := fs.String("C", "", "프로젝트 폴더들이 든 폴더")
	fs.Usage = func() { fmt.Fprintln(os.Stderr, usage) }
	if err := fs.Parse(args); err != nil {
		return err
	}
	schema, err := LoadSchema(*schemaPath)
	if err != nil {
		return err
	}
	if fs.NArg() == 1 && fs.Arg(0) == "types" {
		for _, typ := range schema.Types() {
			o := schema.Objects[typ]
			fmt.Fprintf(out, "%s\t%s.%s\t%s\n", typ, o.Table, o.Key, strings.Join(o.Properties, ", "))
		}
		for _, l := range schema.Links {
			fmt.Fprintf(out, "%s --%s--> %s\n", l.From, l.Name, l.To)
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
		if *all == "" {
			return ""
		}
		return j.project + "\t"
	}

	switch {
	case fs.NArg() == 1 && fs.Arg(0) == "check":
		var failed error
		for _, j := range targets {
			err := each(j, schema, func(store *Store) error { return store.Check() })
			if err != nil {
				failed = errors.Join(failed, fmt.Errorf("%s: %w", j.path, err))
				continue
			}
			fmt.Fprintln(out, prefix(j)+"스키마와 저널이 맞습니다")
		}
		return failed
	case fs.NArg() >= 2 && fs.Arg(0) == "list":
		header := "key\t" + strings.Join(schema.Objects[fs.Arg(1)].Properties, "\t")
		if *all != "" {
			header = "project\t" + header
		}
		fmt.Fprintln(out, header)
		for _, j := range targets {
			err := each(j, schema, func(store *Store) error {
				items, err := store.List(fs.Arg(1), fs.Args()[2:]...)
				for _, in := range items {
					fmt.Fprintln(out, prefix(j)+in.Key+"\t"+strings.Join(oneLine(in.Values), "\t"))
				}
				return err
			})
			if err != nil {
				return fmt.Errorf("%s: %w", j.path, err)
			}
		}
		return nil
	case fs.NArg() >= 3 && fs.Arg(0) == "count":
		header := fs.Arg(2) + "\tcount"
		if *all != "" {
			header = "project\t" + header
		}
		fmt.Fprintln(out, header)
		for _, j := range targets {
			err := each(j, schema, func(store *Store) error {
				tallies, err := store.Count(fs.Arg(1), fs.Arg(2), fs.Args()[3:]...)
				for _, t := range tallies {
					fmt.Fprintln(out, prefix(j)+strings.Join(oneLine([]string{t.Value, strconv.Itoa(t.Count)}), "\t"))
				}
				return err
			})
			if err != nil {
				return fmt.Errorf("%s: %w", j.path, err)
			}
		}
		return nil
	case fs.NArg() == 3 && fs.Arg(0) == "show":
		if *all != "" {
			return errors.New("show는 -d로 저널 하나를 정해서 씁니다")
		}
		return each(targets[0], schema, func(store *Store) error {
			in, related, err := store.Show(fs.Arg(1), fs.Arg(2))
			if err != nil {
				return err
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

// each는 저널 하나를 열어 fn을 돌리고 닫는다.
func each(j journal, schema Schema, fn func(*Store) error) (err error) {
	store, err := OpenStore(j.path, schema)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	return fn(store)
}

// oneLine은 표로 찍을 때 줄이 깨지지 않게 줄바꿈과 탭을 공백으로 바꾼다.
func oneLine(values []string) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = strings.Join(strings.Fields(v), " ")
	}
	return out
}

func main() {
	var out bytes.Buffer
	err := run(os.Args[1:], &out)
	if _, werr := os.Stdout.Write(out.Bytes()); werr != nil {
		err = errors.Join(err, werr)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "오류:", err)
		os.Exit(1)
	}
}
