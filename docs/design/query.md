# 객체 집합 질의 API

- 이슈: #27. 근거: ADR-0003, `architecture.md` 「질의」. 정한 이유와 설계할 때 잰 시간은 `tasks/on-query-api.md`
- 코드: `api/query.go`(처리기), `api/plan.go`(요청을 SQL로 바꿈, 커서, `stale`), `api/issue.go`(이슈 조회), `cond/cond.go`(조건 문법), `cmd/api`(서버), `migrations/0019_query.sql`
- 형식의 원본은 `api/openapi.yaml`

## `POST /v1/query`

- 호출자는 `ontology-ui`만. 서명은 bot-approval의 `reqauth`이고 `subject`는 화면 서버가 확인한 사람
- 아는 사람이면 역할과 상관없이 질의함. 결과에는 그 사람이 볼 수 있는 객체만 듦(`authz.md`)
- 볼 수 없는 객체는 링크 따라가기, 링크 조건, 세기, 상한의 판단에서도 빠짐. 빠진 것이 있는지와 그 수는 알려 주지 않음

본문은 64KiB까지. 모르는 필드와 겹친 이름은 거부함.

```json
{
  "subject": "person:123",
  "type": "PullRequest",
  "where": ["state=open", "Repo.full_name=acme/api"],
  "follow": [{"link": "pr_contains", "where": ["committed_at>=7d"]}],
  "order": "-committed_at",
  "limit": 100,
  "time_zone": "Asia/Seoul"
}
```

| 필드 | 뜻 | 없을 때 |
|---|---|---|
| `subject` | 화면 서버가 확인한 사람. 필수 | |
| `type` | 시작하는 객체 유형. `types/`의 `name`. 필수 | |
| `where` | 조건의 목록. 모두 맞는 객체만 고름 | 전부 |
| `follow` | 차례로 따라갈 링크. 결과는 마지막에 닿은 유형의 객체이고 겹치지 않음 | 시작한 유형 |
| `follow[].link` | `links/`의 `name`. 필수 | |
| `follow[].reverse` | 참이면 `to`에서 `from`으로 감 | `false` |
| `follow[].to` | 닿을 유형. 그 링크로 갈 수 있는 유형이 둘 이상이면 필수 | 하나뿐인 유형 |
| `follow[].depth` | 같은 링크를 몇 번까지 건널지. 2 이상은 양 끝이 같은 유형일 때만(`calls`). 1번에서 `depth`번까지 닿은 객체의 합집합. 0은 없는 것과 같음 | 1 |
| `follow[].where` | 닿은 객체에 거는 조건. `depth`가 2 이상이면 지나가는 객체에는 걸지 않음 | 전부 |
| `count` | 있으면 객체 대신 열의 값마다의 수를 돌려줌. 빈 목록이면 전체 수 한 줄 | 객체를 돌려줌 |
| `order` | 정렬할 속성. 앞에 `-`를 붙이면 큰 것부터. 빈 값은 어느 쪽이든 뒤로 가고 같은 값은 ID 순서 | `id` |
| `limit` | 한 쪽의 객체 수. 1에서 10,000. 0은 없는 것과 같음 | 100 |
| `cursor` | 앞 응답의 `next` | 첫 쪽 |
| `time_zone` | IANA 시간대. 조건과 세기의 날짜를 가름. `Local`은 거부 | `UTC` |

- `null`은 없는 것과 같음
- 지워진 객체(`deleted_at`)는 시작, 중간, 끝, 링크 조건 어디에도 들지 않음
- 정의에서 `deprecated`인 유형, 링크, 속성은 없는 것으로 봄

### 조건

`<속성><연산자><값>`. 연산자는 `>=`, `<=`, `!=`, `=`, `>`, `<`이고 앞에서부터 찾음(`cond.Split`).

