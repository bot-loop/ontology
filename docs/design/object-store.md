# 객체 저장소의 이력과 권한

- 이슈: #9. 근거: ADR-0003, `architecture.md` 「저장소」
- 역할 이름과 만드는 곳은 bot-deploy `docs/design/roles.md`를 따름. 마이그레이션은 역할을 만들지 않고, 없는 역할이 있으면 실패함
- 표의 모양은 `migration-gen.md` 「표 모양」

| 파일 | 내용 |
|---|---|
| `migrations/0001_objects.sql` | `migrate-gen`이 만든 객체 표 24개와 링크 표 29개. 손으로 더한 문장 없음 |
| `migrations/0002_history.sql` | 이력 트리거 함수 `keep_history()`와 이력을 붙이는 함수 `attach_history()` |
| `migrations/0003_grants.sql` | 그때의 `sql/grants.sql` |
| `sql/grants.sql` | 지금 정의의 권한 전체. PR에서 권한의 차이를 읽는 자리 |
| `store/objects.go`, `cmd/grants-gen` | 정의에서 `sql/grants.sql`을 만듦 |

## 정의를 고칠 때

```sh
go run ./cmd/migrate-gen -name <이름>
go run ./cmd/grants-gen > sql/grants.sql
cp sql/grants.sql migrations/NNNN_grants.sql   # sql/grants.sql이 바뀌었을 때만. 다음 번호
```

- 배포 도구는 `migrations/`만 적용하고 적용한 파일은 고칠 수 없어 같은 내용을 새 번호로 더함
- `sql/grants.sql`과 마지막 `*_grants.sql`이 정의와 다르면 `cmd/grants-gen`의 테스트가 실패함
- 권한 SQL은 이력이 없는 새 표에 이력을 붙인 뒤 `obj_*`, `link_*`의 권한을 모두 거두고 다시 줌
- 쓰는 쪽을 바꾸면 옛 쪽의 쓰기는 마이그레이션 직후부터 실패함. 수집기는 새 버전이 뜰 때까지 재시도함

## 이력

- 표마다 `<표>_history(valid_from, valid_to, state)`. 행이 바뀌거나 지워지면 트리거가 이전 행 전체를 `state jsonb`로 더함
- 지금 행의 시작 시각은 객체·링크 표의 `valid_from` 열. 트리거가 채우고 어느 역할도 쓰지 못함. 속성 이름 `valid_from`은 쓸 수 없고, 쓰면 마이그레이션이 실패함
- `observed_at`만 바뀐 쓰기는 이력을 남기지 않음. 재대조가 주기마다 모든 객체의 `observed_at`을 쓰기 때문
- 시각은 행을 잠근 뒤의 서버 시각. 한 트랜잭션에서 바꾼 행들도 시각이 조금씩 다름
- `jsonb`로 둔 이유: 속성을 더하거나 지울 때 이력 표를 고치지 않아도 되고 지운 속성의 옛 값이 남음. 열 형식은 지금 표의 형식으로 되살림
- 트리거 함수는 표 소유자 권한으로 돌고, 이력 표에 쓸 수 있는 역할은 없음
- 정의에서 지운 유형의 이력 표는 남음

`$2` 시각의 객체 하나를 읽는 질의

```sql
SELECT * FROM obj_repo WHERE id = $1 AND valid_from <= $2
UNION ALL
SELECT (jsonb_populate_record(NULL::obj_repo, state)).* FROM obj_repo_history
 WHERE state->>'id' = $1 AND valid_from <= $2 AND $2 < valid_to;
```

## 권한

| 쓰는 쪽 | 역할 |
|---|---|
| `source:<수집기>` | `ontology_sync_<수집기>` |
| `action` | `ontology_api` |
| `derived` | `ontology_derive` |

| 대상 | 쓰는 쪽의 권한 |
|---|---|
| 객체의 열 | 자기 속성의 `UPDATE`. `id`는 못 고침 |
| 객체의 행 | `common.writer`만 자기 열로 `INSERT`. `DELETE`는 아무도 못 함(`deleted_at`을 씀) |
| 링크 | `INSERT`, `props`·`source_version`·`observed_at`의 `UPDATE`, `DELETE`. 링크에는 `deleted_at`이 없어 끊기면 행을 지움 |
| 액션 기록(`Proposal`, `Approval`, `Execution`, `Outcome`)과 거기서 나가는 링크 | `INSERT`만 |

| 역할 | 읽는 것 |
|---|---|
| `ontology_api` | 객체, 링크, 이력 전부. 표지 판단을 API가 함 |
| `ontology_derive` | 객체와 링크. 가림 표지(`pii` 등)가 붙은 열은 뺌 |
| `ontology_sync_<수집기>` | 자기가 쓰는 표 |
| `ontology_analyst` | 아직 없음. 행 보안(#24)보다 먼저 `SELECT`를 주면 표지가 붙은 객체까지 보임 |

- `action`을 `ontology_api`로 정한 이유: 액션 결과를 쓰는 역할이 따로 없고, 제안과 실행 결과가 모두 온톨로지 API로 들어옴

## 뒤 이슈에서 정할 것

| 항목 | 이슈 |
|---|---|
| `Proposal.status`처럼 상태가 바뀌는 속성을 채우는 방법. 지금은 액션 기록 표에 `UPDATE`가 없음 | #10 |
| `BotRun`, `Commit`, 이력 표의 월 파티션과 13개월 정리 | #12 |
| 수집기가 자기 표가 아닌 `Person`의 도구 ID를 읽을 권한(`assigned_to`, `authored`) | #15, #16 |
| 가명 처리한 사람의 옛 표시 이름과 도구 ID. 트리거가 이전 행을 남기므로 `obj_person_history`에서도 지워야 함 | #17 |
| 행 보안과 `ontology_analyst`의 `SELECT` | #24 |

## 확인

`store/postgres_test.go`(CI의 `migrate` 작업). bot-deploy의 역할 SQL, `bot-migrate`, 접속 권한 SQL을 배포 순서대로 적용한 Postgres 18에서 실행함.

| 안전장치 | 테스트 |
|---|---|
| 쓰는 쪽이 아닌 역할의 쓰기 거부 | `역할별_권한`: 역할마다 모든 표와 열에 문장을 실제로 실행해 통한 것이 정의와 같은지 봄 |
| 이력 트리거 | `이력`: 모든 표에서 행을 바꾸고 지운 뒤 이력으로 되살린 행이 그때의 행과 같은지 봄 |
| 이력 위조 거부 | `이력_위조` |
