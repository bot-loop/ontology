package main

import (
	"bytes"
	"io/fs"
	"os"
	"slices"
	"testing"
	"testing/fstest"
)

// 정의를 고치고 권한을 다시 만들지 않았거나 새 마이그레이션으로 넣지 않은 PR이 여기서 걸림.
func TestCommittedGrantsMatchDefinitions(t *testing.T) {
	root := os.DirFS("../..")
	var want bytes.Buffer
	if err := run(root, &want); err != nil {
		t.Fatal(err)
	}
	migrations, err := fs.Glob(root, "migrations/*_grants.sql")
	if err != nil || len(migrations) == 0 {
		t.Fatalf("migrations/의 권한 파일 %v, 오류 %v", migrations, err)
	}
	for _, name := range []string{"sql/grants.sql", slices.Max(migrations)} {
		got, err := fs.ReadFile(root, name)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want.Bytes()) {
			t.Errorf("%s가 정의와 다름. go run ./cmd/grants-gen > sql/grants.sql로 다시 만들고 새 번호의 migrations/NNNN_grants.sql로 복사함", name)
		}
	}
}

func TestRunFailsWithoutDefinitions(t *testing.T) {
	var out bytes.Buffer
	if err := run(fstest.MapFS{}, &out); err == nil || out.Len() > 0 {
		t.Errorf("오류 %v, 출력 %q", err, out.String())
	}
}
