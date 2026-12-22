package main

import (
	"bytes"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"ontology/defs"
)

//go:embed schema/ontology.v1.json
var definitionSchema []byte

//go:embed schema/action_type.v1.json
var actionSchema []byte

// runLint는 지금 폴더의 정의 집합을 검사함. 정의가 잘못됐으면 defs.Problems를 돌려줌.
func runLint(global *flag.FlagSet, out *bytes.Buffer, stderr io.Writer) error {
	var before []string
	global.Visit(func(f *flag.Flag) { before = append(before, "-"+f.Name) })
	if len(before) > 0 {
		return fmt.Errorf("lint 앞에는 플래그를 쓰지 않습니다 (%s)", strings.Join(before, ", "))
	}
	switch global.Arg(1) {
	case "types":
		return lintTypes(global.Args()[2:], out)
	case "actions":
		return lintActions(global.Args()[2:], out, stderr)
	}
	return errors.New("lint types 또는 lint actions로 씁니다")
}

func lintTypes(args []string, out *bytes.Buffer) error {
	if len(args) > 0 {
		return fmt.Errorf("lint types는 인자를 받지 않습니다 (%s)", strings.Join(args, " "))
	}
	set, err := loadTypes()
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "객체 유형 %d개, 링크 유형 %d개 통과\n", len(set.Objects), len(set.Links))
	return err
}

func lintActions(args []string, out *bytes.Buffer, stderr io.Writer) error {
	fs := flag.NewFlagSet("lint actions", flag.ContinueOnError)
	handlersPath := fs.String("handlers", "", "bot-guard 핸들러 목록 파일")
	botsDir := fs.String("bots", "", "<봇 id>/bot.yaml이 든 폴더")
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("lint actions는 인자를 받지 않습니다 (%s)", strings.Join(fs.Args(), " "))
	}
	// 빈 경로를 준 것은 주지 않은 것과 다름. 빈 셸 변수 때문에 대조가 빠지지 않게 함.
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })

	actions, err := loadActions()
	if err != nil {
		return err
	}
	var problems defs.Problems
	var skipped []string
	if given["handlers"] {
		data, err := os.ReadFile(*handlersPath)
		if err != nil {
			return err
		}
		handlers, err := defs.ReadHandlers(data)
		if err != nil {
			return fmt.Errorf("%s: %w", *handlersPath, err)
		}
		problems = append(problems, defs.CheckHandlers(actions, handlers)...)
	} else {
		skipped = append(skipped, "핸들러 목록(-handlers)")
	}
	if given["bots"] {
		bots, err := defs.ReadBots(os.DirFS(*botsDir))
		if err != nil {
			return fmt.Errorf("%s: %w", *botsDir, err)
		}
		problems = append(problems, defs.CheckBots(actions, bots)...)
	} else {
		skipped = append(skipped, "봇 정의(-bots)")
	}
	if len(problems) > 0 {
		return problems
	}

	for _, id := range slices.Sorted(maps.Keys(actions)) {
		fmt.Fprintf(out, "%s %s\n", id, actions[id].Version)
	}
	fmt.Fprintf(out, "액션 유형 %d개 통과\n", len(actions))
	if len(skipped) > 0 {
		fmt.Fprintf(out, "대조하지 않음: %s\n", strings.Join(skipped, ", "))
	}
	return nil
}

func loadTypes() (defs.Set, error) {
	v, err := defs.NewValidator(definitionSchema)
	if err != nil {
		return defs.Set{}, err
	}
	return v.LoadSet(os.DirFS("."))
}

func loadActions() (map[string]defs.Action, error) {
	set, err := loadTypes()
	if err != nil {
		return nil, err
	}
	v, err := defs.NewValidator(actionSchema)
	if err != nil {
		return nil, err
	}
	return v.LoadActions(os.DirFS("."), set)
}
