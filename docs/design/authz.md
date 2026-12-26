# 주체, 역할, 행 보안

- 이슈: #24, #25(봇), #26(방 게시 확인). 근거: ADR-0003 「권한」, `architecture.md` 「권한」. 정한 이유와 설계할 때 잰 시간은 `tasks/on-authz.md`
- 코드: `authz/decide.go`(주체와 역할), `authz/bot.go`(봇 토큰과 교집합), `api/authz.go`(역할 확인 API), `authz/room.go`·`api/room.go`(방 게시 확인 API), `migrations/0015_row_security.sql`·`0017_people_by_slack.sql`·`0018_bot_subjects.sql`(DB 함수), `store/objects.go`(정책)
- 객체에 표지를 붙이는 규칙과 저장소 접근 목록은 `markings.md`

## 주체와 역할

| 주체 | 통과하는 표지 | 받는 곳 |
|---|---|---|
| `person:<id>` | `person_markings()`의 `repo:`·`team:`, 설정에서 온 `security`·`data:customer`·`pii` | `Decider.As`, 정책 |
| `svc:reconcile-ops` | `security` | 정책만. `Decider.As`는 거부함 |
| `team:<slug>` | `team_markings()`의 `repo:`·`team:`, 설정에서 온 `security`·`data:customer` | `Bots.As`(예약 실행의 소유 팀), 정책. `Decider.As`는 거부함 |
| 그 밖(`bot:`, 빈 값, 모르는 사람과 팀, 퇴사자) | 없음. 아무 행도 보이지 않음 | 봇은 요청자나 소유 팀을 주체로 읽음(「봇이 읽을 때」) |

| 역할 | 가지는 조건 |
|---|---|
| `admin`, `analyst`, `oncall`, `ontology-editor`, `release-approver`, `security-approver`, `security-oncall` | 설정의 그룹 가운데 하나의 구성원. 하위 팀의 구성원도 포함 |
| `member` | 물어본 팀이나 그 하위 팀의 구성원. 설정에 적지 않음 |
| `viewer` | 아는 사람이면 모두. 물어볼 수 없음 |

- 팀을 함께 물으면 역할이 있고 그 팀의 구성원이기도 해야 참
- 역할은 객체를 보는 권한을 넓히지 않음. `admin`도 표지를 통과하지 못하면 보지 못함
- 화면과 응답은 「없음」과 「볼 수 없음」을 구분하지 않음

### 역할 설정 `authz_roles.v1`

```json
{
  "api_version": "authz_roles.v1",
  "roles": {
    "admin": ["team:platform-admins"],
    "analyst": [],
    "oncall": ["team:oncall"],
    "ontology-editor": ["team:platform"],
    "release-approver": ["team:release"],
    "security-approver": ["team:security"],
    "security-oncall": ["team:security"]
  },
  "markings": {
    "security": ["team:security"],
    "data:customer": [],
    "pii": ["team:platform-admins"]
  }
}
```

- 아무에게도 주지 않으면 `[]`를 적음. 이름이 빠지거나 `null`이면 오류
- 그룹의 이름은 예시임. 실제 대응은 #3이 정함
- DB에 없는 팀을 적으면 그 역할은 아무도 갖지 못함
- 설정은 `authz.ReadConfig`로 읽고 `authz.NewDecider`에 넘김. `authz/testdata/roles.json`이 위 예시와 같고 테스트와 로컬 실행이 씀
- 설정은 프로그램이 시작할 때 한 번 읽음. 바꾸면 다시 띄워야 함

## API에서 객체 읽기

```go
err := decider.As(ctx, "person:123", func(tx pgx.Tx, s authz.Subject) error {
	rows, err := tx.Query(ctx, "SELECT o.id FROM obj_repo o WHERE "+s.Filter("o", 1), s.Markings())
	...
})
```

