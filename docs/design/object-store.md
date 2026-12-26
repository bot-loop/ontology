# 객체 저장소의 이력과 권한

- 이슈: #9. 근거: ADR-0003, `architecture.md` 「저장소」
- 역할 이름과 만드는 곳은 bot-deploy `docs/design/roles.md`를 따름. 마이그레이션은 역할을 만들지 않고, 없는 역할이 있으면 실패함
- 표의 모양은 `migration-gen.md` 「표 모양」

| 파일 | 내용 |
|---|---|
| `migrations/0001_objects.sql` | `migrate-gen`이 만든 객체 표 24개와 링크 표 29개. 손으로 더한 문장 없음 |
| `migrations/0002_history.sql` | 이력 트리거 함수 `keep_history()`와 이력을 붙이는 함수 `attach_history()` |
| `migrations/0003_grants.sql`, `0005_grants.sql`, `0011_grants.sql`, `0014_grants.sql`, `0016_grants.sql`, `0020_grants.sql` | 그때의 `sql/grants.sql` |
| `migrations/0004_action_log.sql` | 상태 바뀜(`proposal_event`)과 해시 연쇄의 표, 트리거, 지우는 함수. 아래 「액션 기록의 연쇄」 |
| `migrations/0006_person_lookup.sql` | GitHub 로그인으로 `Person`의 ID만 찾는 함수. `ontology_sync_github`만 실행함 |
| `migrations/0007_pseudonymize_person.sql` | 퇴사자의 이름과 도구 ID를 행과 이력에서 지우는 함수. `collector-idp.md` |
| `migrations/0008_endpoint_window.sql` | `Endpoint`의 파생 속성을 계산하는 시간 창의 표와 그 권한. `collector-endpoint.md` |
| `migrations/0009_bot_run_span.sql` | 받은 봇 실행 span의 표와 권한. `collect-botrun.md` |
| `migrations/0010_issue_collector.sql` | `Issue`의 `url`, `body_hash`와 함수 `people_by_account()`. 함수는 `ontology_sync_issue`가 실행하고 0018부터 `ontology_api`도 실행함 |
| `migrations/0012_repo_access.sql` | 저장소별 접근 목록 `repo_access`와 표지의 함수. `markings.md`. 이력과 `sql/grants.sql`의 대상이 아님 |
| `migrations/0013_partitions.sql` | 월 파티션, 보관 기간 설정, 정리 함수. 아래 「월 파티션과 보관 기간」. `keep_history()`와 `attach_history()`도 새로 정의함 |
| `migrations/0015_row_security.sql` | 행 보안의 함수. 주체의 표지, 가림 열과 이력을 읽는 함수, 정책을 만드는 함수. `authz.md` |
| `migrations/0017_people_by_slack.sql` | Slack 사용자 ID로 `Person`의 ID만 찾는 함수. `ontology_api`만 실행함. `authz.md` |
| `migrations/0018_bot_subjects.sql` | 봇의 주체. 팀의 표지, 요청자의 계정으로 `Person`을 찾는 함수에 Slack을 더함. `authz.md` 「봇이 읽을 때」 |
| `migrations/0019_query.sql` | 이슈의 소유 팀을 찾는 함수 `issue_owner()`와 `obj_commit (committed_at)`의 인덱스. `query.md` |
| `sql/grants.sql` | 지금 정의의 권한과 행 보안의 정책 전체. PR에서 권한의 차이를 읽는 자리 |
| `store/objects.go`, `cmd/grants-gen` | 정의에서 `sql/grants.sql`을 만듦 |
| `actionlog/`, `cmd/action-log` | 연쇄를 검사하는 패키지와 명령 |
| `worm/` | 연쇄의 일일 내보내기와 본문 백업. `worm-export.md` |
| `retention/`, `cmd/retention` | 정리 함수를 매일 부르는 Temporal 워크플로와 명령 |

## 정의를 고칠 때

```sh
go run ./cmd/migrate-gen -name <이름>
go run ./cmd/grants-gen > sql/grants.sql
cp sql/grants.sql migrations/NNNN_grants.sql   # sql/grants.sql이 바뀌었을 때만. 다음 번호
```

