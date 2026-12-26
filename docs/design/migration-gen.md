# 정의 차이에서 마이그레이션 SQL 초안 만들기

- 이슈: #8. 근거: ADR-0003, `architecture.md` 「마이그레이션」
- 파일 이름, 지시문, 적용 도구(`bot-migrate`)는 bot-deploy `docs/design/tasks/dp-migrate.md`를 따름
- 코드: `migrate/`(비교와 SQL), `cmd/migrate-gen`(git과 파일)

## 범위 밖

| 항목 | 맡는 이슈 |
|---|---|
| `_history` 표와 트리거, 열 단위 `GRANT`. `object-store.md`에 있음 | #9 |
| 월 파티션. `object-store.md`에 있음 | #12 |
| 한 버전 전 API를 새 스키마에서 돌리는 확인. `compat-ci.md`에 있음 | #13 |
| 값 옮기기(backfill) | 수집기와 서비스 코드 |

## 명령

저장소 루트에서 실행함.

| 명령 | 하는 일 |
|---|---|
| `go run ./cmd/migrate-gen [-base <커밋>] -name <이름>` | 초안을 `migrations/`에 쓰고 경로를 찍음 |
| `go run ./cmd/migrate-gen [-base <커밋>] -check` | 초안의 문장이 새 파일에 모두 있는지 확인. 파일은 만들지 않음. CI가 `-base HEAD^1`로 실행 |

- 이전 정의는 `-base`(기본 `origin/main`)와 `HEAD`가 갈라진 커밋에서 읽고, 새 정의는 지금 폴더에서 읽음
- 이전 커밋에 `migrations/`가 없으면 빈 정의에서 시작함. 정의만 있고 만든 표는 없는 상태이기 때문
- 양쪽 모두 `migrations/`가 없으면 `-check`는 확인할 것이 없다고 찍고 성공함
- 종료 코드는 성공 0, 거부나 실패 1, 잘못된 인자 2
- 병합된 마이그레이션 파일이 바뀌거나 없어졌으면 거부함
- 이 PR에서 이미 더한 파일이 있으면 새로 만들지 않음. 정의를 또 고쳤으면 그 파일을 지우고 다시 실행함
- 초안에 문장과 주석을 더할 수 있음. 있는 문장을 고치면 `-check`가 실패함
- 축소 파일의 지시문은 첫 SQL보다 앞의 주석 줄에 둠. 그 아래의 지시문은 `bot-migrate`가 읽지 않으므로 `-check`도 없는 것으로 보고 실패함

## 만드는 파일

| 파일 | 내용 |
|---|---|
| `NNNN_<이름>.sql` | 확장. 표와 열 추가, `CHECK` 교체, 쓰지 않는다는 표시 |
| `NNNN_<이름>_validate.sql` | `VALIDATE CONSTRAINT`. 확장 파일의 `ALTER TABLE`이 쥔 잠금을 놓은 뒤에 기존 행을 훑음 |
| `NNNN_<이름>_contract.sql` | 축소. 첫 줄이 `-- bot-migrate: contract after=<번호>`이고 번호는 쓰지 않는다고 표시한 파일. 여럿이면 가장 큰 번호 |

- 내용이 없는 파일은 만들지 않음
- 같은 정의에서 늘 같은 바이트가 나옴. 유형, 링크, 속성을 이름순으로 돌고 공통 속성은 정한 순서로 맨 앞에 둠

## 표 모양

- 객체 유형은 `obj_<유형>`. 공통 속성은 `deleted_at`만 비울 수 있고 고유 속성은 모두 비울 수 있음. 열 형식은 `tasks/on-schema.md`의 표
- 고유 속성 열은 늘 따옴표로 감쌈. `limit`이나 `user` 같은 예약어도 속성 이름으로 쓸 수 있기 때문
- `enum`은 `text`와 `<표>_<열>_check` 제약. 63바이트를 넘는 이름은 뒤를 해시로 줄임
- 링크 유형은 `link_<링크>`(`from_id`, `to_id`, `props jsonb`, `source_version`, `observed_at`). 기본 키는 `(from_id, to_id)`이고 `to_id`에 인덱스를 둠

## 차이마다 하는 일