- `As`가 트랜잭션의 설정 값 `ontology.subject`와 `ontology.role_markings`에 주체를 적고 정책이 그 값을 읽음. 트랜잭션이 끝나면 사라지므로 연결을 다시 쓰는 다음 요청에 남지 않음
- `Filter`를 빠뜨려도 정책이 같은 규칙으로 거름. `As`를 거치지 않은 질의는 0행
- DB에는 `ontology_api`로 접속함. 표 소유자나 superuser의 접속에는 행 보안이 걸리지 않아 `As`가 `ErrUnprotected`로 거부함
- `ontology_api`로 행을 고치거나 `RETURNING`, `ON CONFLICT DO UPDATE`를 쓰려면 그 행이 보여야 함. 새 행은 표지와 상관없이 들어감

## 봇이 읽을 때

```go
bots, err := authz.NewBots(decider, publicKeys, []string{"slack:T0EXAMPLE", "jira:example.atlassian.net"})
err = bots.As(ctx, token, authz.ScopeQuery, "open_issues", func(tx pgx.Tx, s authz.Subject, c authz.Claims) error {
	// Decider.As와 같이 s.Filter를 넣어 읽음
})
```

`Bots.As`의 순서

1. 토큰 검증. 형식은 bot-runtime의 [wltoken.v1](https://github.com/bot-loop/bot-runtime/blob/main/docs/design/tasks/rt-wltoken.md)
2. 부른 질의가 토큰의 `queries`에, 제안할 액션이 `actions`에 있는지 확인
3. 읽기 권한의 기준이 되는 주체를 정함

| 토큰 | 주체 |
|---|---|
| `on_behalf_of`가 있음 | 그 계정의 `Person` |
| 없고 `trigger`가 `schedule` | 정의의 소유 팀 `team:<owner>` |
| 없고 `trigger`가 그 밖 | `ErrNoRequester`. 봇이나 소유 팀의 권한으로 대신하지 않음 |

4. 주체의 표지에서 봇의 `data_scope`가 허용하지 않는 것을 뺀 뒤 트랜잭션을 엶. 정책도 좁힌 표지로 거름

| 표지 | `internal` | `customer` |
|---|---|---|
| `repo:`, `team:`, `security` | 주체가 통과하면 통과 | 같음 |
| `data:customer` | 못 봄 | 주체가 통과하면 통과 |
| `pii` | 못 봄 | 못 봄. 봇 정의에 이것을 허용하는 항목이 없음 |

- 봇의 `Subject.Holds`는 늘 거짓. 요청자가 승인 역할을 가져도 봇은 갖지 않음
- 토큰의 `scope`는 `query`나 `propose` 중 하나. ADR-0003의 「봇 토큰에는 `propose` 범위만」은 `wltoken.v1`이 바꿈. 승인과 실행의 범위는 없음
- `data_scope: customer`인 봇이 사내 모델만 쓰는지는 bot-runtime의 `botdef lint`가 봄

### 요청자의 계정

- `slack:<팀>/<사용자>`, `github:<login>`, `jira:<사이트>/<accountId>`를 `people_by_account()`로 찾음. GitHub 로그인만 대소문자를 구분하지 않음
- `Person`에는 도구 ID만 있고 어느 Slack 팀과 Jira 사이트의 것인지는 없음. `NewBots`의 `sites`에 적은 곳의 계정만 받음
- 맞는 `Person`이 없거나 둘 이상이거나 퇴사자면 `ErrUnknownSubject`

### 소유 팀의 표지

- `team:`은 그 팀과 상위 팀. 그 팀의 구성원이 통과하는 것과 같음
- `repo:`는 그 팀이나 상위 팀이 `repo_owned_by`로 소유하고, 그 팀이나 하위 팀의 재직 중인 구성원이 한 명이라도 접근 목록에 있는 저장소
  - 접근 목록에는 사람만 있어 팀의 GitHub 권한을 바로 알 수 없음. 소유만 보면 권한을 거둔 뒤에도 CODEOWNERS에 남은 팀이 읽고, 구성원만 보면 한 사람이 개인적으로 받은 저장소까지 열림
  - `path_owned_by`(일부 경로의 소유)는 보지 않음

### 토큰 계약의 사본

- `authz/wltoken.v1.json`, `authz/testdata/wltoken.vectors.json`은 bot-runtime cb3790a의 `schema/wltoken.v1.json`, `testdata/wltoken/vectors.json`을 그대로 복사한 것. `TestBotTokenContractIsPinned`가 SHA-256을 봄
- 벡터의 키는 RFC 7515와 7517에 실린 시험 키. 운영에서 쓰지 않음
- 공개 키를 바꾸는 동안에는 PEM 블록 둘을 이어 붙임. 파일은 시작할 때 한 번 읽음

### 부르는 쪽이 지킬 것(#28, #31)

| 오류 | 응답 |
|---|---|
| `ErrTokenUntrusted`, `ErrTokenExpired`, `ErrTokenAudience`, `ErrTokenInvalid` | 401 |
| `ErrBotScope`, `ErrNoRequester`, `ErrUnknownSubject`, `ErrOtherBot` | 403 |
| 그 밖 | 503. 원인은 로그에만 적음 |

- 공개 키의 경로와 `sites`를 설정에서 읽어 `NewBots`에 넘김
- 제안의 `requested_by`는 `Claims.Subject`로 채움. 본문이 봇을 적었으면 `Claims.CheckBot`으로 견줌
- `Claims.ApprovalID`가 있으면 그 제안의 `requested_by`가 `Claims.Subject`와 같은지, 승인됐는지 확인

## DB 함수

| 함수 | 부르는 역할 | 돌려주는 값 |
|---|---|---|
| `passed_markings()` | `ontology_api` | 지금 트랜잭션의 주체가 통과하는 표지. 모르는 주체면 NULL |
| `person_accounts(person)` | `ontology_api` | 도구 ID 셋. 주체가 `pii`를 통과하지 못하거나 그 사람이 보이지 않으면 0행 |
| `object_history(kind, object)` | `ontology_api` | 지난 상태. `kind`는 `obj_`로 시작하는 표 이름. 지금 행이 없거나 보이지 않으면 0행이고, 가림 열은 `state`에서 빠짐. 객체 표가 아니면 `undefined_table` |
| `people_by_account(tracker, accounts)` | `ontology_api`, `ontology_sync_issue` | `slack`, `github`(소문자), `jira`의 계정과 이어진 `Person`의 ID. 두 사람의 계정이면 뺌 |
| `people_by_slack(users)` | `ontology_api` | Slack 사용자 ID에 이어진 `person:<id>`. 모르는 ID, 두 사람에게 있는 ID, 지운 사람은 빠짐. 퇴사자는 가명 처리에서 ID가 지워짐 |
| `issue_owner(issue)` | `ontology_api` | 이슈의 `tracker`, `key`, 저장소의 `full_name`, `observed_at`. 표지로 거르지 않음. `query.md` 「`GET /v1/issues/{id}`」 |
| `open_repos()`, `id_repo(object)` | `ontology_api`, `ontology_analyst` | 공개라고 확인된 저장소, ID에 든 저장소. 정책의 식이 부름 |
| `markings_complete(object, markings)` | `ontology_api`, `ontology_analyst` | 표지가 빠진 비공개 객체면 거짓(`markings.md`) |
| `subject_markings`, `team_markings`, `policy_shape`, `keep_policy`, `protect_rows` | 없음 | 위 함수와 권한 SQL이 부름 |

- 이력도 지금 행의 표지로 판단함. 비공개로 바뀌기 전의 이력에는 빈 표지가 남아 있음
- 정책이 API에서 받아 믿는 값은 주체의 ID와 역할의 표지 셋뿐임. `repo:`와 `team:`은 DB가 다시 계산하고, `ontology.role_markings`에 넣은 것은 버림
- `passed_markings()`의 `IS NOT NULL`을 지우면 안 됨. `NULL || 배열`은 그 배열이라 모르는 주체가 표지 없는 객체를 봄

## 정책

`cmd/grants-gen`이 권한과 함께 만듦(`sql/grants.sql`). `<완전>`은 `authz.Complete`가 만드는 조건이고 `markings_complete()`와 결과가 같음

| 표 | 정책 | 보이는 행 |
|---|---|---|
| `obj_*` | `analyst` | `ontology_analyst`에게 표지가 없고 `<완전>`인 객체 |
| `obj_*` | `api` | `ontology_api`에게 표지를 모두 통과하고 `<완전>`인 객체 |
| `obj_*`, `link_*` | `work` | `ontology_derive`와 그 표를 쓰는 `ontology_sync_*`에게 모든 행 |
| `link_*` | `read` | `ontology_analyst`와 `ontology_api`에게 양 끝 객체가 모두 보이는 링크 |
| `proposal_event` | `read` | `ontology_api`에게 그 제안이 보이는 사건 |
| `*_history` | 없음 | 소유자만 읽고 씀. `object_history()`로 읽음 |

- 가림 표지가 붙은 열은 그 열을 쓰는 수집기만 `SELECT`할 수 있음. `ontology_api`는 `Person`의 도구 ID를 `person_accounts()`로 읽고, `Commit.author_login`과 `PullRequest.author`는 읽지 못함(`query.md` 「객체의 응답」)
- `FORCE ROW LEVEL SECURITY`는 켜지 않음. 표지 함수가 소유자 권한으로 표를 읽으므로 켜면 정책이 자기 자신을 부름
- `keep_policy()`는 정책의 모양과 원래 글을 주석에 적어 두고 같으면 건드리지 않음. 처음 만들거나 바뀐 정책을 다시 만들 때 그 표에 `ACCESS EXCLUSIVE` 잠금을 짧게 잡음
- 표를 파티션으로 바꾸는 마이그레이션 뒤에는 권한 SQL을 다시 적용함. 그 전에는 새 표에 권한과 정책이 없고 링크의 정책이 옛 표를 가리킴
- 객체 표를 지우는 순서는 `migration-gen.md` 「지우기」

## 역할 확인 API

`POST /v1/authz/role-check`. `cmd/api`가 띄움(설정은 `query.md`). 서명은 bot-approval의 `reqauth`이고 호출자는 `approval`만 받음. bot-approval의 클라이언트가 이 이름으로 서명함. 본문은 4KiB까지, 판단의 기한은 1초.

```json
{"subject": "person:123", "roles": ["security-approver", "admin"], "team": "team:payments"}
```

- `roles`는 액션 유형의 승인 역할이고 앞에 적은 것을 먼저 봄. `team`은 제안 대상의 소유 팀이고 없으면 빈 글자. 둘 다 부르는 쪽이 정함

| 상태 | 본문 | 때 |
|---|---|---|
| 200 | `{"allowed":true,"role":"security-approver"}` | 가진 역할이 있음. `role`을 `role_at_decision`에 적음 |
| 200 | `{"allowed":false,"role":""}` | 가진 역할이 없음, 모르는 사람, 퇴사자 |
| 400 | `{"code":"bad_request"}` | JSON이 아님, 모르는 필드, 모르는 역할, 빈 `roles`나 `subject`, 팀 없는 `member` |
| 401 | `{"code":"unauthorized"}` | 서명이 없거나 틀림 |
| 403 | `{"code":"wrong_caller"}` | 서명은 맞지만 `approval`이 아님 |
| 413 | `{"code":"too_large"}` | 본문이 4KiB를 넘음 |
| 503 | `{"code":"role_unavailable"}` | DB에 닿지 못함, 기한을 넘김, 정책이 걸리지 않는 접속 |

- 부르는 쪽은 200이고 `allowed`가 `true`일 때만 승인함. 나머지는 연결 실패를 포함해 모두 거부
- 503의 원인은 로그 `역할을 확인하지 못함`에만 있고 응답에는 없음
- 형식의 원본은 `api/openapi.yaml`

## 방 게시 확인 API

`POST /v1/authz/room-check`. `cmd/api`가 띄움(설정은 `query.md`). 메신저 방에 답을 게시하기 전에 방 구성원 모두가 근거를 볼 수 있는지 확인함(ADR-0003). 서명은 bot-approval의 `reqauth`이고 호출자는 `bot-runtime`만 받음. 본문은 256KiB까지, 근거는 100개까지, 판단의 기한은 3초.

```json
{"members": ["slack:T0EXAMPLE/U0EXAMPLE1", "slack:T0EXAMPLE/U0EXAMPLE2"], "evidence": ["pr:123#45", "doc:678"]}
```

- `members`는 방의 구성원 전부. bot-runtime의 `on_behalf_of`와 같은 `slack:<팀>/<사용자>` 모양이고 팀은 그 사람이 속한 워크스페이스임
- 부르는 쪽은 봇 사용자(`is_bot`)만 뺌. 게스트와 다른 워크스페이스에서 초대한 사람을 빼면 안 됨. 목록을 끝까지 읽지 못했으면 부르지 않고 요청자에게만 보냄
- `evidence`는 `output.v1`의 `evidence_refs`. 근거가 없는 답은 이 API가 판단하지 않음

| 상태 | 본문 | 때 |
|---|---|---|
| 200 | `{"audience":"room"}` | 구성원 모두가 모든 근거를 볼 수 있음 |
| 200 | `{"audience":"requester"}` | 한 사람이라도 근거 하나를 못 봄, 모르는 구성원이 있음, `members`가 빔, 근거가 없거나 모르는 유형임 |
| 400 | `{"code":"bad_request"}` | JSON이 아님, 모르는 필드, `members`가 없거나 `null`, 근거가 없거나 100개를 넘음 |
| 401 | `{"code":"unauthorized"}` | 서명이 없거나 틀림 |
| 403 | `{"code":"wrong_caller"}` | 서명은 맞지만 `bot-runtime`이 아님 |
| 413 | `{"code":"too_large"}` | 본문이 256KiB를 넘음 |
| 503 | `{"code":"room_unavailable"}` | 구성원이나 근거를 확인하지 못함, 기한을 넘김, 정책이 걸리지 않는 접속 |

- 부르는 쪽은 200이고 `audience`가 `room`일 때만 방에 게시함. 나머지는 연결 실패를 포함해 모두 요청자에게만 보냄(bot-runtime#34)
- 누가 무엇을 못 보는지는 응답과 로그에 없음. 이유도 나누지 않아 모르는 구성원과 권한이 없는 구성원이 같은 답을 받음
- 503의 원인은 로그 `방 구성원의 열람 여부를 확인하지 못함`에만 있음

판정(`authz.Room`)

- 구성원을 `people_by_slack()`으로 사람에 잇고 한 명이라도 이어지지 않으면 거짓. 외부에서 초대한 사람은 `Person`이 없어 여기서 걸림
- `NewRoom`에 넘긴 워크스페이스가 아닌 구성원은 이름을 찾지 않고 모르는 사람으로 봄. Slack의 사용자 ID는 워크스페이스가 다르면 같은 사람이라고 볼 수 없음
- 사람마다 통과하는 표지는 「주체와 역할」과 같음. 근거는 구성원 한 명의 `As`로 읽고 나머지는 그 표지로 견줌. 표지가 빠진 비공개 객체는 누구에게도 보이지 않으므로 한 명으로 읽어도 결과가 같음
- 결과는 물어본 때의 것임. 나중에 방에 들어온 사람이 지난 글을 보는 것은 막지 못함

## 오류와 실패 때 동작

| 상황 | 결과 |
|---|---|
| 주체를 정하지 않은 질의, 모르는 주체 | 0행. 오류가 아님 |
| `ontology_api`가 가림 열이나 이력 표를 직접 읽음 | `permission denied` |
| API가 소유자나 superuser로 접속함 | `ErrUnprotected`. 요청마다 실패하고 아무것도 돌려주지 않음 |
| 봇 토큰이 틀림, 정의에 없는 호출, 요청자나 소유 팀을 찾지 못함 | 「부르는 쪽이 지킬 것」의 오류. 요청을 실행하지 않음 |
| DB에 닿지 못함, 트랜잭션 도중의 오류 | 오류를 그대로 돌려줌. 저장해 둔 권한으로 대신 판단하지 않음 |
| 저장소 접근 목록이 24시간 넘게 갱신되지 않음 | 그 저장소의 객체를 아무도 못 봄(`markings.md`) |
| 역할 설정이 틀림 | `ReadConfig`의 오류. 부르는 프로그램이 시작하지 않음 |
| 새 객체 표에 정책이 없음 | 소유자 말고는 읽지 못함. 다음 권한 SQL이 만듦 |
| 손으로 만든 정책, 고친 정책, 꺼진 행 보안 | 다음 권한 SQL이 지우거나 되돌림 |
| 이전 버전의 `reconcile-ops`나 `reconcile`이 새 스키마에서 돎 | 보이는 `IpBlock`이 없어 아무것도 고치지 않고 게이트웨이의 차단을 모두 기록에 없는 것으로 보고함. 새 버전이 뜨면 끝남 |

## 확인

- 한글 이름의 테스트는 `authz/postgres_test.go`의 `TestPostgres` 아래에 있음(CI의 `migrate` 작업). `역할별_권한`은 `store/postgres_test.go`
- `표지별_보임`, `모르는_주체`, `분석가`는 `Filter` 없이 표를 직접 읽어 API를 거치지 않은 질의도 걸러지는지 봄

| 안전장치 | 빼는 방법 | 실패하는 테스트 |
|---|---|---|
| 행 보안 강제 | 권한 SQL에서 `protect_rows()`를 지움 | `행_보안_없는_접속`과 `설정_위조`를 뺀 전부 |
| 행 보안 강제 | `api` 정책을 `USING (true)`로 바꿈 | `표지별_보임`, `주체가_남지_않음`, `모르는_주체`, `보이지_않는_쓰기` |
| 행 보안 강제 | `As`의 `row_security_active` 확인을 지움 | `행_보안_없는_접속` |
| 행 보안 강제 | 이력 표의 `SELECT`를 `ontology_api`에 줌 | `이력`, `역할별_권한` |
| 행 보안 강제 | 링크 정책에서 한쪽 끝을 뺌, `proposal_event`의 정책을 `USING (true)`로 바꿈 | `표지별_보임` |
| 행 보안 강제 | `keep_policy`가 정책의 모양을 견주지 않음, `protect_rows`가 손으로 만든 정책을 남김 | `정책_재적용` |
| 모든 표지 통과 | 정책의 `<@`를 `&&`로 바꾸고 빈 표지를 허용함 | `표지별_보임` |
| 모든 표지 통과 | `Filter`의 `<@`를 같은 식으로 바꿈 | `거름과_정책이_같음` |
| 모든 표지 통과 | `Complete`를 늘 참으로 바꿈, `open_repos()`의 조건을 지움 | `표지별_보임`, `거름과_정책이_같음` |
| 모든 표지 통과 | `object_history()`의 보임 확인을 지움 | `이력` |
| 모든 표지 통과 | `analyst` 정책에서 빈 표지나 `<완전>` 조건을 지움 | `분석가` |
| 모르는 주체 거부 | `passed_markings()`의 `IS NOT NULL`을 지움 | `모르는_주체`, `주체가_남지_않음`, `이력` |
| 모르는 주체 거부 | `As`가 NULL을 빈 표지로 바꿈, `person:` 확인을 지움 | `모르는_주체` |
| 요청 사이에 주체가 남지 않음 | `set_config`의 셋째 인자를 `false`로 바꿈 | `주체가_남지_않음` |
| 설정 값 위조 | `passed_markings()`가 역할의 표지 셋만 받는 조건을 지움 | `설정_위조` |
| 속성 단위 가림 | 가림 열의 `SELECT`를 `ontology_api`에 줌 | `가림_속성`, `역할별_권한` |
| 속성 단위 가림 | `person_accounts()`의 `pii` 확인이나 `object_history()`의 열 거르기를 지움 | `가림_속성` |
| 봇의 교집합 | `as`가 `allowed`로 거르지 않음, `botMarkings`의 `internal`에 `data:customer`를 더함 | `봇_교집합` |
| 봇의 교집합 | 요청자 대신 소유 팀을 주체로 씀 | `봇_교집합`, `봇_요청자` |
| 봇의 교집합 | `allows`를 보지 않음 | `TestBotRefusedBeforeDatabase` |
| 봇의 교집합 | `Subject.bot`을 켜지 않음 | `봇_교집합` |
| 요청자 없는 트리거 거부 | `subject`가 `schedule`이 아니어도 소유 팀을 줌 | `TestBotRefusedBeforeDatabase`, `봇_거부` |
| 요청자 없는 트리거 거부 | 스키마에서 `human`의 `on_behalf_of` 필수를 지움 | `TestBotTokenContractIsPinned`, `TestBotTokenVectors`, `TestBotRefusedBeforeDatabase` |
| 요청자의 계정 | `sites`를 보지 않음 | `TestBotRefusedBeforeDatabase` |
| 소유 팀의 저장소 | `team_markings()`에서 소유나 구성원의 읽기 권한 중 하나를 보지 않음 | `봇_예약_실행` |
| 역할 확인의 거부 | 오류를 200으로 돌려줌, 서명이나 호출자를 보지 않음, 기한을 지움 | `TestRoleCheck` |
| 구성원 조회 실패 때 개인 전송 | `AllCanRead`가 조회 오류를 참으로 돌려주거나 무시함, 빈 구성원의 확인을 지움 | `TestRoom_AllCanRead` |
| 구성원 조회 실패 때 개인 전송 | `RoomCheck`가 오류를 무시함 | `TestRoomCheck` |
| 외부 초대 구성원 포함 | 이어지지 않은 구성원이나 다른 워크스페이스의 구성원을 빼고 판정함 | `TestRoom_AllCanRead`, `방` |
| 외부 초대 구성원 포함 | `people_by_slack()`이 겹친 ID나 지운 사람을 돌려줌 | `방의_Slack_ID` |
| 방 구성원 모두 | 첫 사람만 견줌, 없는 근거를 건너뜀 | `TestRoom_AllCanRead`, `방` |

## 한계

- `ontology_api`는 `people_by_slack()`으로 Slack 사용자 ID가 누구인지 확인할 수 있음. 반대로 사람의 ID에서 Slack 사용자 ID를 찾으려면 `pii`가 필요함
- 구성원이 많은 방은 방 게시 확인이 3초 안에 끝나지 않아 503이 되고 요청자에게만 보내게 됨. 로컬 컨테이너(postgres:18.7)에 사람 9,000명과 저장소 접근 목록 500개를 넣고 근거 100개로 잰 시간은 구성원 100명에 0.3~0.5초, 1,000명에 3.3~3.9초. 같은 장비에서 다른 작업이 함께 돌 때는 1,000명에 7~19초
- `Person`이 있는 게스트는 직원과 똑같이 표지로만 판단함. 표지 없는 객체는 볼 수 있는 것으로 봄
- `ontology_api`의 비밀번호를 가진 쪽은 `ontology.subject`를 마음대로 정할 수 있음. 행 보안은 API의 실수를 막고, 비밀번호가 샌 것은 막지 못함
- 그룹에서 뺀 사람은 IdP 동기화(1시간) 뒤에 역할을 잃음. 급하면 `collector idp`를 실행함
- 하위 팀의 구성원이 상위 팀의 `member`이자 상위 팀에 준 역할도 가짐
- `trigger`가 `schedule`인 토큰을 받은 쪽은 그 봇의 소유 팀 권한으로 읽음. 토큰을 발급하는 디스패처의 서명 키를 가진 쪽은 아무 사람과 팀의 권한으로 읽을 수 있음
- 토큰은 만료 전에 하나만 폐기할 수 없음. 요청이 시작할 때만 만료를 봄
- 소유 팀의 이름은 봇 정의의 `owner`와 IdP 그룹의 slug가 같아야 이어짐. 다르면 예약 실행이 거부됨
- 끝 객체가 아직 저장되지 않은 링크는 누구에게도 보이지 않음
- `ontology_derive`와 `ontology_sync_*`는 표지와 상관없이 자기 표의 모든 행을 읽음
- 손으로 만든 정책에 주석까지 달면 권한 SQL이 지우지 않음. 주석이 없는 것만 손으로 만든 정책으로 봄
- 확인하지 못한 것: PgBouncer를 거친 접속(연결 하나짜리 `pgxpool`로만 봄), 읽기 복제본의 `ontology_analyst`, 실제 데이터 크기에서의 시간(#39)