- 배포 도구는 `migrations/`만 적용하고 적용한 파일은 고칠 수 없어 같은 내용을 새 번호로 더함
- `sql/grants.sql`과 마지막 `*_grants.sql`이 정의와 다르면 `cmd/grants-gen`의 테스트가 실패함
- 권한 SQL은 이력이 없는 새 표에 이력을 붙인 뒤 `obj_*`, `link_*`, `proposal_event`, 연쇄 표, `retention_policy`의 권한을 모두 거두고 다시 줌. 행 보안의 정책도 정의와 다른 것만 다시 만듦
- 쓰는 쪽을 바꾸면 옛 쪽의 쓰기는 마이그레이션 직후부터 실패함. 수집기는 새 버전이 뜰 때까지 재시도함

## 이력

- 표마다 `<표>_history(valid_from, valid_to, state)`. 행이 바뀌거나 지워지면 트리거가 이전 행 전체를 `state jsonb`로 더함
- 지금 행의 시작 시각은 객체·링크 표의 `valid_from` 열. 트리거가 채우고 어느 역할도 쓰지 못함. 속성 이름 `valid_from`은 쓸 수 없고, 쓰면 마이그레이션이 실패함
- `observed_at`만 바뀐 쓰기는 이력을 남기지 않음. 재대조가 주기마다 모든 객체의 `observed_at`을 쓰기 때문
- 시각은 행을 잠근 뒤의 서버 시각. 한 트랜잭션에서 바꾼 행들도 시각이 조금씩 다름
- `jsonb`로 둔 이유: 속성을 더하거나 지울 때 이력 표를 고치지 않아도 되고 지운 속성의 옛 값이 남음. 열 형식은 지금 표의 형식으로 되살림
- 트리거 함수는 표 소유자 권한으로 돌고, 이력 표에 쓸 수 있는 역할은 없음
- 정의에서 지운 유형의 이력 표는 남음
- 이력의 행을 고치는 것은 `pseudonymize_person()`뿐. 구간은 두고 이름과 도구 ID만 비움

`$2` 시각의 객체 하나를 `ontology_api`로 읽는 질의. 이력 표는 직접 읽지 못하고, 보이지 않는 객체는 0행임(`authz.md`)

