#!/usr/bin/env bash
# 이전 버전의 커밋을 찍음. 찾지 못하면 실패함. 규칙은 docs/design/compat-ci.md
set -euo pipefail
cd "$(dirname "$0")/../.."

fail() {
  echo "이전 버전을 찾지 못함: $1" >&2
  exit 1
}

# 얕은 clone에서는 태그가 없는 것인지 받지 않은 것인지 알 수 없음
[ "$(git rev-parse --is-shallow-repository)" = false ] || fail "얕은 clone임. 이력과 태그를 모두 받음(checkout의 fetch-depth: 0)"

releases='v[0-9]*'
if [ -n "$(git tag --list "$releases" --no-contains HEAD)" ]; then
  # HEAD^부터 찾으므로 릴리스한 커밋에서 다시 실행해도 자기 자신과 견주지 않음
  ref=$(git describe --tags --abbrev=0 --match "$releases" HEAD^) || fail "릴리스 태그가 HEAD의 조상에 없음"
else
  ref=$(cat tools/compat/base-commit) || fail "릴리스 태그도 tools/compat/base-commit도 없음"
  # PR 브랜치의 커밋은 병합하면 없어지므로 main(HEAD^)에 있는 것만 받음
  git merge-base --is-ancestor "$ref" HEAD^ || fail "tools/compat/base-commit의 '$ref'가 main에 없음"
fi
git rev-parse --verify "$ref^{commit}"
