package main

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Object는 객체 종류 하나다. 표의 행을 Key 열의 값으로 묶어 객체로 본다.
type Object struct {
	Table      string   `yaml:"table"`
	Key        string   `yaml:"key"`
	Properties []string `yaml:"properties"`
	Times      []string `yaml:"times"`   // 밀리초 시각으로 읽을 속성
	Numbers    []string `yaml:"numbers"` // 정수로 견줄 속성. 저장소에서 정수로 선언된 열이어야 한다
	// Descriptions는 key와 속성의 뜻을 적은 한 줄 글이다. 단위가 있는 속성은 단위를 이 글에 적는다.
	Descriptions map[string]string `yaml:"descriptions"`
}

// Columns는 조건과 집계에 쓸 수 있는 열, 곧 key와 속성이다. 이 이름만 SQL에 들어간다.
func (o Object) Columns() []string {
	return append([]string{o.Key}, o.Properties...)
}

// Link는 From 객체의 Column 값이 To 객체의 key라는 뜻이다.
type Link struct {
	Name   string `yaml:"name"`
	From   string `yaml:"from"`
	Column string `yaml:"column"`
	To     string `yaml:"to"`
}

// Schema는 저장소의 표를 객체와 링크로 읽는 방법이다.
type Schema struct {
	Objects map[string]Object `yaml:"objects"`
	Links   []Link            `yaml:"links"`
}

// 스키마의 이름은 SQL에 그대로 들어가므로 이 모양만 받는다.
var ident = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// LoadSchema는 스키마 파일을 읽고 이름과 참조가 맞는지 확인한다.
func LoadSchema(path string) (Schema, error) {
	var s Schema
	f, err := os.Open(path)
	if err != nil {
		return s, err
	}
	defer func() { _ = f.Close() }() // 읽기만 한 파일
	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	if err := dec.Decode(&s); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	return s, s.validate()
}

func (s Schema) validate() error {
	if len(s.Objects) == 0 {
		return fmt.Errorf("objects가 비어 있습니다")
	}
	for name, o := range s.Objects {
		for _, id := range append([]string{name, o.Table, o.Key}, o.Properties...) {
			if !ident.MatchString(id) {
				return fmt.Errorf("객체 %s: 이름 %q는 쓸 수 없습니다 (소문자, 숫자, _)", name, id)
			}
		}
		for _, t := range o.Times {
			if !slices.Contains(o.Properties, t) {
				return fmt.Errorf("객체 %s: times의 %q가 properties에 없습니다", name, t)
			}
		}
		for _, n := range o.Numbers {
			if !slices.Contains(o.Properties, n) || slices.Contains(o.Times, n) {
				return fmt.Errorf("객체 %s: numbers의 %q는 properties에 있고 times에 없어야 합니다", name, n)
			}
		}
		for d, text := range o.Descriptions {
			if !slices.Contains(o.Columns(), d) {
				return fmt.Errorf("객체 %s: descriptions의 %q가 key나 properties에 없습니다", name, d)
			}
			// types는 한 줄에 이름 하나를 찍는다.
			if strings.ContainsAny(text, "\r\n") {
				return fmt.Errorf("객체 %s: descriptions의 %q는 한 줄로 적습니다", name, d)
			}
		}
	}
	for _, l := range s.Links {
		from, ok := s.Objects[l.From]
		if _, toOK := s.Objects[l.To]; !ok || !toOK {
			return fmt.Errorf("링크 %s: 객체 %q 또는 %q가 없습니다", l.Name, l.From, l.To)
		}
		if !ident.MatchString(l.Name) || !slices.Contains(from.Columns(), l.Column) {
			return fmt.Errorf("링크 %s: 열 %q가 객체 %s의 key나 properties에 없습니다", l.Name, l.Column, l.From)
		}
	}
	return nil
}

// Types는 객체 종류 이름을 순서대로 돌려준다.
func (s Schema) Types() []string {
	names := make([]string, 0, len(s.Objects))
	for name := range s.Objects {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
