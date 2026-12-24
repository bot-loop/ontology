# 객체 집합 질의 API 계약

이슈 #27의 구현 계약임. 구현 작업은 이 문서의 형식, SQL의 규칙, 오류의 처리를 그대로 따름.
배경은 ADR-0003, `docs/design/architecture.md` 「질의」, `docs/design/authz.md`에 있음.
기준 코드는 main f6f393e.

## 목표

- 사람 화면이 객체 유형 하나에서 시작해 조건, 링크 따라가기, 세기, 정렬, 쪽 나눔으로 객체를 읽음
- 조건은 지금 CLI의 문법(`outcome=escalated`, `'started_at>=7d'`)을 그대로 받음
- 링크 4단계, 결과 1만 개, 10초를 넘으면 잘린 결과 대신 오류를 돌려줌
- 주체가 볼 수 없는 객체는 결과, 링크 따라가기, 링크 조건, 세기에서 모두 빠짐. 빠진 것이 있는지와 그 수는 응답에 없음
- 객체마다 `observed_at`과 `stale`을 돌려줌
- 온톨로지 API의 실행 파일(`cmd/api`)과 설정을 만듦. #24의 역할 확인 API도 여기서 처음 뜸
- bot-approval이 [#27에 요청한](https://github.com/bot-loop/bot-approval/blob/main/docs/gate-api.md) 이슈 조회 API `GET /v1/issues/{id}`를 만듦

## 범위 밖

| 항목 | 맡는 이슈 |
|---|---|
| 저장된 질의 `GET /v1/queries/{이름}`, 봇 토큰을 받는 경로, `schema.yaml`의 `queries` 이관 | #28. 봇은 이 API를 부르지 못함 |
| 값의 최소, 중앙값, 최대, 합(CLI의 `-stat`)과 기간(`durations`), 조건 묶음(`@이름`), 파생 속성의 정의 | #28. `ontology.v1`에 이 셋의 정의가 없음. `-share`, `-ratio`, `-wide`, `-delta`는 세기의 응답으로 부르는 쪽이 계산함 |
| CLI의 `-api` 모드, CLI 결과와의 비교 | #29. 이 API는 호출자의 키로 서명해야 해서 사람의 CLI가 바로 부르지 못함 |
| 검색(OpenSearch), 부분 일치 | #30 |
| 제안 API `GET /v1/proposals/{id}`와 제안의 쓰기 | #31. 같은 실행 파일에 더함 |
| 방 구성원의 열람 확인 | #26 |
| 지표 `ontology_api_request_duration_seconds`와 경보 | #37 |
| 실제 규모의 지연, 큰 표에 더할 인덱스 | #39 |
| 사람의 SSO(OIDC) 토큰 검증 | 없음. 화면 서버가 사람을 확인하고 `person:<id>`를 넘김 |
| 새 속성의 `backfilling` 표시(`architecture.md` 「장애와 재처리」) | 없음 |
| 지난 시각의 상태 | 없음. DB 함수 `object_history()`는 있음 |

## 정한 것

| 항목 | 정한 것 | 이유 |
|---|---|---|
| 경로 | `POST /v1/query` 하나. 본문이 JSON | 조건에 `=`와 `>`가 들어가고 서명이 본문을 덮음. 유형마다 경로를 만들면 정의를 더할 때마다 OpenAPI가 바뀜 |
| 부르는 쪽 | 호출자 `ontology-ui`만. `reqauth` 서명과 본문의 `subject` | 자유 질의는 사람 화면에만 엶(`architecture.md` 「질의」). 사람의 토큰을 직접 확인할 IdP가 정해지지 않음 |
| 주체 | `person:`만. 핸들러가 접두사를 보고 거부하고 `Decider.As`도 거부함 | 뒤에 `As`가 다른 주체를 받게 바뀌어도 봇이나 팀이 자유 질의를 쓰지 못함 |
| 역할 | 보지 않음. 아는 사람이면 누구나 질의함 | `viewer`가 표지를 통과하는 객체를 읽는 것과 같음 |
| 1만 개를 세는 대상 | 링크를 모두 따라간 뒤 남은, 주체에게 보이는 객체. 세기에서는 값의 줄 | 보이는 것만 세므로 오류가 숨은 객체를 알려 주지 않음. 숨은 것까지 세어 막으면 그 자체가 수를 알려 주는 셈임 |
| 쪽마다의 상한 | 쪽의 크기와 상관없이 매번 결과 전체의 수를 봄 | 첫 쪽은 주고 뒤에서 막으면 받은 것이 잘린 결과가 됨 |
| 전체 수 | 응답에 넣지 않음. 필요하면 `count: []` | 쪽 응답은 `next`만으로 충분함 |
| 4단계를 세는 방법 | `follow`의 `depth`의 합과 링크 조건의 유형 수를 더함 | 링크 조건도 링크를 건넘 |
| 10초 | 요청의 기한 하나. 연결 풀 대기, 권한 계산, 질의를 모두 포함하고 남은 시간을 `statement_timeout`으로도 검 | API가 죽거나 취소 요청이 닿지 않아도 DB가 질의를 멈춤 |
| 권한의 거름 | 객체 표를 읽는 자리마다 `Subject.Filter`와 `deleted_at IS NULL` | `authz.md`의 두 겹. 정책만 믿지 않음 |
| 가림 속성(`pii`) | 응답에는 통과할 때만 값이 있고 아니면 `null`. 조건, 정렬, 세기에는 누구도 쓰지 못함 | 조건으로 쓰면 결과가 있는지로 값을 알아냄 |
| 쪽 나눔 | 정렬 값과 ID를 담은 커서. `OFFSET`을 쓰지 않음 | 사이에 객체가 늘거나 줄어도 남은 자리가 밀리지 않음 |
| 조건 문법의 코드 | 새 패키지 `cond`로 옮겨 CLI와 함께 씀 | 두 벌이면 `4w` 같은 값의 뜻이 어긋남 |
| 정의 | 시작할 때 폴더에서 읽음. 실행 파일에 넣지 않음 | `go:embed`는 위 폴더(`..`)를 넣지 못하고([문서](https://pkg.go.dev/embed)) `types/`에는 YAML만 둘 수 있음 |

## `POST /v1/query`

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
| `follow[].depth` | 같은 링크를 몇 번까지 건널지. 2 이상은 양 끝이 같은 유형일 때만(`calls`). 1번에서 `depth`번까지 닿은 객체의 합집합 | 1 |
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
      "properties": {"author_login": "octocat", "committed_at": "2026-12-25T02:58:11+00:00", "message_title": "제목", "paths_ref": null, "sha": "0a1b2c"}
    }
  ],
  "next": ""
}
```

- `properties`에는 그 유형의 속성이 모두 있음. 공통 속성 여섯과 `deprecated`는 뺌. `null`은 값이 없거나 볼 수 없는 것이고 둘을 구분하지 않음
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
- `json`과 목록 속성은 세지 못함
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
| 503 | `issue_unavailable` | 1초 안에 읽지 못함. 원인은 로그에만 |

- 비공개 저장소의 이슈도 답해야 승인자를 판단할 수 있음. `approval`에 표지를 주면 모든 저장소의 모든 속성이 열리므로 값 넷만 돌려주는 DB 함수를 씀
- 제목, 담당자 같은 다른 속성은 돌려주지 않음
- `stale`은 위와 같은 규칙. `Issue`는 1시간의 두 배라 늘 참이나 거짓임

```sql
-- 이슈의 소유 팀을 찾는 값 넷. bot-approval이 close_issue의 승인을 판단할 때 씀. 표지로 거르지 않으므로 이 값만 돌려줌
CREATE FUNCTION issue_owner(issue text) RETURNS TABLE (tracker text, key text, repo text, observed_at timestamptz)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    SELECT coalesce(i.tracker, ''), coalesce(i.key, ''), coalesce(r.full_name, ''), i.observed_at
      FROM public.obj_issue i
      LEFT JOIN public.link_issue_in l ON l.from_id = i.id
      LEFT JOIN public.obj_repo r ON r.id = l.to_id AND r.deleted_at IS NULL
     WHERE i.id = $1 AND i.deleted_at IS NULL;