| 속성의 형식 | 받는 연산자와 값 |
|---|---|
| `string`, `enum` | `=`, `!=` |
| 목록(`list: true`) | `=`는 값이 목록에 있음, `!=`는 없음 |
| `int`, `float` | 여섯 모두. 수가 아닌 값은 오류 |
| `bool` | `=`, `!=`와 `true`, `false` |
| `timestamp`, `date` | 여섯 모두. 값은 CLI와 같은 `2026-12-01`, `2026-12-01T09:00`, `2026-12-01T09:00:00`, `2026-12-01T09:00:00+09:00`, `7d`, `4w`. 값이 가리키는 구간을 통째로 넣거나 뺌. `date`에는 시각이 붙은 값을 쓰지 못함 |
| `json` | 받지 않음 |

- 값 없이 쓴 `=`는 빈 것, `!=`는 있는 것. 글자는 `NULL`과 빈 글자, 목록은 `NULL`과 빈 목록을 모두 빈 것으로 봄
- `!=`는 `=`의 여집합이라 값이 `NULL`인 객체도 듦. 크기 비교에는 `NULL`이 들지 않음
- 쓸 수 있는 속성은 정의의 속성과 `id`, `source_system`, `observed_at`. `source_version`, `deleted_at`, `markings`와 가림 표지가 붙은 속성은 없는 속성으로 답함
- `<유형>.<속성><연산자><값>`은 링크 하나로 이어진 객체에 거는 조건. 유형의 이름은 정의의 `name`(`Repo.full_name=acme/api`)
  - 같은 유형에 건 조건은 이어진 객체 하나가 모두 맞아야 함
  - 두 유형을 잇는 링크가 하나가 아니면 오류. `Repo`와 `Team`(`repo_owned_by`, `path_owned_by`)은 `follow`로 물음
  - 양 끝이 같은 유형인 링크(`calls`)는 `from`에서 `to`로 건넘. 반대쪽은 `follow`의 `reverse`로 물음
  - 한 번만 건넘. `Repo.Team.name=a`는 오류

CLI와 다른 점

| 조건 | CLI(저널) | API |
|---|---|---|
| 글자 속성의 `title=`, `title!=` | 빈 글자만 비교하고 `NULL`은 `title!=`에 듦 | `NULL`도 빈 것으로 봄 |
| 수가 아닌 값의 `attempts=abc` | 0개 | 400 |
| 시각 속성의 `started_at=2026-12-01` | 저장된 밀리초의 글자와 비교함 | 그날 하루 |
| 시간대를 적지 않은 시각 | 그 기계의 시간대 | `time_zone` |
| 종류의 이름 | `schema.yaml`의 `run`, `step` | `ontology.v1`의 `BotRun` 등 |

### 객체의 응답

```json
{
  "objects": [
    {
      "type": "Commit",
      "id": "commit:R_kgDOexample@0a1b2c",
      "observed_at": "2026-12-25T03:00:00.123456Z",
      "stale": null,
      "properties": {"author_login": null, "committed_at": "2026-12-25T02:58:11+00:00", "message_title": "제목", "paths_ref": null, "sha": "0a1b2c"}
    }
  ],
  "next": ""
}
```

- `properties`에는 그 유형의 속성이 모두 있음. 공통 속성 여섯과 `deprecated`는 뺌. `null`은 값이 없거나 볼 수 없는 것이고 둘을 구분하지 않음
- 가림 속성 가운데 `Person`의 도구 ID는 `pii`를 통과한 사람에게만 값이 있음. `Commit.author_login`과 `PullRequest.author`는 누구에게나 `null`
  - `authored`로 이어진 `Person`의 `github_login`과 같은 값이라 `pii`를 붙임. 누가 썼는지는 `authored`를 거꾸로 따라가 `Person`의 ID로 읽음
  - 값을 돌려주는 DB 함수는 두지 않음. 지금 이 값을 읽는 기능이 없고, `pii`를 통과한 사람은 이어진 `Person`에서 같은 로그인을 읽음
