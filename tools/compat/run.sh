#!/usr/bin/env bash
# 이전 버전의 DB 테스트를 지금 마이그레이션을 적용한 Postgres에서 실행함. 규칙은 docs/design/compat-ci.md
# 필요한 것: docker, psql, go. Postgres는 임시 컨테이너로 띄우고 끝나면 지움
set -euo pipefail
cd "$(dirname "$0")/../.."

# 이전 버전에서 빼는 테스트. go test -skip의 정규식이고 뺀 이유를 docs/design/compat-ci.md의 표에 적음
skip='^TestPostgres$/^(역할별_권한|수집기의_쓰기)$'

base=$(tools/compat/base.sh)
git log -1 --format='이전 버전: %h %s' "$base"

work=$(mktemp -d)
container=
cleanup() {
  [ -z "$container" ] || docker rm -fv "$container" >/dev/null
  rm -rf "$work"
}
trap cleanup EXIT

mkdir "$work/old"
git archive "$base" | tar -x -C "$work/old"

export PGHOST=127.0.0.1 PGUSER=postgres PGPASSWORD=compat PGSSLMODE=prefer
container=$(docker run -d -e POSTGRES_PASSWORD="$PGPASSWORD" -p 127.0.0.1::5432 postgres:18.7)
PGPORT=$(docker port "$container" 5432/tcp)
export PGPORT=${PGPORT##*:}
for _ in $(seq 60); do
  pg_isready -q && break
  sleep 1
done
pg_isready

echo "== 이전 버전의 마이그레이션 위에 지금 마이그레이션을 다음 배포로 적용"
# 도구의 버전은 internal/pgtest/pgtest.go가 정함
pin() { sed -n "s/^[[:space:]]*$1 *= \"\(.*\)\".*/\1/p" internal/pgtest/pgtest.go; }
GOBIN="$work/bin" go install "$(pin botMigrate)"
roles=$(go mod download -json "$(pin botDeploy)" | sed -n 's/^[[:space:]]*"Dir": "\(.*\)".*/\1/p')
PASSWORD_ontology=compat PASSWORD_ontology_analyst=compat PASSWORD_ontology_api=compat \
  PASSWORD_ontology_derive=compat PASSWORD_ontology_sync=compat \
  psql -X -q -d postgres -f "$roles/sql/roles/create/ontology.sql"
psql -X -q -d postgres -c 'CREATE DATABASE compat'
printf %s "$PGPASSWORD" >"$work/password"
migrate() {
  MIGRATE_SERVICE=ontology MIGRATE_RELEASE=$1 MIGRATE_PASSWORD_FILE="$work/password" PGDATABASE=compat \
    "$work/bin/migrate" up -dir "$2"
}
migrate previous "$work/old/migrations"
migrate next migrations
psql -X -q -d postgres -c 'DROP DATABASE compat' # 아래 테스트가 끝나며 역할을 지울 수 있게 함

echo "== 이전 버전의 DB 테스트를 지금 마이그레이션으로 실행"
rm -r "$work/old/migrations"
cp -R migrations "$work/old/migrations"
cd "$work/old"
if ! files=$(grep -rl --include='*_test.go' '^//go:build integration' .); then
  echo "이전 버전에 integration 테스트가 없음: ${base}" >&2
  exit 1
fi
packages=$(echo "$files" | xargs -n1 dirname | sort -u)
# store와 actionlog의 테스트가 같은 이름의 DB와 역할을 만들어 하나씩 실행함
# shellcheck disable=SC2086 # 패키지마다 인자 하나
go test -p 1 -count=1 -v -tags integration -skip "$skip" $packages | tee "$work/log"
if grep -e '--- SKIP' "$work/log"; then
  echo "건너뛴 테스트가 있음" >&2
  exit 1
fi
