// grants-gen은 types/와 links/의 정의에서 역할별 권한 SQL을 만들어 표준 출력에 씀.
// 저장소 루트에서 실행함.
package main

import (
	"fmt"
	"io"
	"io/fs"
	"os"

	"ontology/defs"
	"ontology/store"
)

func main() {
	if err := run(os.DirFS("."), os.Stdout); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "오류:", err)
		os.Exit(1)
	}
}

func run(root fs.FS, stdout io.Writer) error {
	schema, err := fs.ReadFile(root, "schema/ontology.v1.json")
	if err != nil {
		return err
	}
	v, err := defs.NewValidator(schema)
	if err != nil {
		return err
	}
	set, err := v.LoadSet(root)
	if err != nil {
		return err
	}
	_, err = io.WriteString(stdout, store.Grants(set))
	return err
}
