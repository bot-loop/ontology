# 이전 버전을 새 스키마에서 돌리는 CI

- 이슈: #13. 근거: ADR-0003, bot-deploy `docs/design/tasks/dp-migrate.md` 「서비스 저장소가 할 일」
- 마이그레이션이 끝나고 새 버전이 뜰 때까지, 그리고 이전 이미지로 롤백한 뒤에는 이전 버전이 새 스키마에서 돌아감
- `.github/workflows/compat.yml`이 PR과 main push마다 `tools/compat/run.sh`를 실행함. 로컬에서도 같은 명령이고 docker, psql, go가 필요함

## 이전 버전 고르기

`tools/compat/base.sh`가 커밋 하나를 찍음

| 상태 | 이전 버전 |
|---|---|
| `v<숫자>`로 시작하는 태그가 있음 | `HEAD`의 앞 커밋에서 가장 가까운 태그 |
| 태그가 없음(첫 릴리스 전) | `tools/compat/base-commit`에 적은 커밋 |
| 얕은 clone, `HEAD`의 조상에 없는 태그, 파일이 없거나 적은 커밋이 main에 없음 | 실패 |

- 지금 적은 커밋은 액션 기록 표와 연쇄 트리거가 들어온 fbf9e93. 그 앞 커밋의 `TestPostgres/이력`은 견본이 연쇄 트리거에 걸려 실패함
- 첫 릴리스 뒤에는 `base-commit`을 읽지 않으므로 바로 윗줄, `base_test.go`의 커밋 대조와 함께 지움

## 실행하는 것

1. 빈 Postgres 18에 이전 버전의 `migrations/`를 적용하고, 그 위에 지금 `migrations/`를 다음 배포로 적용. 병합된 파일의 수정과 한 배포에 확장과 축소를 함께 넣은 것을 `bot-migrate`가 거부함
2. 이전 버전의 소스에서 `migrations/`만 지금 것으로 바꾸고, `integration` 빌드 태그가 있는 테스트 패키지를 모두 실행. DB와 역할은 그 테스트가 새로 만듦

- API와 수집기의 DB 테스트도 `integration` 태그를 붙이면 다음 릴리스부터 함께 실행됨
- 건너뛴 테스트가 하나라도 있으면 실패함. 이전 버전에 `integration` 테스트가 하나도 없어도 이유를 알리고 실패함. 두 거부는 `tools/compat/run_test.go`가 docker, psql, go를 흉내 낸 명령으로 확인함

`run.sh`의 `skip`에 적어 실행하지 않는 테스트

| 테스트 | 이유 |
|---|---|
| `TestPostgres/역할별_권한` | 권한 전체가 자기 정의와 정확히 같은지 보므로 열이나 표를 더하기만 해도 실패함. 자기 `sql/grants.sql`을 먼저 다시 적용해 새 권한을 보지도 못함 |
| `TestPostgres/수집기의_쓰기` | `ontology_api`로 이력 표를 직접 읽고, 주체 없이 접근 목록에 없는 저장소를 읽음. 행 보안(#24)이 둘 다 막음. 아직 배포한 API가 없어 깨져도 됨 |

- 이전 버전이 실제로 깨져도 되는 변경이면 같은 PR에서 `skip`과 이 표에 테스트를 더함. 다음 릴리스 뒤에 지움
- `tools/compat/base_test.go`가 `skip`과 이 표, `base-commit`과 위에 적은 커밋이 같은지 봄

## DB 테스트를 쓸 때

- 표 전체를 도는 테스트는 `deprecated`인 유형, 링크, 속성을 쓰지 않음. 다음 배포가 지우면 이 확인이 실패하기 때문(`store/postgres_test.go`의 `testHistory`)
- 첫 릴리스 전에는 배포 사이의 구분이 없어 축소 파일이 1에서 거부됨. 앞 단계가 병합된 뒤의 커밋으로 `base-commit`을 올림

## 확인하지 못하는 것

- 이전 버전의 DB 테스트가 쓰지 않는 표와 열의 `CHECK`, 권한
- 이미 있는 행에 걸리는 변경. 두 단계 모두 표가 빈 채로 마이그레이션을 적용함
