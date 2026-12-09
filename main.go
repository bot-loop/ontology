// ontology: software-factory의 저널을 객체와 링크로 읽는다. 읽기만 한다.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
)

const usage = `사용법: ontology [-s schema.yaml] -d <저널 파일> <명령>
  check               스키마의 표와 열이 저널에 있는지 확인
  types               객체 종류와 링크
  list <종류> [속성=값 ...]   그 종류의 객체. 조건을 주면 모두 맞는 것만
  show <종류> <key>   객체 하나의 속성과, 링크로 이어진 객체`

func run(args []string) (err error) {
	fs := flag.NewFlagSet("ontology", flag.ContinueOnError)
	schemaPath := fs.String("s", "schema.yaml", "스키마 파일")
	dbPath := fs.String("d", "", "software-factory의 저널 파일 (.factory/journal.db)")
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
			fmt.Printf("%s\t%s.%s\t%s\n", typ, o.Table, o.Key, strings.Join(o.Properties, ", "))
		}
		for _, l := range schema.Links {
			fmt.Printf("%s --%s--> %s\n", l.From, l.Name, l.To)
		}
		return nil
	}
	if *dbPath == "" {
		fs.Usage()
		return errors.New("-d로 저널 파일을 알려 주세요")
	}
	store, err := OpenStore(*dbPath, schema)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, store.Close()) }()

	switch {
	case fs.NArg() == 1 && fs.Arg(0) == "check":
		if err := store.Check(); err != nil {
			return err
		}
		fmt.Println("스키마와 저널이 맞습니다")
		return nil
	case fs.NArg() >= 2 && fs.Arg(0) == "list":
		items, err := store.List(fs.Arg(1), fs.Args()[2:]...)
		if err != nil {
			return err
		}
		fmt.Println("key\t" + strings.Join(schema.Objects[fs.Arg(1)].Properties, "\t"))
		for _, in := range items {
			fmt.Println(in.Key + "\t" + strings.Join(oneLine(in.Values), "\t"))
		}
		return nil
	case fs.NArg() == 3 && fs.Arg(0) == "show":
		in, related, err := store.Show(fs.Arg(1), fs.Arg(2))
		if err != nil {
			return err
		}
		fmt.Printf("%s %s\n", fs.Arg(1), in.Key)
		for i, p := range schema.Objects[fs.Arg(1)].Properties {
			fmt.Printf("  %s: %s\n", p, in.Values[i])
		}
		for _, r := range related {
			arrow := "<--"
			if r.Out {
				arrow = "-->"
			}
			fmt.Printf("  %s %s %s: %s\n", arrow, r.Link, r.Type, strings.Join(r.Keys, ", "))
		}
		return nil
	default:
		fs.Usage()
		return fmt.Errorf("명령 %q를 모릅니다", strings.Join(fs.Args(), " "))
	}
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
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "오류:", err)
		os.Exit(1)
	}
}