```sql
SELECT * FROM obj_repo WHERE id = $1 AND valid_from <= $2
UNION ALL
SELECT (jsonb_populate_record(NULL::obj_repo, state)).* FROM object_history('obj_repo', $1)
 WHERE valid_from <= $2 AND $2 < valid_to;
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
| 액션 기록(`Proposal`, `Approval`, `Execution`, `Outcome`)과 거기서 나가는 링크 | `INSERT`만. `Proposal.status`는 `INSERT`도 없음 |
| `proposal_event` | `ontology_api`의 `INSERT`만. `recorded_at`은 DB가 채움 |
| `action_log`, `action_log_head`, `action_ref` | 없음. 트리거가 표 소유자 권한으로 씀 |
| `retention_policy`, `monthly` 스키마 | 없음. 정리 함수가 표 소유자 권한으로 읽고 지움. 함수의 `EXECUTE`는 `ontology_derive`만 |

| 역할 | 읽는 것 |
|---|---|
| `ontology_api` | 주체가 표지를 통과하는 객체, 그 링크와 `proposal_event`. 주체를 정하지 않으면 0행. 이력은 `object_history()`, `Person`의 가림 열은 `person_accounts()`로만 읽음. `Commit.author_login`과 `PullRequest.author`는 못 읽음. 연쇄 표와 `repo_access`는 못 읽음 |
| `ontology_derive` | 객체와 링크. 가림 표지(`pii` 등)가 붙은 열은 뺌 |
| `ontology_sync_<수집기>` | 자기가 쓰는 표. `ontology_sync_ops_board`는 `endpoint_window`, `endpoint_hour`도 읽고 씀. `ontology_sync_botrun`은 `bot_run_span`도 읽고 더함. `ontology_sync_github`와 `ontology_sync_issue`는 함수 `person_by_github_login()`과 `people_by_account()`로 `Person`의 ID만 찾고 도구 ID는 읽지 못함. `ontology_sync_github`는 `repo_access`의 `repo`와 `read_at`도 읽고, 쓰기는 `save_repo_access()`로만 함 |
| `ontology_analyst` | 표지가 없는 객체와 그 링크. 가림 열, 이력, `proposal_event`는 못 읽음 |

- `action`을 `ontology_api`로 정한 이유: 액션 결과를 쓰는 역할이 따로 없고, 제안과 실행 결과가 모두 온톨로지 API로 들어옴

## 액션 기록의 연쇄

- 이슈: #10. 정한 이유와 테스트 목록은 `tasks/on-action-log.md`
- 본문(`obj_proposal`, `obj_approval`, `obj_execution`, `obj_outcome`, `proposal_event`)에 행을 더하면 커밋 직전에 제약 트리거가 `action_log`에 한 행을 더함
- 연쇄의 행에는 무작위 참조 ID, 액션 종류, 솔트를 쓴 해시만 있음. 기록 ID와 솔트는 `action_ref`에 있고 본문과 함께 지움

### 형식

| `action_log`의 열 | 내용 |
|---|---|
| `seq` | 1부터 빈 번호 없이 이어짐. 커밋 순서와 같음 |
| `ref` | 무작위 UUID v4. `erase` 행은 지운 기록의 `ref` |
| `kind` | `<기록>:<액션 유형 ID>`(`proposal:block_ip`, `proposal_event:block_ip` 등). `Finding`의 판정은 `outcome`, 지웠다는 행은 `erase` |
| `digest` | `sha256(솔트 32바이트 ‖ 본문)`. `erase`는 0이 32바이트 |
| `prev_hash` | 앞 행의 `hash`. 첫 행은 0이 32바이트 |
| `hash` | 아래 |

```text
hash = sha256("bot-loop/action-log/v1\0" ‖ seq(8바이트, 빅 엔디언) ‖ prev_hash(32) ‖ ref(16) ‖ digest(32) ‖ kind(UTF-8))
```

- 본문은 행의 `to_jsonb`에서 맨 위 단계의 빈 값, `valid_from`, `Proposal`의 `status`를 뺀 글(`action_body()`). 시간대는 UTC로 고정함
- 속성을 더해도 옛 행의 해시는 그대로임. 액션 기록 유형의 속성을 지우면 그 값이 있던 기록이 모두 `body_changed`가 되므로 보관 기간 안에는 지우지 않음
- `TestSum_Golden`의 고정값. `ref`는 `00000000-0000-4000-8000-000000000001`

| 행 | `hash` |
|---|---|
| `seq` 1, 첫 행, `digest`는 `sha256("abc")`, `kind`는 `proposal:block_ip` | `82aa5564f15a98a665bb0b6dff82e1891b3123f3787c1aff4ed54ce6e8f17719` |
| `seq` 2, 앞 행은 위, `digest`는 0, `kind`는 `erase` | `4bd36bf98765ee07f172a3439b83db4ffecbbf4b306967b8251613751bd3851b` |

### 상태

- `obj_proposal.status`는 `pending`으로 시작하고 `proposal_event`를 더할 때 트리거가 바꿈

| `status` | 다음 |
|---|---|
| `pending` | 아래 전부. 상태가 그대로인 거부도 이 값과 `refusal`로 남김 |
| `approved` | `rejected`, `refused`, `expired`, `executed`, `failed` |
| `refused`, `rejected`, `expired`, `executed`, `failed` | 없음 |

- 늦게 온 사건도 기록하고 연쇄에 넣음. 끝난 상태는 먼저 온 것이 남음
- 같은 트랜잭션에서는 제안을 사건보다 먼저 더함. 사건이 먼저면 상태가 `pending`에 머물고 검사에서 `status_mismatch`로 드러남
- 오류가 `INSERT`에서 나지 않고 `COMMIT`에서 날 수 있음. SQLSTATE마다 할 일은 `tasks/on-action-log.md` 「쓰는 쪽의 규칙」

### 지우기

```sql
SELECT erase_action('proposal:<ID>');   -- 지운 기록의 수. DB 소유자만 실행함
```

- 제안을 주면 딸린 사건, 승인, 실행, 판정까지 지움. 다른 기록의 ID를 주면 그 기록만 지움
- 사건 하나만 지우면 그 제안은 `status_mismatch`로 남음. 사건은 제안째로 지움
- 지우는 것: 본문, 그 이력, 기록에서 나가는 링크와 그 이력, `action_ref`. 연쇄에는 `erase` 행이 더해짐
- 액션이 만든 객체의 속성(`IpBlock.reason` 등), 검색 색인, 시점 복구 백업의 복사본은 지우지 못함
- 본문 백업의 복사본은 이어서 `action-log backup`을 실행해 지움(`worm-export.md` 「삭제 요청」)

### 검사

`go run ./cmd/action-log verify`. 인자와 종료 코드는 `README.md` 「액션 기록의 연쇄 검사」

| 코드 | 뜻 | 검사 |
|---|---|---|
| `seq_gap` | 앞 행의 다음 번호가 아님 | 연쇄 |
| `prev_mismatch` | 번호는 이어지는데 `prev_hash`가 앞 행의 `hash`와 다름 | 연쇄 |
| `hash_mismatch` | 행의 내용으로 계산한 값과 `hash`가 다름 | 연쇄 |
| `head_mismatch` | 마지막 행이 `action_log_head`와 다르거나 머리 행이 없음 | 연쇄 |
| `anchor_mismatch`, `anchor_missing` | `-anchor`로 준 번호의 해시가 다르거나 그 행이 없음 | 연쇄 |
| `body_changed` | 본문의 해시가 `digest`와 다름 | 본문 |
| `body_missing` | 본문이나 `action_ref`가 없는데 `erase` 행이 없음 | 본문 |
| `body_unlogged` | 본문은 있는데 연쇄와 이어지지 않음. 번호는 0 | 본문 |
| `erased_body_left` | `erase` 행이 있는데 `action_ref`가 남아 있음. 번호는 `erase` 행 | 본문 |
| `status_mismatch` | `obj_proposal.status`가 사건을 연쇄 순서로 적용한 값과 다름. 번호는 제안의 행 | 본문 |

- `action_ref`만 지우면 `body_missing`과 `body_unlogged`가 함께 나옴
- DB 소유자가 연쇄 전체를 다시 계산하면 DB 안의 값만으로는 드러나지 않음. 날마다 DB 밖에 쓰는 덤프와 이어지는지를 `action-log export`가 봄(`worm-export.md`). 덤프의 머리 값을 `-anchor`로 줘도 됨
- 링크 표는 연쇄에 없음

## 월 파티션과 보관 기간

- 이슈: #12

| 표 | 파티션 키 | 정리 |
|---|---|---|
| 객체·링크의 `_history` | `valid_to` | 13개월이 지난 달을 떼어 내고 지움 |
| `obj_bot_run`, `obj_commit` | `recorded_at`(처음 저장한 시각) | 위와 같음. 이력에는 새 행이 생기지 않음 |
| `deleted_at`이 있는 객체 표(액션 기록 넷은 뺌) | 위의 둘 말고는 없음 | `deleted_at`에서 90일이 지난 행을 지움. 마지막 상태는 이력에 남음 |

- 부모 표는 `public`에 있고 이름과 질의는 그대로임. 파티션은 `monthly.<표>_<YYYYMM>`이고 서비스 역할은 바로 읽지 못함
- 달은 UTC로 나눔. 파티션의 끝이 지금에서 13개월을 뺀 시각보다 늦으면 지우지 않으므로 한 행은 13개월에서 14개월 사이에 지워짐
- 보관 기간은 `retention_policy`의 `keep_months`(기본 13)와 `deleted_days`(기본 90). 새 마이그레이션의 `UPDATE`로 바꿈. 정리 함수의 인자로 받지 않으므로 정리 작업의 역할이 기간을 줄여 지울 수 없음

### 정리 작업

`go run ./cmd/retention worker`가 Temporal 예약 `ontology-retention`(매일 18:00 UTC)을 만들고 실행함. 이미 있는 예약은 정의가 다를 때만 고침(`reconcile.md` 「예약」). 접속 정보는 `README.md` 「보관 기간 정리」

| 순서 | 함수 | 하는 일 |
|---|---|---|
| 1 | `add_month_partitions(표)` | 이번 달부터 두 달 뒤까지의 파티션을 만듦 |
| 2 | `drop_expired_partition(파티션)` | 기간이 지난 파티션을 떼어 내고 지움. 기간 안의 파티션과 기본 파티션은 `55000`으로 거부 |
| 3 | `purge_deleted(표)` | 지워진 지 오래된 객체를 1,000개씩 지움. 액션 기록은 `42809`로 거부 |

- 함수마다 트랜잭션이 따로이고 잠금은 1초만 기다림. 실패하면 Temporal이 20시간 동안 다시 시도하고, 그때까지 한 일은 남음
- 작업이 두 달 넘게 멈춰도 쓰기는 실패하지 않음. 행이 기본 파티션(`monthly.<표>_default`)에 쌓이고 다음 정리가 그 달의 파티션을 만들어 옮김
- 기본 파티션이 있으면 `DETACH ... CONCURRENTLY`를 쓸 수 없음. 떼어 내는 동안 부모 표를 잠깐 잠금
- 지운 파티션은 시점 복구 백업(35일)에만 남음

### `BotRun`과 `Commit`에 쓰기

- 파티션 표의 고유 제약에는 파티션 키가 들어가야 해서 기본 키가 `(id, recorded_at)`임. `ON CONFLICT (id)`를 쓰면 오류가 남
- 같은 ID를 다시 넣으면 달이 달라도 트리거가 `23505`로 거부함
- 쓰는 순서는 `collect/core`의 `Store.Write`와 `Store.Delete`가 모든 유형에 똑같이 지킴
  1. `SELECT ... WHERE id = $1 FOR NO KEY UPDATE`로 행을 잠금
  2. 행이 있으면 버전을 비교하는 `UPDATE`. 고친 행이 없으면 저장된 것이 더 새것임
  3. 행이 없으면 `INSERT`. `23505`면 롤백하고 1부터 다시 함
- 트리거는 ID마다 권고 잠금 하나를 커밋까지 쥠. 잠금 표가 차지 않게 한 트랜잭션에 1,000개까지만 넣음
- `REPEATABLE READ`에서는 먼저 커밋된 같은 ID가 보이지 않을 수 있어 `READ COMMITTED`로 씀
- `recorded_at`은 DB가 채우고 어느 역할도 쓰지 못함
- `0013_partitions.sql`을 적용한 뒤 새 수집기가 뜰 때까지, 그리고 이전 이미지로 롤백한 뒤에는 `ON CONFLICT (id)`를 쓰는 이전 수집기의 `BotRun`, `Commit` 쓰기가 `42P10`으로 실패함. 새 버전이 뜨면 씀
  - `Commit`: 수집기가 재시도하고 커서를 그 앞에 두므로 이벤트가 남음
  - `BotRun`: 수신기가 503으로 답하고 OTel Collector의 큐가 다시 보냄(`collect-botrun.md`)

## 뒤 이슈에서 정할 것

| 항목 | 이슈 |
|---|---|
| 13개월이 지난 액션 기록의 `erase_action`과 연쇄 앞부분의 정리. 5년 보관은 `worm-export.md`의 덤프가 맡음. 본문까지 5년이 필요한지 #2에서 정한 뒤에 함 | #12 |
| 지운 `BotRun`과 `Commit`을 가리키는 링크. 링크 표에는 끝난 시각이 없어 월 파티션으로 지울 수 없음 | #15, #18 |

## 확인

`store/postgres_test.go`(CI의 `migrate` 작업). bot-deploy의 역할 SQL, `bot-migrate`, 접속 권한 SQL을 배포 순서대로 적용한 Postgres 18에서 실행함.

| 안전장치 | 테스트 |
|---|---|
| 쓰는 쪽이 아닌 역할의 쓰기 거부 | `역할별_권한`: 역할마다 모든 표와 열에 문장을 실제로 실행해 통한 것이 정의와 같은지 봄 |
| 이력 트리거 | `이력`: 모든 표에서 행을 바꾸고 지운 뒤 이력으로 되살린 행이 그때의 행과 같은지 봄 |
| 이력 위조 거부 | `이력_위조` |

`retention/postgres_test.go`(같은 CI 작업. Temporal 개발 서버를 내려받아 띄움)

| 안전장치 | 테스트 |
|---|---|
| 보관 기간 안의 파티션 거부 | `달_경계`(13개월의 앞뒤 1마이크로초), `기간_안_분리_거부` |
| 정리 작업이 보관 기간을 줄이지 못함 | `보관_기간_설정` |
| 액션 기록과 90일이 안 된 객체를 남김 | `지워진_객체`, `되살아난_객체` |
| 기본 파티션에서 옮길 때 행과 이력이 그대로임 | `밀린_기본_파티션`, `있던_행` |
| `BotRun`, `Commit`의 ID 중복 거부 | `같은_ID` |
| 긴 조회와 겹쳐도 잠금을 오래 기다리지 않음 | `잠금_대기` |

액션 기록의 연쇄는 `actionlog/postgres_test.go`가 같은 방법으로 만든 DB에서 확인함.