$$;

REVOKE ALL ON FUNCTION issue_owner(text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION issue_owner(text) TO ontology_api;
```

- `issue_in`이 둘 이상이면 행이 둘 이상이 됨. 하나를 고르지 않고 503으로 답함

## 문장을 만드는 규칙

- 객체 표를 읽는 별명마다 `<별명>.deleted_at IS NULL AND <Subject.Filter>`를 넣음. 함수 하나(`visible`)로만 만듦
- 값은 모두 매개변수. 글에 들어가는 이름은 정의에서 찾은 것만 쓰고 `pgx.Identifier.Sanitize`로 감쌈
- 매개변수에는 형식을 붙임(`$2::text`, `$3::timestamptz`)
- 단계마다 ID만 담은 `WITH ... AS MATERIALIZED` 하나. 한 단계 안에서 `DISTINCT`로 겹친 객체를 합침

위 예시에 커서가 붙은 요청의 문장. `<보임(o)>`은 위 조건이고 `follow[].where`는 줄임

```sql
WITH s0 AS MATERIALIZED (SELECT o.id FROM "obj_pull_request" o WHERE o."state" = $2::text AND <보임(o)>
       AND EXISTS (SELECT FROM "link_pr_in" l JOIN "obj_repo" ox ON ox.id = l.to_id
                    WHERE l.from_id = o.id AND ox."full_name" = $3::text AND <보임(ox)>)),
s1 AS MATERIALIZED (SELECT DISTINCT o.id FROM s0 s JOIN "link_pr_contains" l ON l.from_id = s.id
       JOIN "obj_commit" o ON o.id = l.to_id WHERE <보임(o)>),
found AS MATERIALIZED (SELECT id FROM s1 LIMIT 10001),
h AS (SELECT count(*) AS total FROM found),
page AS (SELECT o.id, o."committed_at" AS key,
                row_number() OVER (ORDER BY o."committed_at" DESC NULLS LAST, o.id COLLATE "C") AS n
           FROM h, found f JOIN "obj_commit" o ON o.id = f.id
          WHERE h.total <= 10000 AND (o."committed_at" < $5::text::timestamptz
             OR o."committed_at" = $5::text::timestamptz AND o.id COLLATE "C" > $4::text OR o."committed_at" IS NULL)
          ORDER BY n LIMIT 101)
SELECT h.total, p.id, o.observed_at, <stale>, row_to_json((SELECT r FROM (SELECT o."author_login", ...) r))::text, p.key::text
  FROM h LEFT JOIN page p ON true LEFT JOIN "obj_commit" o ON o.id = p.id ORDER BY p.n
```

- `total`이 10,000을 넘으면 `too_many_objects`. `limit`보다 하나 더 읽어 다음 쪽이 있는지 봄
- 정렬 값이 `NULL`인 객체 다음부터는 `key IS NULL AND o.id COLLATE "C" > $n`
- 글자 정렬은 `COLLATE "C"`. DB의 언어 설정이 바뀌어도 커서의 자리가 같음
- `depth`가 2 이상이면 단계마다 `WITH` 하나를 만들고 `UNION`으로 합친 뒤 `follow[].where`를 검
- `Person`의 가림 속성은 `LEFT JOIN LATERAL person_accounts(o.id)`에서 읽음. 다른 유형에 가림 속성이 생기면 `null`을 줌
- 세기는 마지막 단계의 객체에 `GROUP BY`와 `LIMIT 10001`. 묶음은 `date_trunc('week', o."started_at" AT TIME ZONE $n::text)::date`
- 트랜잭션의 첫 문장으로 `set_config(..., true)` 셋을 함. `statement_timeout`은 남은 밀리초(최소 1), `TimeZone`은 `UTC`, `jit`은 `off`
- 문장이 요청마다 달라 `pgx.QueryExecModeDescribeExec`로 보냄. 이름 없는 준비 문장이라 연결의 문장 캐시와 PgBouncer에 쌓이지 않음([pgx 문서](https://pkg.go.dev/github.com/jackc/pgx/v5#QueryExecMode))
- `As`를 부르기 전에 빈 `Subject`로 문장을 한 번 만들어 봄. 틀린 질의와 단계 초과가 DB에 닿지 않음

## Go 공개 인터페이스

`cond/cond.go`

```go
// Operators는 조건의 연산자다. >=를 >로 읽지 않게 긴 것부터 맞춘다.
var Operators = []string{">=", "<=", "!=", "=", ">", "<"}

// Split은 조건을 이름, 연산자, 값으로 나눈다. 연산자가 없으면 op가 비어 있다.
func Split(c string) (name, op, value string)

// TimeRange는 value가 가리키는 구간 [from, to)다. loc은 시간대를 적지 않은 값의 시간대다.
func TimeRange(value string, now time.Time, loc *time.Location) (from, to time.Time, err error)

// SinceMonday는 t의 날이 그 주의 월요일에서 며칠 뒤인지다.
func SinceMonday(t time.Time) int
```

`api/query.go`, `api/issue.go`

```go
// Subjects는 주체를 정한 트랜잭션을 여는 쪽. *authz.Decider가 구현함.
type Subjects interface {
	As(ctx context.Context, id string, f func(pgx.Tx, authz.Subject) error) error
}

// Query는 POST /v1/query.
func Query(subjects Subjects, set defs.Set, keys map[string][]reqauth.Key, log *slog.Logger) http.Handler

// IssueOwner는 GET /v1/issues/{id}. db는 ontology_api로 접속한 풀.
func IssueOwner(db *pgxpool.Pool, set defs.Set, keys map[string][]reqauth.Key, log *slog.Logger) http.Handler
```

- `Query`는 기한을 인자로 받는 `queryWithin(limit, ...)`을 10초로 부름. 테스트가 짧은 기한을 줌
- 서명한 본문을 읽는 함수는 `api/authz.go`의 `signedBody(w, r, keys, caller, limit) ([]byte, bool)`. #26의 PR #102가 같은 함수를 만듦. 먼저 병합됐으면 그것을 쓰고, 아니면 `RoleCheck`에서 꺼내 같은 모양으로 만듦

## `cmd/api`

| 환경 변수 | 값 |
|---|---|
| `ONTOLOGY_API_LISTEN_ADDRESS` | `<주소>:<포트>`. 필수 |
| `ONTOLOGY_API_DATABASE_URL` | `ontology_api`로 접속하는 주소. 필수. `reconcile`이 쓰는 이름과 같음. 비밀번호는 `passfile=<파일>` |
| `ONTOLOGY_ROLES_FILE` | `authz_roles.v1` 파일. 필수 |
| `ONTOLOGY_CALLER_KEYS_FILE` | 호출자마다 키 하나나 둘. 필수. bot-approval의 `APPROVAL_CALLER_KEYS_FILE`과 같은 모양 |
| `ONTOLOGY_DEFINITIONS_DIR` | `types/`, `links/`, `schema/`가 있는 폴더. 비면 지금 폴더 |

```json
{"approval": ["<16진 64자>"], "bot-approval": ["<16진 64자>"], "ontology-ui": ["<16진 64자>"]}
```

- 키 파일의 모르는 호출자, 겹친 이름, 빈 목록, 셋 이상의 키, 16진 64자가 아닌 키는 시작 오류. 오류에 키의 글자를 넣지 않음. 빠진 호출자는 허용하고 그 호출자의 요청은 401
- 연결 풀은 둘. 질의가 6개까지, 역할 확인과 이슈 조회와 `readyz`가 4개까지 씀. 10초짜리 질의가 몰려도 1초 안에 답해야 하는 승인 확인이 연결을 기다리지 않음. 합한 10개는 bot-deploy의 PgBouncer가 `ontology`에 여는 수(`pool_size`)와 같음
- 정의는 `defs`로 읽음. 검사에 걸리면 시작하지 않음
- 경로: `POST /v1/authz/role-check`, `POST /v1/query`, `GET /v1/issues/{id}`, `GET /healthz`, `GET /readyz`. 다른 경로와 메서드는 `http.ServeMux`의 404와 405
- `healthz`는 늘 200. `readyz`는 2초 안에 `SELECT row_security_active('public.obj_person')`이 참이면 200, 아니면 503. 둘 다 서명이 없고 본문이 비어 있음
- 서버의 기한: 머리글 10초, 요청 읽기 10초, 응답까지 30초. `SIGTERM`을 받으면 새 연결을 받지 않고 20초까지 하던 요청을 끝냄
- TLS는 앞의 프록시가 맡음. 이 프로그램은 HTTP로 받음
- 종료 코드: 0 정상 종료, 1 설정이나 실행의 오류, 2 인자가 있음

## 파일별 변경 목록

| 파일 | 바꾸는 것 |
|---|---|
| `cond/cond.go`, `cond/cond_test.go` | 새 파일. `store.go`의 연산자, 시각 값의 표기, `sinceMonday`를 옮김 |
| `store.go` | 위 셋을 `cond`로 바꿈. `timeRange`는 `cond.TimeRange(value, now, time.Local)`을 부르는 한 줄로 남김. CLI의 동작과 `store_test.go`는 그대로 |
| `api/query.go` | 새 파일. 처리기, 상태의 판단, 응답 읽기 |
| `api/plan.go` | 새 파일. 요청을 SQL로 바꾸는 코드, 커서, `stale` |
| `api/issue.go` | 새 파일. 이슈 조회 API |
| `api/authz.go` | `signedBody`(위) |
| `api/query_test.go` | 새 파일. DB가 필요 없는 테스트 |
| `api/query_postgres_test.go` | 새 파일. `integration` 빌드 태그 |
| `api/openapi.yaml` | 경로 둘, 스키마 `Query`, `QueryAnswer`(`objects`나 `counts`), `IssueOwner`, 새 `code`. `Error`에 선택 필드 `reason` |
| `cmd/api/main.go`, `cmd/api/main_test.go` | 새 파일 |
| `migrations/NNNN_query.sql` | 새 파일. 위 `issue_owner()`와 `CREATE INDEX obj_commit_committed_at_idx ON obj_commit (committed_at);`. 번호는 구현할 때 main의 마지막 번호 다음(지금은 0017) |
| `.github/workflows/ci.yml` | `migrate` 작업의 목록에 `./api/...` |
| `README.md` | 「검사」 절의 `migrate` 명령, `-p 1`의 패키지 목록, `api`의 줄. 「수집기」 앞에 `go run ./cmd/api`의 실행 방법 |
| `docs/design/query.md` | 새 파일. 요청, 조건, 응답, `stale`, 상한, 오류, 설정, 안전장치 표를 구현한 결과로 옮김. 코드의 주석이 이 파일을 가리킴 |
| `docs/design/architecture.md` | 「질의」 절에 `query.md`의 링크, 「신선도 목표」의 `stale` 문장에 판정 규칙의 링크 |
| `docs/design/authz.md` | 함수 표에 `issue_owner(issue)`, 역할 확인 API가 뜨는 프로그램(`cmd/api`) |
| `docs/design/object-store.md` | 파일 표에 새 마이그레이션 |

- `go.mod`, `go.sum`은 바뀌지 않음. 필요한 모듈이 이미 있음
- `sql/grants.sql`, `types/`, `links/`, `authz/`, `internal/pgtest/`, 병합된 마이그레이션, `tools/compat/`은 고치지 않음
- 이전 버전의 테스트는 새 함수와 인덱스의 영향을 받지 않아 `compat`의 `skip`에 더할 것이 없음

다른 작업과 겹치는 파일

| 파일 | 다른 작업 | 나누는 방법 |
|---|---|---|
| `api/authz.go`의 `signedBody` | #26(PR #102) | 먼저 병합된 쪽이 만들고 뒤의 쪽은 그대로 씀 |
| `api/openapi.yaml`, `README.md`, `authz.md`, `architecture.md`, `object-store.md` | #26, #25(PR #103) | 각자 자기 경로와 줄만 고침 |
| `migrations/`의 번호 | #26, #25. 셋 다 지금은 0017 | 뒤에 병합하는 쪽이 번호를 올림 |
| `cmd/api/main.go` | #26, #25, #28, #31 | 이 작업은 자기 병합 때 `api`에 있는 처리기를 모두 연결함. `RoomCheck`가 이미 있으면 그 경로, 키의 호출자 `bot-runtime`, Slack 워크스페이스 설정(`ONTOLOGY_SLACK_WORKSPACE`)도 더함. 뒤에 병합되는 작업은 자기 경로를 더함 |
| 봇 토큰의 공개 키와 `sites` 설정 | #25 | 이 작업에는 봇이 부르는 경로가 없어 넣지 않음. #28과 #31 가운데 먼저 하는 쪽이 넣음 |

## 테스트

이름에 모두 `Query`가 들어가 `go test ./api/... -run Query`가 전부 실행함.

`api/query_test.go`. 가짜 `Subjects`

| 테스트 | 하는 일 |
|---|---|
| `TestQuery` | 오류 표의 모든 줄. 본 상태의 집합이 `openapi.yaml`의 것과 같은지, 503과 504의 로그에 주체와 조건의 값이 없는지도 봄 |
| `TestQueryStepLimit` | `depth` 4, `follow` 넷, 링크 조건 하나와 `depth` 3은 `As`까지 감. 하나씩 더한 것은 422이고 `As`가 불리지 않음 |
| `TestQueryDeadline` | `Query`가 `As`에 준 `ctx`의 기한이 9초와 10초 사이. `queryWithin(50ms)`에서 가짜가 `ctx`가 끝날 때까지 기다리면 504 |
| `TestQueryRefusesPlan` | 없는 유형, 갈 유형이 둘인 링크, 유형이 다른 `depth` 2, 두 번 건너는 조건, `@이름`, 글자의 크기 비교, `json` 조건, 가림 속성과 `markings`의 조건·정렬·세기, 다른 질의의 커서가 400이고 `As`가 불리지 않음 |
| `TestQueryPlanFilters` | 단계, 링크 조건, `depth`, 세기가 든 질의로 만든 문장에서 단계와 링크 조건이 읽는 `obj_` 별명마다 `Subject.Filter`와 `deleted_at IS NULL`이 있음 |
| `TestQuerySubjectIsPerson` | `bot:`, `team:`, `svc:`, 빈 값이 403이고 `As`가 불리지 않음 |
| `TestQueryStaleCoversTypes` | 정의의 모든 유형이 `stale` 표에 한 번씩 있음 |
| `TestQueryIssueOwner` | 이슈 조회의 401, 403, ID가 틀린 404. DB에 닿지 않음 |

`api/query_postgres_test.go`의 `TestQueryPostgres` 아래. DB는 `pgtest.Deploy`가 만들고 `ontology_api`로 접속함

| 하위 테스트 | 하는 일 |
|---|---|
| `조건` | 형식마다 연산자와 빈 값. `7d`, `4w`, `time_zone`에 따라 갈리는 날의 경계 |
| `링크` | 앞으로, 거꾸로, `calls` 4단계의 합집합, 순환이 있는 `calls`, 링크 조건 |
| `볼_수_없는_객체` | 구성원이 아닌 사람에게 비공개 저장소의 객체가 목록, 링크의 중간과 끝, 링크 조건, 세기에서 모두 빠짐. 숨은 객체를 넣기 전과 뒤의 응답이 바이트까지 같음 |
| `결과_상한` | 보이는 객체 10,000개는 200, 10,001개는 `limit`이 1이어도 422. 보이는 10,000개에 숨은 객체를 더해도 200. 세기의 줄도 10,000과 10,001. `count: []`는 10,001을 셈 |
| `시간_상한` | 다른 접속이 표를 `ACCESS EXCLUSIVE`로 잠근 동안 짧은 기한의 질의가 504이고, 돌아온 뒤 `pg_stat_activity`에 `ontology_api`의 실행 중인 질의가 없음 |
| `문장의_상한` | 처리기가 여는 트랜잭션의 `statement_timeout`이 0보다 크고 남은 시간 이하 |
| `쪽` | 빈 값이 섞인 정수, 소수, 글자, 시각의 오름차순과 내림차순에서 쪽을 이어 붙인 것이 전체와 같음. 다른 주체가 커서를 쓰면 400 |
| `가림_속성` | `pii`를 통과한 사람에게만 도구 ID가 있고 나머지는 `null` |
| `신선도` | 열린 PR과 닫힌 PR, 재대조 주기의 두 배 앞뒤 |
| `이슈_조회` | GitHub, Jira, 비공개 저장소, 지워진 이슈. 다른 DB 역할은 `issue_owner()`를 실행하지 못함 |

`cond/cond_test.go`의 `TestSplit`, `TestTimeRange`. `cmd/api/main_test.go`의 `TestSettings`(빠진 값, 키 파일의 거부, 오류에 키가 없음), `TestPools`(질의와 승인 확인이 다른 풀을 쓰고 상한이 6과 4), `TestRun_StopsOnSignal`(`healthz`가 200을 준 뒤 신호에 끝남)

안전장치를 빼면 실패해야 하는 테스트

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
| 빠진 수를 알리지 않음 | 객체 표의 거름을 뺀 수로 상한을 판단하거나 응답에 전체 수를 더함 | `TestQueryPostgres/볼_수_없는_객체`, `TestQueryPostgres/결과_상한` |
| 권한의 거름 | `visible`에서 `Subject.Filter`나 `deleted_at` 조건을 뺌 | `TestQueryPlanFilters` |
| 가림 속성 | 조건에서 가림 표지를 보지 않음 | `TestQueryRefusesPlan` |
| 사람만 | `person:` 확인을 지움 | `TestQuerySubjectIsPerson` |

- `Subject.Filter`를 빼도 정책이 같은 규칙으로 걸러 DB 테스트의 결과는 그대로임. 그래서 문장을 보는 `TestQueryPlanFilters`를 따로 둠. 정책은 `authz`의 테스트가 봄

이슈 완료 조건과 대응

| 조건 | 테스트 |
|---|---|
| 상한 초과 오류 테스트 | `TestQueryStepLimit`, `TestQueryPostgres/결과_상한`, `TestQueryDeadline`, `TestQueryPostgres/시간_상한` |

## 검증 명령

```sh
go mod tidy && git diff --exit-code go.mod go.sum
test -z "$(gofmt -l .)" && go vet ./... && golangci-lint run --build-tags=integration ./...
go test -race ./... && TZ=America/Los_Angeles go test ./...
go run ./cmd/migrate-gen -check -base origin/main
go run ./cmd/grants-gen | diff - sql/grants.sql
go test -race -p 1 -count=1 -v -tags integration ./api/... -run Query     # 버려도 되는 Postgres 18. PG* 환경 변수
go test -p 1 -count=1 -tags integration ./store/... ./retention/...       # 같은 서버. 새 인덱스와 파티션
tools/compat/run.sh                                                       # docker가 필요함
```

- 표의 「빼는 방법」을 하나씩 적용해 적은 테스트가 실패하는 것까지 확인하고 되돌림
- 로컬에서 `cmd/api`를 띄우고 `healthz`, `readyz`, 서명한 `POST /v1/query` 한 번을 불러 봄

## 설계할 때 실행해 본 것

`cond`, `api`의 새 파일, `issue_owner()`를 시제품으로 만들어 PostgreSQL 18.7에서 실행함. 시제품은 저장소에 넣지 않음.
기준은 main 46d0918이고 그 뒤의 #101은 시제품이 쓰는 `api`, `authz`, `store.go`, 마이그레이션을 고치지 않음.

- 조건의 형식, 링크 조건, 앞뒤로 따라가기, `calls` 4단계, 쪽 이어 붙이기(정수, 글자, 소수, 빈 값 포함), 시간대마다의 주, 가림 속성, `stale`, 이슈 조회가 위에 적은 대로 나옴
- 상한: `depth` 4에 하나를 더하면 422, 보이는 알림 10,000개는 200(0.45초), 10,001개는 `limit`이 1이어도 422(0.16초), 잠긴 표에 0.3초 기한을 준 질의는 0.30초에 504. 돌아온 뒤 실행 중인 질의가 DB에 없음
- `cond`로 옮긴 CLI의 테스트가 `Asia/Seoul`과 `America/Los_Angeles`에서 통과함
- 「빼는 방법」은 적용해 보지 않음. `cmd/api`, 연결 풀 둘, OpenAPI는 만들어 보지 않음

아래는 저장소 2,000개(절반이 비공개), 커밋 100만 개, PR 2만 개, 엔드포인트 3,000개에서 주체가 비공개 저장소를 모두 읽을 수 있을 때 처리기가 답하는 데 걸린 시간. 다른 작업으로 붐비는 개발용 맥 한 대에서 한 번씩 잼

| 질의 | 인덱스 없음 | `obj_commit (committed_at)` |
|---|---|---|
| 최근 6일의 커밋 8,639개에서 첫 100개 | 5.5초 | 0.23초 |
| 같은 커밋 전부를 한 쪽으로 | 5.7초 | 0.36초 |
| 30일의 커밋을 작성자별로 세기 | 6.3초 | 1.2초 |
| 커밋 전체(1만 초과의 오류) | 0.14초 | 0.14초 |
| 커밋 100만 개를 작성자별로 세기 | 10초에 504 | 10초에 504 |
| 열린 PR 1,000개 | 0.14초 | 0.15초 |
| 열린 PR 1,000개의 커밋 | 0.65초 | 0.61초 |
| `calls` 4단계 | 0.16초 | 0.17초 |
| 비공개 저장소의 PR 1만 개(링크 조건) | 0.58초 | 0.57초 |

- 인덱스가 없으면 100만 행마다 표지 2,000개짜리 목록과 비교함. 시각의 비교는 `LEAKPROOF`라 행 보안이 있어도 인덱스가 먼저 거름([문서](https://www.postgresql.org/docs/18/rules-privileges.html))
- 부모 표에 만든 인덱스는 새 월 파티션을 붙일 때 그 파티션에도 생김([문서](https://www.postgresql.org/docs/18/sql-altertable.html)). `retention`의 테스트로 다시 확인함
- `jit`을 켜면 커밋 전체의 오류가 0.14초에서 0.97초로 늘고 나머지는 비슷해 끔. 이 비교는 인덱스를 만들기 전의 시제품에서 잼

## 한계

- `ontology-ui`의 키를 가진 쪽은 아무 사람의 권한으로 질의할 수 있음. 화면 서버가 사람을 확인하는 것에 기댐
- 수십만 행을 훑는 질의는 504가 됨. `BotRun`에는 시작 시각 속성이 없어 `observed_at`으로 거르는데 이 열에 인덱스가 없음. 더할 인덱스는 실제 규모를 잰 뒤 #39에서 정함
- 504인지와 걸린 시간은 숨은 행의 수에도 영향을 받음. 응답의 내용으로는 드러나지 않음
- 연결 풀의 상한은 프로세스마다임. 복제본을 셋 띄우면 합이 PgBouncer의 10개를 넘어 질의가 거기서 기다리고, 기다린 시간도 10초에 듦. 승인 확인도 같은 10개를 나눠 씀. bot-deploy에서 풀의 크기를 복제본 수에 맞춰야 함
- `Service`, `Bot`, `Doc`, `Mute`는 수집기가 아직 없음. 손으로 넣은 객체는 시간이 지나면 `stale`이 참이 됨
- 정의가 DB보다 새것이면 그 유형의 질의가 503. 마이그레이션을 먼저 적용하는 배포 순서를 지키면 생기지 않음
- 링크의 속성(`calls_per_h`, `pattern`)과 어느 링크로 닿았는지는 응답에 없음. #34와 #35에서 필요하면 저장된 질의의 응답에 더함

## 확인하지 못한 것

- [미확인] PgBouncer를 거친 접속과 여러 복제본이 함께 도는 부하
- [미확인] 실제 데이터 크기와 운영 서버에서의 시간(#39)
- [미확인] `ontology-ui`를 이름으로 쓸 화면 서버. 아직 저장소가 없어 이름은 이 문서가 정함
- 호출자 이름의 어긋남: 역할 확인 API는 `bot-approval`을 받고, bot-approval의 온톨로지 클라이언트는 `approval`로 서명함(`internal/proposalapi`). 이슈 조회는 이미 있는 클라이언트를 따라 `approval`로 정함. 역할 확인을 부르는 bot-approval#14가 `bot-approval`로 서명하거나 한쪽 이름을 바꿔야 함. 키 파일은 두 이름을 모두 받음