| 차이 | 결과 |
|---|---|
| 유형, 링크, 속성 추가 | `CREATE TABLE`, `ADD COLUMN` |
| `enum` 값 추가 | `CHECK`를 `NOT VALID`로 바꾸고 다음 파일에서 `VALIDATE` |
| `enum`을 `string`으로 | `CHECK` 삭제 |
| `deprecated: true` 추가, 삭제 | `COMMENT ON ... IS '쓰지 않음'`, `IS NULL` |
| 이전 정의에서 `deprecated`인 유형, 링크, 속성 삭제 | 축소 파일의 `DROP TABLE`, `DROP COLUMN` |
| 쓰는 쪽, 표지 | SQL 없음. 권한은 `cmd/grants-gen`이 만듦(`object-store.md`) |
| 설명, 신선도, 카디널리티, 링크 속성, `id_prefix` | SQL 없음 |

- 링크 속성은 `props`의 키라 삭제나 형식 변경도 판정하지 않음
- 카디널리티는 DB 제약으로 걸지 않음. 대상이 바뀔 때 새 행이 옛 행보다 먼저 들어올 수 있음

거부하는 차이. 하나라도 있으면 파일을 만들지 않고 전부 보고함. 모양은 `defs.Problem`과 같음

| 코드 | 때 | 대신 할 일 |
|---|---|---|
| `dropped_at_once` | `deprecated`가 아니던 유형, 링크, 속성을 지움 | 아래 「지우기」 |
| `mark_missing` | `deprecated`였는데 `migrations/`에 `쓰지 않음` 문장이 없음 | 앞 배포에 그 문장을 넣음 |
| `renamed` | 지운 것과 닮은 새것이 같은 PR에 있음 | 아래 「이름 바꾸기」 |
| `type_changed` | 열 형식이 다름(목록 여부 포함) | 새 속성을 더해 옮김 |
| `values_narrowed` | `enum` 값을 뺌, 제한 없던 열을 `enum`으로 바꿈 | 새 속성을 더해 옮김 |

닮은 것의 기준은 아래와 같음. `deprecated`였던 것을 지울 때도 봄. 새 열이 아직 비어 있어 옛 값을 옮길 틈이 없기 때문

- 속성: 같은 유형 안에서 열 형식이 같음
- 객체 유형: `id_prefix`가 같거나 열 이름과 형식이 모두 같음
- 링크: `ends`가 같음

관계없는 둘이 걸리면 PR을 나눔.

## 지우기

1. 배포 N: `deprecated: true`를 더함. 이 배포의 코드부터 그 속성을 읽지도 쓰지도 않음. 액션 정의의 `ontology_edits`가 쓰면 `lint actions`가 거부하므로 같은 PR에서 뺌
2. 배포 N+1: 정의에서 지움. 초안이 1의 파일을 `after`로 가리킴

- 생성기는 두 단계가 다른 PR인 것까지 확인함. 1이 실제로 배포됐는지는 적용할 때 `bot-migrate`가 확인함
- 객체 유형과 링크의 2는 보관 기간이 지난 뒤에 함(`architecture.md` 「마이그레이션」). 기간은 사람이 확인함

- 링크의 행 보안 정책이 끝 객체의 표를 읽어, 객체 표를 먼저 지우면 `2BP01`로 실패함. 초안은 객체 표를 먼저 적으므로 축소 파일에서 순서를 고침
  - 링크도 함께 지우면 그 링크의 `DROP TABLE`을 앞으로 옮김
  - 링크가 남고 `ends`에서 유형만 빠지면 `DROP POLICY read ON link_<링크>`를 앞에 더함. 뒤에 오는 권한 SQL이 정책을 다시 만듦

## 이름 바꾸기

1. 새 속성을 더함. 코드는 둘 다 쓰고 옛 값을 새 열로 옮김
2. 옛 속성에 `deprecated: true`를 더함
3. 옛 속성을 정의에서 지움

## 확인하지 못하는 것

- `deprecated` 속성을 코드가 아직 쓰는지. 액션 정의의 `ontology_edits`는 `lint actions`가 봄(`tasks/on-action-schema.md`의 `edit_deprecated`)
- 사람이 더한 문장이 옛 서비스와 맞는지. 표와 열의 차이는 `bot-migrate`가, 나머지는 `tools/compat/run.sh`가 봄(`compat-ci.md`)