- 결과가 없으면 `{"objects":[],"next":""}`와 200. 볼 수 없어서 빈 것도 같음
- `next`가 비어 있으면 마지막 쪽. 있으면 같은 질의에 `cursor`로 넣음. `limit`은 바꿔도 되고 나머지가 다르면 400
- 커서는 base64url로 적은 JSON이고 넷을 담음: `cursor`와 `limit`을 뺀 질의의 SHA-256 앞 16바이트, 첫 쪽의 시각, 마지막 객체의 정렬 값, 그 ID
  - `7d` 같은 상대 시각은 첫 쪽의 시각에서 셈
  - 서명하지 않음. 고쳐도 자리만 바뀌고 권한은 쪽마다 다시 봄
  - 쪽 사이에 정렬 값이 바뀐 객체는 빠지거나 두 번 나올 수 있음

### `stale`

- 마지막으로 출처와 맞춘 때(`observed_at`)가 그 유형의 `freshness.reconcile`의 두 배보다 오래됐으면 참. 재대조가 한 번 빠지면 참이 됨
- 한 배로 두면 재대조가 도는 동안의 객체까지 참이 됨. 이벤트의 목표(`event_p95`)로는 바뀌지 않은 객체와 놓친 객체를 가리지 못함
- 재대조가 더 읽지 않는 객체는 `null`. 아래 표의 조건은 `collect/reconcile`과 `collect/ops`가 다시 읽는 객체를 고르는 조건과 같음

| 유형 | 참이나 거짓이 되는 객체 |
|---|---|
| `Repo`, `Service`, `Issue`, `Person`, `Team`, `Unit`, `Endpoint`, `Doc`, `Bot` | 전부 |
| `PullRequest` | `state`가 `open`이거나 빔 |
| `CheckRun` | `status`가 `completed`가 아님 |
| `Alert`, `Incident` | `resolved_at`이 빔 |
| `Deploy` | `finished_at`이 빔 |
| `IpBlock` | `removed_at`이 빔 |
| `Mute` | `until`이 지나지 않음 |
| `Commit`, `Finding`, `BotRun`, `Thread`, `Proposal`, `Approval`, `Execution`, `Outcome` | 없음. 늘 `null` |

- `Commit`은 재대조가 최근 7일만 읽고 커밋의 내용은 바뀌지 않아 기록으로 봄
- 이 표에 없는 유형이 생기면 `TestQueryStaleCoversTypes`가 실패함

### 세기의 응답

`"count": ["started_at:week", "env"]`

```json
{"counts": [{"values": ["2026-12-21", "prod"], "count": 3, "observed_at": "2026-12-25T03:00:00Z", "stale": false}]}
```

- 열은 속성 이름. `timestamp` 하나는 `:day`, `:week`(월요일부터), `:month`로 묶을 수 있고 값은 `time_zone`에서 그 묶음의 첫날
- 값은 속성의 형식 그대로임(수, 참거짓, 글자). `json`과 목록 속성은 세지 못하고 같은 열을 두 번 적지 못함
- 줄의 순서는 값의 순서. 객체가 없는 묶음은 나오지 않음. CLI의 많은 순서와 0인 묶음은 부르는 쪽이 채움
- `observed_at`은 줄에 든 객체 가운데 가장 오래된 것, `stale`은 하나라도 참이면 참, 모두 `null`이면 `null`
- `count: []`는 언제나 한 줄. 0개면 `{"values":[],"count":0,"observed_at":null,"stale":null}`
- 세는 객체의 수에는 상한이 없음. 값의 줄이 1만을 넘으면 오류
- `order`, `cursor`와 함께 쓰면 400. `limit`은 무시함

### 상한

