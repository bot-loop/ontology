// Package rules는 액션 정의의 validation 규칙을 제안·서명 단계에서 판정함.
// 규칙의 이름과 뜻은 docs/design/tasks/on-action-schema.md의 「등록된 규칙 함수」를 따름.
package rules

import (
	"context"
	"fmt"

	"ontology/defs"
)

// Store는 규칙이 읽는 객체 저장소임.
type Store interface {
	// LinkTargets는 객체 from에서 나가는 link가 가리키는 객체 ID를 모두 돌려줌. 링크가 없으면 빈 목록.
	LinkTargets(ctx context.Context, link, from string) ([]string, error)
}

// Refusal은 규칙이 입력을 거부했다는 뜻임. 저장소 오류처럼 판정하지 못한 경우와 구분함.
type Refusal struct {
	Code    string // validation:<검증 id>
	Message string
}

func (r *Refusal) Error() string { return r.Code + ": " + r.Message }

type ruleFunc func(ctx context.Context, store Store, args, params map[string]any) (bool, error)

// defs.RuleNames 가운데 구현한 규칙. 나머지는 이슈 #31에서 더함.
var funcs = map[string]ruleFunc{
	"mute_of_alert": muteOfAlert,
}

// Run은 검증 하나를 실행함. nil이면 통과, *Refusal이면 거부, 그 밖의 오류면 판정하지 못한 것임.
// params는 승인 문서의 params와 같은 모양임.
func Run(ctx context.Context, store Store, check defs.Check, params map[string]any) error {
	rule, ok := funcs[check.Rule.Name]
	if !ok {
		return fmt.Errorf("%s: 구현되지 않은 규칙 함수임: %s", check.ID, check.Rule.Name)
	}
	pass, err := rule(ctx, store, check.Rule.Args, params)
	if err != nil {
		return fmt.Errorf("%s: %w", check.ID, err)
	}
	if !pass {
		return &Refusal{Code: "validation:" + check.ID, Message: check.Message}
	}
	return nil
}

// objectID는 규칙 인자 arg가 가리키는 object_ref 파라미터의 값임.
func objectID(args, params map[string]any, arg string) (string, error) {
	name, _ := args[arg].(string)
	id, _ := params[name].(string)
	if id == "" {
		return "", fmt.Errorf("인자 %s의 파라미터 %q에 객체 ID가 없음", arg, name)
	}
	return id, nil
}

// mute_of는 N:1이라 대상이 둘 이상이면 어느 알림의 음소거인지 정할 수 없어 거부함.
func muteOfAlert(ctx context.Context, store Store, args, params map[string]any) (bool, error) {
	mute, err := objectID(args, params, "mute")
	if err != nil {
		return false, err
	}
	alert, err := objectID(args, params, "alert")
	if err != nil {
		return false, err
	}
	targets, err := store.LinkTargets(ctx, "mute_of", mute)
	if err != nil {
		return false, err
	}
	return len(targets) == 1 && targets[0] == alert, nil
}
