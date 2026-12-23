package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"ontology/collect/core"
)

// File은 JSON 배열 파일을 읽는 로컬용 가짜 출처. 도구가 정해지면 그 어댑터가 같은 자리에 들어감.
type File[T interface {
	Key() string
	Snapshot() core.Snapshot
}] struct {
	Source string // 이벤트의 source
	Path   string
}

// Changed는 본문이 {"id": "<key>"}인 이벤트를 읽음.
func (f File[T]) Changed(e core.Event) ([]string, error) {
	if e.Source != f.Source {
		return nil, nil
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(e.Body, &body); err != nil {
		return nil, fmt.Errorf("%s 이벤트: %w", f.Source, err)
	}
	return []string{body.ID}, nil
}

func (f File[T]) Get(ctx context.Context, key string) (core.Snapshot, error) {
	all, err := f.List(ctx, time.Time{})
	if err != nil {
		return core.Snapshot{}, err
	}
	snap, ok := all[key]
	if !ok {
		return core.Snapshot{}, core.ErrGone
	}
	return snap, nil
}

// List는 파일의 객체 전부.
func (f File[T]) List(context.Context, time.Time) (map[string]core.Snapshot, error) {
	data, err := os.ReadFile(f.Path)
	if err != nil {
		return nil, err
	}
	var records []T
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, fmt.Errorf("%s: %w", f.Path, err)
	}
	if records == nil {
		return nil, fmt.Errorf("%s: 배열이 아님", f.Path)
	}
	all := make(map[string]core.Snapshot, len(records))
	for _, r := range records {
		if r.Key() == "" {
			return nil, errors.New(f.Path + ": id가 없는 객체가 있음")
		}
		all[r.Key()] = r.Snapshot()
	}
	return all, nil
}