| 상한 | 넘으면 | 판단하는 곳 |
|---|---|---|
| 링크 4단계 | 422 `too_many_steps` | 문장을 만들 때. DB에 닿지 않음 |
| 결과 1만 개 | 422 `too_many_objects` | DB가 10,001개에서 멈춘 수를 보고 API가 버림 |
| 10초 | 504 `query_timeout` | 요청의 `context`와 `statement_timeout`([문서](https://www.postgresql.org/docs/18/runtime-config-client.html)) |

- 셋 다 일부 결과를 함께 주지 않음
- `too_many_objects`는 주체에게 보이는 객체로만 판단함. 숨은 객체가 1만 개를 넘게 해도 오류가 나지 않음
- 단계는 `follow`의 `depth`의 합에 링크 조건의 유형 수를 더한 것. `follow[].where`의 링크 조건도 셈
- 1만 개는 링크를 모두 따라간 뒤 남은 객체의 수이고 세기에서는 값의 줄 수임. `limit`이 작아도 쪽마다 전체를 봄
- 10초에는 연결을 기다린 시간과 권한 계산이 듦

### 오류

본문은 `{"code":"..."}`. `bad_request`에만 부르는 쪽이 고칠 것을 적은 `reason`이 붙을 수 있음.

| 상태 | `code` | 때 |
|---|---|---|
| 400 | `bad_request` | JSON이 아님, 모르는 필드, 없는 유형·링크·속성, 읽을 수 없는 조건, 틀린 `order`·`limit`·`cursor`·`time_zone`, DB가 값을 거부함(SQLSTATE 22로 시작) |
| 401 | `unauthorized` | 서명이 없거나 틀림 |
| 403 | `wrong_caller` | `ontology-ui`가 아님 |
| 403 | `unknown_subject` | `person:`이 아님, 모르는 사람, 퇴사자 |
| 413 | `too_large` | 본문이 64KiB를 넘음 |
| 422 | `too_many_steps`, `too_many_objects` | 상한을 넘음 |
| 503 | `query_unavailable` | DB에 닿지 못함, 행 보안이 걸리지 않는 접속(`ErrUnprotected`), 정의와 DB의 열이 다름, 그 밖의 오류 |
| 504 | `query_timeout` | 10초를 넘음 |

- `reason`에는 요청에 든 글자와 정의의 이름만 넣음. DB의 오류 문구는 넣지 않음
- 503과 504의 원인은 로그 `질의하지 못함`에 `code`, `error`로 남김. 조건의 값과 주체는 로그에 적지 않음
- 부르는 쪽은 504를 그대로 다시 부르지 않고 조건을 좁힘. 503은 다시 불러도 됨

## 문장

- 객체를 고르는 자리마다 `<별명>.deleted_at IS NULL`과 `Subject.Filter`를 넣음. `visible()` 하나로만 만듦
- 값은 모두 매개변수이고 이름은 정의에서 찾은 것만 `pgx.Identifier`로 감싸 넣음
- `As`를 부르기 전에 빈 `Subject`로 한 번 만들어 봄. 틀린 질의와 단계 초과가 DB에 닿지 않음
- 단계마다 ID만 담은 `WITH ... AS MATERIALIZED` 하나. 마지막 단계에서 10,001개까지만 읽어 상한을 보고 한 쪽의 속성을 읽음
- 트랜잭션마다 `statement_timeout`(남은 시간), `TimeZone`(`UTC`), `jit`(`off`)을 정함. 트랜잭션이 끝나면 사라짐

## `GET /v1/issues/{id}`

bot-approval이 `close_issue`를 누를 때 소유 팀을 찾으려고 읽음. 형식은 bot-approval `docs/gate-api.md` 「이슈 조회 API 응답 형식」이 원본.

```json
{"id":"issue:I_kwDOexample","tracker":"github","key":"acme/api#1","repo":"acme/api","stale":false}
```

| 상태 | `code` | 때 |
|---|---|---|
| 200 | | `repo`는 `issue_in`으로 이어진 지워지지 않은 `Repo`의 `full_name`. 없으면 빈 글자 |
| 401, 403 | `unauthorized`, `wrong_caller` | 호출자는 `approval`만. bot-approval의 클라이언트가 이 이름으로 서명함 |
| 404 | `unknown_issue` | 없음, 지워짐, ID가 `^issue:[A-Za-z0-9_=-]+$`가 아님 |
| 413 | `too_large` | 본문이 4KiB를 넘음. 본문은 없어도 됨 |
| 503 | `issue_unavailable` | 1초 안에 읽지 못함. 원인은 로그에만 |

- 비공개 저장소의 이슈도 답해야 승인자를 판단할 수 있음. `approval`에 표지를 주면 모든 저장소의 모든 속성이 열리므로 값 넷만 돌려주는 DB 함수 `issue_owner(issue)`를 씀
- 제목, 담당자 같은 다른 속성은 돌려주지 않음
- `stale`은 위와 같은 규칙. `Issue`는 1시간의 두 배라 늘 참이나 거짓임
- `issue_in`이 둘 이상이면 저장소를 하나로 정하지 못해 503

## 설정

| 환경 변수 | 값 |
|---|---|
| `ONTOLOGY_API_LISTEN_ADDRESS` | `<주소>:<포트>`. 필수 |
| `ONTOLOGY_API_DATABASE_URL` | `ontology_api`로 접속하는 주소. 필수. `reconcile`이 쓰는 이름과 같음. 비밀번호는 `passfile=<파일>` |
| `ONTOLOGY_ROLES_FILE` | `authz_roles.v1` 파일. 필수 |
| `ONTOLOGY_CALLER_KEYS_FILE` | 호출자마다 키 하나나 둘. 필수. bot-approval의 `APPROVAL_CALLER_KEYS_FILE`과 같은 모양 |
| `ONTOLOGY_SLACK_WORKSPACE` | `Person.slack_user_id`가 속한 Slack 워크스페이스의 ID(`T`나 `E`로 시작). 필수. 방 게시 확인이 다른 워크스페이스의 구성원을 가려냄 |
| `ONTOLOGY_DEFINITIONS_DIR` | `types/`, `links/`, `schema/`가 있는 폴더. 비면 지금 폴더 |

```json
{"approval": ["<16진 64자>"], "bot-runtime": ["<16진 64자>"], "ontology-ui": ["<16진 64자>"]}
```

- 키 파일의 모르는 호출자, 겹친 이름, 빈 목록, 셋 이상의 키, 16진 64자가 아닌 키는 시작 오류. 오류에 키의 글자를 넣지 않음. 빠진 호출자는 허용하고 그 호출자의 요청은 401
- `approval`은 역할 확인과 이슈 조회를 함께 부르는 bot-approval의 이름. 서비스 이름 `bot-approval`을 적으면 모르는 호출자라 시작하지 않음
- 연결 풀은 둘. 질의가 6개까지, 역할 확인, 방 게시 확인, 이슈 조회, `readyz`가 4개까지 씀. 10초짜리 질의가 몰려도 1초 안에 답해야 하는 승인 확인이 연결을 기다리지 않음. 합한 10개는 bot-deploy의 PgBouncer가 `ontology`에 여는 수(`pool_size`)와 같음
- 정의는 `defs`로 읽음. 검사에 걸리면 시작하지 않음
- 경로: `POST /v1/authz/role-check`, `POST /v1/authz/room-check`, `POST /v1/query`, `GET /v1/issues/{id}`, `GET /healthz`, `GET /readyz`. 다른 경로와 메서드는 `http.ServeMux`의 404와 405
- `healthz`는 늘 200. `readyz`는 2초 안에 `SELECT row_security_active('public.obj_person')`이 참이면 200, 아니면 503. 둘 다 서명이 없고 본문이 비어 있음
- 서버의 기한: 머리글 10초, 요청 읽기 10초, 응답까지 30초. `SIGTERM`을 받으면 새 연결을 받지 않고 20초까지 하던 요청을 끝냄
- TLS는 앞의 프록시가 맡음. 이 프로그램은 HTTP로 받음
- 종료 코드: 0 정상 종료, 1 설정이나 실행의 오류, 2 인자가 있음

## 확인

한글 이름의 테스트는 `api/query_postgres_test.go`의 `TestQueryPostgres` 아래에 있음(CI의 `migrate` 작업). 나머지는 `api/query_test.go`

| 안전장치 | 빼는 방법 | 실패하는 테스트 |
|---|---|---|
| 링크 4단계 상한 | `steps > 4`의 비교를 지우거나 5로 바꿈 | `TestQueryStepLimit` |
| 링크 4단계 상한 | 링크 조건을 단계로 세지 않음 | `TestQueryStepLimit` |
| 결과 1만 상한 | `total`의 비교를 지움, `LIMIT`을 10,000으로 바꿈 | `TestQueryPostgres/결과_상한` |
| 결과 1만 상한 | `limit`만큼만 읽고 전체를 세지 않음 | `TestQueryPostgres/결과_상한` |
| 결과 1만 상한 | 세기의 줄 수를 보지 않음 | `TestQueryPostgres/결과_상한` |
| 10초 상한 | `context.WithTimeout`을 지우거나 기한을 늘림 | `TestQueryDeadline`, `TestQueryPostgres/시간_상한` |
| 10초 상한 | `statement_timeout`을 걸지 않음 | `TestQueryPostgres/문장의_상한` |
| 초과는 오류 | 초과 때 읽은 데까지 200으로 돌려줌 | `TestQueryPostgres/결과_상한`, `TestQuery` |
| 빠진 수를 알리지 않음 | 정책과 `Subject.Filter`를 함께 빼서 숨은 객체까지 셈 | `TestQueryPostgres/볼_수_없는_객체`, `TestQueryPostgres/결과_상한` |
| 빠진 수를 알리지 않음 | 응답에 전체 수를 더함 | `TestQuery`, `TestQueryPostgres/조건` |
| 권한의 거름 | `visible`에서 `Subject.Filter`나 `deleted_at` 조건을 뺌 | `TestQueryPlanFilters` |
| 가림 속성 | 조건에서 가림 표지를 보지 않음 | `TestQueryRefusesPlan` |
| 가림 속성 | `Commit.author_login`이나 `PullRequest.author`의 `pii`를 빼고 권한 SQL을 다시 만듦 | `TestQueryRefusesPlan`, `TestQueryPostgres/작성자_로그인`, `authz`의 `가림_속성` |
| 사람만 | `person:` 확인을 지움 | `TestQuerySubjectIsPerson` |

- 정책과 `Subject.Filter`가 같은 규칙이라 하나만 빼면 나머지가 걸러 DB 테스트의 결과는 그대로임. 그래서 문장을 보는 `TestQueryPlanFilters`를 따로 둠. 정책은 `authz`의 테스트가 봄

## 한계

- `ontology-ui`의 키를 가진 쪽은 아무 사람의 권한으로 질의할 수 있음. 화면 서버가 사람을 확인하는 것에 기댐
- 수십만 행을 훑는 질의는 504가 됨. `BotRun`에는 시작 시각 속성이 없어 `observed_at`으로 거르는데 이 열에 인덱스가 없음. 더할 인덱스는 실제 규모를 잰 뒤 #39에서 정함
- 504인지와 걸린 시간은 숨은 행의 수에도 영향을 받음. 응답의 내용으로는 드러나지 않음
- 연결 풀의 상한은 프로세스마다임. 복제본을 셋 띄우면 합이 PgBouncer의 10개를 넘어 질의가 거기서 기다리고, 기다린 시간도 10초에 듦. 승인 확인도 같은 10개를 나눠 씀. bot-deploy에서 풀의 크기를 복제본 수에 맞춰야 함
- `Service`, `Bot`, `Doc`, `Mute`는 수집기가 아직 없음. 손으로 넣은 객체는 시간이 지나면 `stale`이 참이 됨
- `Person`과 이어지지 않은 작성자(봇, 사내에 없는 계정)의 로그인은 `pii`를 통과한 사람도 이 API로 읽지 못함. 필요한 기능이 생기면 `person_accounts()`처럼 표지를 확인하는 함수를 더함
- PR 제목과 커밋 제목에 사람이 적은 로그인은 가리지 못함. 저장소를 읽을 수 있는 사람이 PR 번호나 커밋 해시로 GitHub에서 작성자를 찾는 것도 막지 못함
- 정의가 DB보다 새것이면 그 유형의 질의가 503. 마이그레이션을 먼저 적용하는 배포 순서를 지키면 생기지 않음
- 링크의 속성(`calls_per_h`, `pattern`)과 어느 링크로 닿았는지는 응답에 없음. #34와 #35에서 필요하면 저장된 질의의 응답에 더함
