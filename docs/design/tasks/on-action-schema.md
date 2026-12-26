# `action_type.v1` 액션 유형 정의 계약

이슈 #6의 구현 계약임. 구현 작업은 이 문서의 이름, 형식, 오류 코드를 그대로 따름.
배경은 `docs/decisions/`의 ADR-0003과 `docs/design/action-types.md`에 있음. 두 문서와 다른 곳은 「기존 문서와 다른 점」에 모음.

## 목표

- 액션 유형을 `actions/<id>.yaml` 파일 하나로 적는 형식 `action_type.v1`을 JSON Schema로 고정함
- `ontology lint actions`가 `docs/design/action-types.md` 「필드 규칙」 위반을 정해진 오류로 거부함
- `ontology_edits`는 `writer: action`이고 `deprecated`가 아닌 속성과 링크만 쓸 수 있음
- bot-guard 핸들러 목록, bot-runtime 봇 정의의 `actions`와 대조함

## 범위 밖

- 실제 액션 정의 열 개(`actions/`)와 CI의 `lint actions` 단계: 이슈 #7
- 검증 규칙 함수의 구현과 파라미터 값 검사: 이슈 #31(Go), `bot-guard#4`(Rust). 이 계약은 이름, 인자, 도는 단계까지 정함. `mute_of_alert`의 Go 구현만 이슈 #63에서 `rules/`에 먼저 둠
- 규칙 함수의 공용 테스트 벡터: 이슈 #32. 파일 형식과 `mute_of_alert` 사례는 이슈 #63에서 먼저 더함(아래 「공용 벡터」)
- `ontology_edits`를 실제로 적용하는 코드와 기록 표: 이슈 #10, #31
- 승인 역할과 IdP 그룹의 대응: 이슈 #3
- bot-guard의 핸들러 목록 파일 생성: `bot-guard#4`

## 정한 것

| 항목 | 정한 것 | 이유 |
|---|---|---|
| 형식 이름 | `api_version: action_type.v1`을 필수 필드로 둠 | `ontology.v1`과 같은 방식. 다음 버전 파일이 섞였을 때 첫 줄에서 구별됨 |
| 버전 | 저장한 파일 바이트의 SHA-256 앞 16자(소문자 16진). 파일에는 `version: auto`만 적음 | 해시가 자기 자신을 담을 수 없음. 주석만 바뀌어도 버전이 바뀌므로 「같은 버전이면 같은 바이트」가 성립 |
| 시간 값 | 정의 안의 시간은 모두 초 단위 정수(`max: 86400`, `expires_in: 1800`) | 승인 문서의 `duration` 값이 초 단위 정수임. Go와 Rust가 `24h`를 따로 해석할 일이 없음 |
| 길이 상한 | UTF-8 바이트. 필드 이름은 `max_bytes`, `max_item_bytes` | 승인 문서가 바이트로 재므로 같은 단위를 씀 |
| 배열 파라미터 | 타입 `string_list` 추가 | bot-guard `docs/design/tasks/bg-v2x.md`가 문자열 배열을 승인 문서에 더함 |
| 검증 규칙 | `rule: {name, args}`. 이름, 인자, 단계는 아래 「등록된 규칙 함수」 | `prefix_len >= 24 (v4)` 같은 글은 두 언어가 각자 해석해야 하는 자유 식임 |
| `stages` | 함수마다 정해진 단계와 정확히 같아야 함 | `execute`를 빼서 실행 직전 검사를 없애거나, 실행기가 읽지 못하는 객체 저장소 규칙을 `execute`에 넣는 정의를 막음 |
| 온톨로지 편집 | `create`, `update`, `link` 세 모양과 값 표현 다섯 가지 | `now+ttl`, `$evidence` 같은 글을 해석하는 코드를 두지 않음 |
| 감사 기록 유형 | `Proposal`, `Approval`, `Execution`은 편집 대상에서 뺌 | 세 유형도 `writer: action`이라 속성의 쓰는 쪽 검사로는 액션이 가짜 승인 기록을 만드는 것을 막지 못함 |
| 위험도 규칙의 자리 | JSON Schema의 `if`, `then` | Go 밖의 도구도 같은 스키마로 같은 판정을 냄 |
| 바깥 저장소 대조 | `-handlers`, `-bots`로 경로를 받을 때만 함. 주지 않으면 결과에 「대조하지 않음」을 찍음 | 네트워크로 다른 저장소를 읽으면 같은 커밋의 결과가 달라짐. 검사하지 않은 것을 통과로 보이게 하지 않음 |

## 파일 형식

- 정의 집합 폴더의 `actions/`에 둠. `types/`, `links/`와 나란한 폴더임
- 파일 하나에 YAML 문서 하나, 정의 하나. 파일 이름은 `<id>.yaml`
- `*.yaml` 일반 파일만 둠. 다른 항목은 오류임
- 전체 예시는 「부록: 테스트 기준 파일」의 `block_ip`

### 최상위 필드

모두 필수이고 모르는 필드는 거부함.

| 필드 | 형식과 뜻 |
|---|---|
| `api_version` | `action_type.v1` |
| `id` | `^[a-z][a-z0-9_]{0,63}$`. 승인 문서의 `action`, bot.v1의 `actions` 항목과 같은 값 |
| `version` | `auto`만 허용 |
| `description` | 1~512바이트 한 줄, 제어 문자 없음. 승인 카드에 그대로 나옴 |
| `owner_team` | `team:<slug>` |
| `risk` | `low`, `medium`, `high` |
| `executor` | `guard`(bot-guard), `publisher`(게시기) |
| `target` | 아래 「대상」 |
| `parameters` | 1~32개. 순서가 승인 문서 `params`와 승인 카드의 순서. `attachment`는 8개까지 |
| `proposers` | `bots`(bot.v1의 `id`), `roles`. 둘 중 하나 이상, 적은 목록은 비울 수 없음 |
| `validation` | 0~32개. 규칙이 없으면 `[]` |
| `submission` | 아래 「승인 조건」 |
| `effect` | `handler`는 실행기의 핸들러 이름. `idempotency_key: proposal_id`와 `readback: required`는 고정 값 |
| `ontology_edits` | 0~16개. 쓰는 것이 없으면 `[]` |
| `revert` | `kind`는 `none`, `action`, `expiry`, `action_and_expiry`. `action`이 든 종류에만 `action` 필드를 적음 |
| `limits` | `per_target_open_proposals` 1~100, `per_day` 1~10000 |
| `audit` | `sensitive_params`(해시만 남길 파라미터), `record`(bot-record span에 싣는 파라미터). 없으면 `[]`. `record`에 없는 파라미터도 Proposal의 `params`에는 남음 |

- `limits`, `expires_in`의 위쪽 한계는 사실상 무제한인 값을 막는 설계 값이고 측정값이 아님

### 파라미터

공통 필드는 `name`(필수), `type`(필수), `required`(필수, 참·거짓), `description`(선택, 512바이트 이하 한 줄). 이름은 정의 안에서 유일함.

| `type` | 더 적는 필드 | 승인 문서 `params`의 값 |
|---|---|---|
| `string` | `max_bytes`(필수, 1~8192) | 문자열. 제어 문자 없음 |
| `int` | `min`, `max`(필수, ±9007199254740991 안, `min <= max`) | 정수 |
| `duration` | `max`(필수, 1~31536000초) | 초 단위 정수. 1 이상 `max` 이하 |
| `enum` | `values`와 `values_from` 중 하나만 | 문자열. 목록 안의 값 |
| `cidr` | 없음 | 문자열. 주소 뒤에 `/<길이>`가 있고 호스트 비트가 0인 IPv4·IPv6 대역 |
| `sha` | 없음 | 소문자 16진 40자 또는 64자. `sha256:` 같은 접두어 없음 |
| `object_ref` | `object_types`(필수, 하나 이상) | 객체 ID 문자열. 1~1024바이트, 제어 문자 없음 |
| `markdown` | `max_bytes`(필수, 1~8192) | 문자열. 줄바꿈 허용 |
| `attachment` | `max_bytes`(필수, 1~1048576) | 문자열. `attachments[].name`과 같은 값 |
| `string_list` | `max_items`(필수, 1~32), `max_item_bytes`(필수, 1~1024), `values_from`(선택) | 문자열 배열. 1개 이상, 중복 없음 |

- `values_from`과 규칙의 `config` 인자는 `config.<이름>`(`^config\.[a-z][a-z0-9_]{0,63}$`). bot.v1의 표기와 같음. 값은 온톨로지 서비스와 실행기 설정에 두고 정의 버전에는 들어가지 않음
- `values`의 값은 1024바이트 이하
- 값이 없는 선택 파라미터는 `params`에 키를 넣지 않음
- 값 규칙은 이슈 #31과 `bot-guard#4`가 구현함. 여기서는 두 구현이 따를 뜻을 정함
- 상한의 출처는 승인 문서 계약임: https://github.com/bot-loop/bot-approval/blob/main/docs/design/tasks/ba-v2.md, https://github.com/bot-loop/bot-guard/blob/main/docs/design/tasks/bg-v2x.md

### 대상

| 필드 | 뜻 |
|---|---|
| `param` | 대상을 정하는 파라미터. 값이 승인 문서의 `target`이 됨 |
| `object_type` | 대상 객체 유형. 정의 집합에 있어야 함 |
| `creates` | 새로 만들 객체면 `true`. 이미 있는 객체면 적지 않음 |

- `param`은 `required: true`이고 타입은 `string`(`max_bytes` 1024 이하), `enum`, `cidr`, `sha`, `object_ref` 중 하나
- `creates`가 없으면 `param`은 `object_types`가 정확히 `[<object_type>]`인 `object_ref`여야 함
- `creates: true`가 `ontology_edits`의 `create`를 요구하지는 않음. `Issue`처럼 수집기가 쓰는 객체는 바깥 시스템에 만들고 수집기가 반영함

### 승인 조건

| 필드 | 규칙 |
|---|---|
| `approvals` | 정수 0~16. 아래 위험도 표가 아래쪽 한계를 정함 |
| `approver_roles` | 하나 이상. `approvals: 0`이면 `[]` |
| `role_scope` | `global`, `target_owner` |
| `distinct` | `true` 고정 |
| `self_approval` | `forbid` 고정 |
| `bind_sha` | `none`, `repo_head`, `config_head` |
| `expires_in` | 60~86400초 |

| `risk` | `approvals` | `executor` | `revert.kind` |
|---|---|---|---|
| `high` | 2 이상 | `guard` | `none` 불가 |
| `medium` | 1 이상 | 제한 없음 | 제한 없음 |
| `low` | 1 이상. `id`가 `post_review_comment`일 때만 0 허용 | `approvals: 0`이면 `publisher` | 제한 없음 |

- 정책 승인 액션 이름은 스키마에 글자로 적음. 설정으로 늘리지 않음

### 등록된 규칙 함수

함수는 아래 22개이고 정의의 `rule.name`은 이 안에서만 고름. 인자는 모두 필수이고 표에 없는 인자는 거부함.

인자 종류의 표기:

- `<타입>`: 그 타입의 파라미터 이름. `required: true`여야 함. 값이 없어 규칙이 돌지 않는 경우를 막음
- `ref(<유형>)`: `object_types`가 정확히 그 유형 하나인 필수 `object_ref` 파라미터 이름
- `config`: `config.<이름>`
- 정수는 범위, 낱말 목록은 고를 수 있는 값(하나 이상, 중복 없음)을 적음

단계가 `propose, sign, execute`인 함수. 서명된 값, 첨부 바이트, 설정, 시계만 읽음.

| 함수 | 인자 | 통과 조건 |
|---|---|---|
| `cidr_not_in` | `param`: `cidr`, `ranges`: `private`·`reserved`·`loopback`·`link_local` 목록 | 대역이 적은 범위와 겹치지 않음 |
| `cidr_prefix_min` | `param`: `cidr`, `v4`: 1~32, `v6`: 1~128 | 접두 길이가 주소 종류의 값 이상 |
| `cidr_disjoint` | `param`: `cidr`, `config` | 설정의 대역 목록과 겹치지 않음 |
| `in_config` | `param`: `string`, `config` | 값이 설정 목록에 있음 |
| `attachment_items_max` | `param`: `attachment`, `max`: 1~1000 | 첨부가 JSON 배열이고 항목이 `max`개 이하 |
| `outside_window` | `config` | 지금 시각이 설정의 금지 시간대 밖 |

단계가 `propose, sign`인 함수. 객체 저장소나 제안 기록을 읽음. 실행기는 객체 저장소를 읽지 않으므로 `execute`를 적을 수 없음.

| 함수 | 인자 | 통과 조건 |
|---|---|---|
| `no_active_overlap` | `param`: `cidr` | 해제되지 않은 `IpBlock`과 대역이 겹치지 않음 |
| `pr_of_run` | `pr`: `ref(PullRequest)` | 제안한 실행을 부른 PR과 같음 |
| `head_sha_current` | `pr`: `ref(PullRequest)`, `sha`: `sha` | `sha`가 PR의 현재 head |
| `attachment_paths_changed` | `param`: `attachment`, `pr`: `ref(PullRequest)` | 첨부의 지적마다 `path`가 PR 변경 경로 안에 있음 |
| `once_per_run` | `pr`: `ref(PullRequest)` | 같은 실행이 같은 PR에 낸 다른 제안이 없음 |
| `no_open_duplicate` | `param`: `string` | 같은 키로 열린 이슈나 대기 중인 제안이 없음 |
| `evidence_not_marked` | `param`: `object_ref`, `markings`: `security`·`data:customer`·`pii` 목록 | 근거 객체에 적은 표지가 없음 |
| `check_run_passed` | `check_run`: `ref(CheckRun)`, `digest`: `sha`, `max_age`: 1~604800초 | 확인이 같은 digest에서 통과했고 끝난 지 `max_age` 안 |
| `digest_running` | `service`: `ref(Service)`, `env`: `enum`, `digest`: `sha` | 그 환경에 그 digest가 떠 있음 |
| `digest_deployed_before` | `service`: `ref(Service)`, `env`: `enum`, `digest`: `sha` | 그 환경에 전에 배포한 적이 있는 digest |
| `no_open_incident` | `service`: `ref(Service)`, `severities`: `sev1`·`sev2` 목록 | 그 서비스에 열린 해당 등급 장애가 없음 |
| `matchers_single_alert` | `matchers`: `string_list`, `alert`: `ref(Alert)` | 매처가 그 알림 규칙 하나에만 맞음 |
| `slo_alert_has_incident` | `alert`: `ref(Alert)` | tier 1 SLO 호출 알림이면 열린 장애가 있음 |
| `active_mutes_max` | `alert`: `ref(Alert)`, `max`: 1~1000 | 알림 소유 팀의 진행 중 음소거가 이번 것을 더해 `max`개 이하 |
| `mute_of_alert` | `mute`: `ref(Mute)`, `alert`: `ref(Alert)` | `mute`의 `mute_of` 링크가 `alert`를 가리킴. 링크가 없으면 거부 |
| `review_of_pr` | `review_id`: `string`, `pr`: `ref(PullRequest)` | `external_ref`가 `review_id`와 글자 그대로 같은 `Execution`이 있고, 그 실행의 제안(`execution_of`)이 `post_review_comment`이며 제안의 대상(`proposal_targets`)이 `pr`임. 그런 실행 기록이 없으면 거부 |

- `create_issue`의 라벨 허용 목록은 `string_list`의 `values_from`이, `mute_alert`의 7일 상한은 `duration`의 `max`가 맡으므로 함수를 두지 않음
- 함수를 더하거나 인자를 바꾸면 이 표, `defs/action.go`, Go·Rust 구현, 공용 벡터를 함께 고침

### 공용 벡터

`testdata/rules/vectors.json`은 사례의 배열임. 규칙마다 통과와 거부 사례가 하나 이상 있어야 함.

| 필드 | 뜻 |
|---|---|
| `name` | 사례 이름 |
| `rule`, `args` | 정의의 `rule.name`, `rule.args`와 같은 값 |
| `params` | 승인 문서의 `params`와 같은 모양의 값 |
| `links` | 객체 저장소에 있는 링크. `link`(링크 이름), `from`, `to`(객체 ID) |
| `pass` | 통과면 `true`, 거부면 `false` |

- 거부 코드는 정의의 검증 `id`에서 나오므로 벡터에 적지 않음
- `mute_of` 링크가 둘 이상인 음소거는 N:1을 어긴 상태라 거부함
- 저장소 오류, 값이 없는 파라미터, 구현되지 않은 규칙은 거부 코드가 없는 오류로 끝나고 통과하지 않음
- 단계에 `execute`가 없는 규칙의 사례는 실행기 대조에서 제외함

### 온톨로지 편집

readback이 성공한 뒤 위에서부터 차례로 씀.

| 모양 | 필드 | 규칙 |
|---|---|---|
| 만들기 | `create: <유형>`, `set` | 유형의 `common.writer`가 `action`. 한 정의에서 유형마다 한 번 |
| 고치기 | `update: <파라미터>`, `set` | `object_types`가 하나인 필수 `object_ref` 파라미터 |
| 잇기 | `link: <링크>`, `from`, `to` | 링크의 `writer`가 `action`. 끝은 `{param: <이름>}` 또는 `{created: <유형>}` 하나 |

`set`은 속성 이름이 키이고 값은 아래 중 하나만 든 매핑임.

| 값 | 뜻 | 넣을 수 있는 속성 |
|---|---|---|
| `{param: <이름>}` | 파라미터 값. 값이 없으면 속성을 비움 | `int`·`duration`은 `int`, `string_list`는 `string` 목록, `enum`은 `string`이나 값이 모두 든 `enum`, `attachment`는 불가, 나머지는 `string` |
| `{now: true}` | readback이 끝난 시각 | `timestamp` |
| `{now_plus: <이름>}` | 위 시각에 필수 `duration` 파라미터를 더한 시각 | `timestamp` |
| `{proposal: id}`, `{proposal: reason}`, `{proposal: requested_by}` | 제안의 값 | `string` |
| `{const: <문자열·정수·참거짓>}` | 고정 값 | 문자열은 `string`이나 그 값이 든 `enum`, 정수는 `int`, 참거짓은 `bool` |

- 속성은 `writer: action`이어야 함. `source:<수집기>`와 `derived` 속성을 쓰면 거부함
- `deprecated`인 유형, 속성, 링크를 쓰면 거부함. 다음 배포에서 표나 열이 지워지면 readback 뒤의 기록이 실패하기 때문. 링크 끝의 파라미터는 `object_types` 중 하나만 `deprecated`여도 거부함
- 공통 속성 여섯은 적을 수 없음. 온톨로지 서비스가 채우고, 만든 객체의 `id`는 `<id_prefix>:<proposal_id>`로 함. 유형마다 한 번만 만들 수 있어 ID가 겹치지 않고 같은 제안을 다시 적용해도 같은 행임
- `Proposal`, `Approval`, `Execution`은 만들거나 고칠 수 없고, 이 유형에서 나가는 링크도 쓸 수 없음. `Outcome`은 사람 라벨 액션이 쓰므로 허용함
- 링크 끝에 파라미터를 쓰면 `object_types`의 모든 유형이 링크 정의의 끝 짝에 있어야 함

### 되돌리기

- `revert.action`은 같은 집합의 다른 액션이고 `target.object_type`이 같아야 함
- `expiry`가 든 종류는 필수 `duration` 파라미터가 하나 이상 있어야 함

## `schema/action_type.v1.json`

아래 내용을 그대로 파일로 둠. 프로토타입에서 컴파일하고 뒤의 예시로 검사한 본문임.

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "https://github.com/bot-loop/ontology/schema/action_type.v1.json",
  "title": "action_type.v1 액션 유형 정의",
  "type": "object",
  "required": [
    "api_version", "id", "version", "description", "owner_team", "risk", "executor", "target", "parameters",
    "proposers", "validation", "submission", "effect", "ontology_edits", "revert", "limits", "audit"
  ],
  "additionalProperties": false,
  "properties": {
    "api_version": {"const": "action_type.v1"},
    "id": {"$ref": "#/$defs/name"},
    "version": {"const": "auto"},
    "description": {"$ref": "#/$defs/line"},
    "owner_team": {"type": "string", "pattern": "^team:[a-z0-9][a-z0-9-]{0,62}$"},
    "risk": {"enum": ["low", "medium", "high"]},
    "executor": {"enum": ["guard", "publisher"]},
    "target": {
      "type": "object",
      "required": ["param", "object_type"],
      "additionalProperties": false,
      "properties": {
        "param": {"$ref": "#/$defs/name"},
        "object_type": {"$ref": "#/$defs/type_name"},
        "creates": {"const": true}
      }
    },
    "parameters": {
      "type": "array",
      "minItems": 1,
      "maxItems": 32,
      "items": {"$ref": "#/$defs/parameter"},
      "contains": {"type": "object", "required": ["type"], "properties": {"type": {"const": "attachment"}}},
      "minContains": 0,
      "maxContains": 8
    },
    "proposers": {
      "type": "object",
      "minProperties": 1,
      "additionalProperties": false,
      "properties": {
        "bots": {
          "type": "array",
          "minItems": 1,
          "uniqueItems": true,
          "items": {"type": "string", "pattern": "^[a-z0-9][a-z0-9-]{1,38}[a-z0-9]$"}
        },
        "roles": {"type": "array", "minItems": 1, "uniqueItems": true, "items": {"$ref": "#/$defs/role"}}
      }
    },
    "validation": {"type": "array", "maxItems": 32, "items": {"$ref": "#/$defs/check"}},
    "submission": {
      "type": "object",
      "required": [
        "approvals", "approver_roles", "role_scope", "distinct", "self_approval", "bind_sha", "expires_in"
      ],
      "additionalProperties": false,
      "properties": {
        "approvals": {"type": "integer", "minimum": 0, "maximum": 16},
        "approver_roles": {"type": "array", "uniqueItems": true, "items": {"$ref": "#/$defs/role"}},
        "role_scope": {"enum": ["global", "target_owner"]},
        "distinct": {"const": true},
        "self_approval": {"const": "forbid"},
        "bind_sha": {"enum": ["none", "repo_head", "config_head"]},
        "expires_in": {"type": "integer", "minimum": 60, "maximum": 86400}
      },
      "if": {"required": ["approvals"], "properties": {"approvals": {"const": 0}}},
      "then": {"properties": {"approver_roles": {"maxItems": 0}}},
      "else": {"properties": {"approver_roles": {"minItems": 1}}}
    },
    "effect": {
      "type": "object",
      "required": ["handler", "idempotency_key", "readback"],
      "additionalProperties": false,
      "properties": {
        "handler": {"$ref": "#/$defs/name"},
        "idempotency_key": {"const": "proposal_id"},
        "readback": {"const": "required"}
      }
    },
    "ontology_edits": {"type": "array", "maxItems": 16, "items": {"$ref": "#/$defs/edit"}},
    "revert": {
      "type": "object",
      "required": ["kind"],
      "additionalProperties": false,
      "properties": {
        "kind": {"enum": ["none", "action", "expiry", "action_and_expiry"]},
        "action": {"$ref": "#/$defs/name"}
      },
      "if": {"required": ["kind"], "properties": {"kind": {"enum": ["action", "action_and_expiry"]}}},
      "then": {"required": ["action"]},
      "else": {"maxProperties": 1}
    },
    "limits": {
      "type": "object",
      "required": ["per_target_open_proposals", "per_day"],
      "additionalProperties": false,
      "properties": {
        "per_target_open_proposals": {"type": "integer", "minimum": 1, "maximum": 100},
        "per_day": {"type": "integer", "minimum": 1, "maximum": 10000}
      }
    },
    "audit": {
      "type": "object",
      "required": ["sensitive_params", "record"],
      "additionalProperties": false,
      "properties": {
        "sensitive_params": {"$ref": "#/$defs/names"},
        "record": {"$ref": "#/$defs/names"}
      }
    }
  },
  "allOf": [
    {
      "if": {"required": ["risk"], "properties": {"risk": {"const": "high"}}},
      "then": {
        "properties": {
          "executor": {"const": "guard"},
          "submission": {"properties": {"approvals": {"minimum": 2}}},
          "revert": {"properties": {"kind": {"enum": ["action", "expiry", "action_and_expiry"]}}}
        }
      }
    },
    {
      "if": {"required": ["risk"], "properties": {"risk": {"const": "medium"}}},
      "then": {"properties": {"submission": {"properties": {"approvals": {"minimum": 1}}}}}
    },
    {
      "if": {
        "required": ["risk", "id"],
        "properties": {"risk": {"const": "low"}, "id": {"not": {"const": "post_review_comment"}}}
      },
      "then": {"properties": {"submission": {"properties": {"approvals": {"minimum": 1}}}}}
    },
    {
      "if": {
        "required": ["risk", "id", "submission"],
        "properties": {
          "risk": {"const": "low"},
          "id": {"const": "post_review_comment"},
          "submission": {"required": ["approvals"], "properties": {"approvals": {"const": 0}}}
        }
      },
      "then": {"properties": {"executor": {"const": "publisher"}}}
    }
  ],
  "$defs": {
    "parameter": {
      "type": "object",
      "required": ["name", "type", "required"],
      "properties": {
        "name": {"$ref": "#/$defs/name"},
        "type": {
          "enum": [
            "string", "int", "duration", "enum", "cidr", "sha", "object_ref", "markdown", "attachment", "string_list"
          ]
        },
        "required": {"type": "boolean"},
        "description": {"$ref": "#/$defs/line"}
      },
      "allOf": [
        {
          "if": {"required": ["type"], "properties": {"type": {"const": "string"}}},
          "then": {
            "required": ["max_bytes"],
            "additionalProperties": false,
            "properties": {
              "name": true, "type": true, "required": true, "description": true,
              "max_bytes": {"type": "integer", "minimum": 1, "maximum": 8192}
            }
          }
        },
        {
          "if": {"required": ["type"], "properties": {"type": {"const": "int"}}},
          "then": {
            "required": ["min", "max"],
            "additionalProperties": false,
            "properties": {
              "name": true, "type": true, "required": true, "description": true,
              "min": {"$ref": "#/$defs/safe_int"},
              "max": {"$ref": "#/$defs/safe_int"}
            }
          }
        },
        {
          "if": {"required": ["type"], "properties": {"type": {"const": "duration"}}},
          "then": {
            "required": ["max"],
            "additionalProperties": false,
            "properties": {
              "name": true, "type": true, "required": true, "description": true,
              "max": {"type": "integer", "minimum": 1, "maximum": 31536000}
            }
          }
        },
        {
          "if": {"required": ["type"], "properties": {"type": {"const": "enum"}}},
          "then": {
            "additionalProperties": false,
            "properties": {
              "name": true, "type": true, "required": true, "description": true,
              "values": {"$ref": "#/$defs/values"},
              "values_from": {"$ref": "#/$defs/config_ref"}
            },
            "if": {"required": ["values_from"]},
            "then": {"properties": {"values": {"maxItems": 0}}},
            "else": {"required": ["values"]}
          }
        },
        {
          "if": {"required": ["type"], "properties": {"type": {"enum": ["cidr", "sha"]}}},
          "then": {
            "additionalProperties": false,
            "properties": {"name": true, "type": true, "required": true, "description": true}
          }
        },
        {
          "if": {"required": ["type"], "properties": {"type": {"const": "object_ref"}}},
          "then": {
            "required": ["object_types"],
            "additionalProperties": false,
            "properties": {
              "name": true, "type": true, "required": true, "description": true,
              "object_types": {
                "type": "array",
                "minItems": 1,
                "uniqueItems": true,
                "items": {"$ref": "#/$defs/type_name"}
              }
            }
          }
        },
        {
          "if": {"required": ["type"], "properties": {"type": {"const": "markdown"}}},
          "then": {
            "required": ["max_bytes"],
            "additionalProperties": false,
            "properties": {
              "name": true, "type": true, "required": true, "description": true,
              "max_bytes": {"type": "integer", "minimum": 1, "maximum": 8192}
            }
          }
        },
        {
          "if": {"required": ["type"], "properties": {"type": {"const": "attachment"}}},
          "then": {
            "required": ["max_bytes"],
            "additionalProperties": false,
            "properties": {
              "name": true, "type": true, "required": true, "description": true,
              "max_bytes": {"type": "integer", "minimum": 1, "maximum": 1048576}
            }
          }
        },
        {
          "if": {"required": ["type"], "properties": {"type": {"const": "string_list"}}},
          "then": {
            "required": ["max_items", "max_item_bytes"],
            "additionalProperties": false,
            "properties": {
              "name": true, "type": true, "required": true, "description": true,
              "max_items": {"type": "integer", "minimum": 1, "maximum": 32},
              "max_item_bytes": {"type": "integer", "minimum": 1, "maximum": 1024},
              "values_from": {"$ref": "#/$defs/config_ref"}
            }
          }
        }
      ]
    },
    "check": {
      "type": "object",
      "required": ["id", "rule", "stages"],
      "additionalProperties": false,
      "properties": {
        "id": {"$ref": "#/$defs/name"},
        "rule": {
          "type": "object",
          "required": ["name", "args"],
          "additionalProperties": false,
          "properties": {
            "name": {"$ref": "#/$defs/name"},
            "args": {"type": "object", "minProperties": 1}
          }
        },
        "stages": {
          "type": "array",
          "minItems": 1,
          "uniqueItems": true,
          "items": {"enum": ["propose", "sign", "execute"]}
        },
        "message": {"$ref": "#/$defs/line"}
      }
    },
    "edit": {
      "type": "object",
      "if": {"required": ["create"]},
      "then": {
        "required": ["set"],
        "additionalProperties": false,
        "properties": {"create": {"$ref": "#/$defs/type_name"}, "set": {"$ref": "#/$defs/set"}}
      },
      "else": {
        "if": {"required": ["update"]},
        "then": {
          "required": ["set"],
          "additionalProperties": false,
          "properties": {"update": {"$ref": "#/$defs/name"}, "set": {"$ref": "#/$defs/set"}}
        },
        "else": {
          "required": ["link", "from", "to"],
          "additionalProperties": false,
          "properties": {
            "link": {"type": "string", "pattern": "^[a-z][a-z0-9_]{0,39}$"},
            "from": {"$ref": "#/$defs/end"},
            "to": {"$ref": "#/$defs/end"}
          }
        }
      }
    },
    "end": {
      "type": "object",
      "minProperties": 1,
      "maxProperties": 1,
      "additionalProperties": false,
      "properties": {"param": {"$ref": "#/$defs/name"}, "created": {"$ref": "#/$defs/type_name"}}
    },
    "set": {
      "type": "object",
      "minProperties": 1,
      "patternProperties": {"^[a-z][a-z0-9_]{0,62}$": {"$ref": "#/$defs/value"}},
      "additionalProperties": false
    },
    "value": {
      "type": "object",
      "minProperties": 1,
      "maxProperties": 1,
      "additionalProperties": false,
      "properties": {
        "param": {"$ref": "#/$defs/name"},
        "now": {"const": true},
        "now_plus": {"$ref": "#/$defs/name"},
        "proposal": {"enum": ["id", "reason", "requested_by"]},
        "const": {"type": ["string", "integer", "boolean"]}
      }
    },
    "values": {
      "type": "array",
      "minItems": 1,
      "uniqueItems": true,
      "items": {"$ref": "#/$defs/line"}
    },
    "names": {"type": "array", "uniqueItems": true, "items": {"$ref": "#/$defs/name"}},
    "name": {"type": "string", "pattern": "^[a-z][a-z0-9_]{0,63}$"},
    "role": {"type": "string", "pattern": "^[a-z][a-z0-9-]{0,62}$"},
    "type_name": {"type": "string", "maxLength": 32, "pattern": "^([A-Z][a-z0-9]+)+$"},
    "config_ref": {"type": "string", "pattern": "^config\\.[a-z][a-z0-9_]{0,63}$"},
    "safe_int": {"type": "integer", "minimum": -9007199254740991, "maximum": 9007199254740991},
    "line": {"type": "string", "pattern": "^[^\\p{Cc}]*[^\\p{Cc}\\s][^\\p{Cc}]*$"}
  }
}
```

- 값이 `false`인 스키마와 `not` 단독 위반을 쓰지 않음. `defs/schema.go`는 앞의 것에 공통 속성용 메시지를 붙이고, 뒤의 것은 라이브러리의 `KeywordPath()`가 비어 코드가 `schema`로만 나옴. `if` 안의 `not`은 오류를 내지 않으므로 씀
- `$id`는 식별자일 뿐이고 내려받지 않음
- `\p{Cc}`는 제어 문자(U+0000~U+001F, U+007F~U+009F)임. `jsonschema/v6`는 Go `regexp`로 검사함

## Go 공개 인터페이스

패키지 `ontology/defs`, 파일 `defs/action.go`.

```go
const ActionAPIVersion = "action_type.v1"

type Action struct {
	ID            string      `yaml:"id"`
	Version       string      `yaml:"-"` // 파일 바이트의 SHA-256 앞 16자. LoadActions가 채움
	Description   string      `yaml:"description"`
	OwnerTeam     string      `yaml:"owner_team"`
	Risk          string      `yaml:"risk"`
	Executor      string      `yaml:"executor"`
	Target        Target      `yaml:"target"`
	Parameters    []Parameter `yaml:"parameters"` // 파일에 적은 순서
	Proposers     Proposers   `yaml:"proposers"`
	Validation    []Check     `yaml:"validation"`
	Submission    Submission  `yaml:"submission"`
	Effect        Effect      `yaml:"effect"`
	OntologyEdits []Edit      `yaml:"ontology_edits"`
	Revert        Revert      `yaml:"revert"`
	Limits        Limits      `yaml:"limits"`
	Audit         Audit       `yaml:"audit"`
}

type Target struct {
	Param      string `yaml:"param"`
	ObjectType string `yaml:"object_type"`
	Creates    bool   `yaml:"creates"`
}

// 타입이 쓰지 않는 필드는 빈 값임.
type Parameter struct {
	Name         string   `yaml:"name"`
	Type         string   `yaml:"type"`
	Required     bool     `yaml:"required"`
	Description  string   `yaml:"description"`
	MaxBytes     int64    `yaml:"max_bytes"`
	Min          int64    `yaml:"min"`
	Max          int64    `yaml:"max"` // duration이면 초
	Values       []string `yaml:"values"`
	ValuesFrom   string   `yaml:"values_from"`
	ObjectTypes  []string `yaml:"object_types"`
	MaxItems     int64    `yaml:"max_items"`
	MaxItemBytes int64    `yaml:"max_item_bytes"`
}

type Proposers struct {
	Bots  []string `yaml:"bots"`
	Roles []string `yaml:"roles"`
}

type Check struct {
	ID      string   `yaml:"id"` // 거부 코드 validation:<id>
	Rule    Rule     `yaml:"rule"`
	Stages  []string `yaml:"stages"`
	Message string   `yaml:"message"`
}

type Rule struct {
	Name string         `yaml:"name"`
	Args map[string]any `yaml:"args"` // string, int, []any(문자열)
}

// distinct, self_approval, idempotency_key, readback은 값이 하나뿐이라 구조체에 두지 않음.
type Submission struct {
	Approvals     int      `yaml:"approvals"`
	ApproverRoles []string `yaml:"approver_roles"`
	RoleScope     string   `yaml:"role_scope"`
	BindSHA       string   `yaml:"bind_sha"`
	ExpiresIn     int64    `yaml:"expires_in"` // 초
}

type Effect struct {
	Handler string `yaml:"handler"`
}

// Create, Update, Link 중 하나만 채워짐.
type Edit struct {
	Create string           `yaml:"create"`
	Update string           `yaml:"update"`
	Link   string           `yaml:"link"`
	Set    map[string]Value `yaml:"set"`
	From   Endpoint         `yaml:"from"`
	To     Endpoint         `yaml:"to"`
}

type Endpoint struct {
	Param   string `yaml:"param"`
	Created string `yaml:"created"`
}

type Value struct {
	Param    string `yaml:"param"`
	Now      bool   `yaml:"now"`
	NowPlus  string `yaml:"now_plus"`
	Proposal string `yaml:"proposal"`
	Const    any    `yaml:"const"` // string, int, bool
}

type Revert struct {
	Kind   string `yaml:"kind"`
	Action string `yaml:"action"`
}

type Limits struct {
	PerTargetOpenProposals int `yaml:"per_target_open_proposals"`
	PerDay                 int `yaml:"per_day"`
}

type Audit struct {
	SensitiveParams []string `yaml:"sensitive_params"`
	Record          []string `yaml:"record"`
}

// LoadActions는 actions/의 정의를 읽고 set의 유형·링크와 맞춰 봄. 키는 액션 id.
func (v *Validator) LoadActions(fsys fs.FS, set Set) (map[string]Action, error)

// RuleNames는 등록된 규칙 함수 이름을 이름순으로 돌려줌. 이슈 #31이 구현 누락을 찾는 데 씀.
func RuleNames() []string

// ReadHandlers는 핸들러 이름이 한 줄에 하나인 목록을 읽음.
func ReadHandlers(data []byte) ([]string, error)

// ReadBots는 <봇 id>/bot.yaml의 actions를 읽음. 키는 봇 id.
func ReadBots(fsys fs.FS) (map[string][]string, error)

func CheckHandlers(actions map[string]Action, handlers []string) Problems
func CheckBots(actions map[string]Action, bots map[string][]string) Problems
```

- `Validator`는 `NewValidator`에 `schema/action_type.v1.json`의 바이트를 넘겨 만듦. `defs/schema.go`는 고치지 않음
- `Problem`, `Problems`와 파일 읽기 도우미(`loader`의 `parse`, `validate`, `add`)는 `defs/schema.go`의 것을 그대로 씀

### `LoadActions`

1. `actions/`의 항목을 이름순으로 읽음
2. 파일마다 YAML 문서 하나로 풀고 스키마로 검사함
3. 구조체에 풀고 `id`와 파일 이름을 견준 뒤 버전을 계산함
4. 여기까지 오류가 없을 때만 나머지 규칙(「오류 코드」 표에서 `schema/`가 붙지 않은 것)을 검사함. 깨진 정의 때문에 `unknown_action`이 덧붙는 일을 막음
5. 오류는 `Problem.String()` 순으로 정렬함. 매핑 순회 순서와 무관하게 결과가 같음

- 공통 속성 이름은 빈 `Object`에 `addCommon`을 불러 얻음. 이름 목록을 `action.go`에 다시 적지 않음

### 바깥 저장소 대조

| 대조 | 입력 | 규칙 |
|---|---|---|
| 핸들러 | 이름이 한 줄에 하나인 글 파일. 빈 줄, 주석, 중복 없음 | `executor: guard`인 액션의 `effect.handler`가 목록에 있음. `publisher`는 bot-guard가 실행하지 않으므로 보지 않음 |
| 봇 | `<봇 id>/bot.yaml`이 든 폴더 | `proposers.bots`의 봇마다 정의가 있고 `actions`에 이 액션 `id`가 있음 |

- `ReadBots`는 `id`와 `actions`만 읽음. 나머지 필드는 bot-runtime의 검사기가 봄. `id`가 폴더 이름과 다르거나 `actions`가 없으면 오류
- `bot.yaml`에 병합 키(`<<`)나 `!!merge` 태그를 붙인 키가 있으면 `merge_key` 오류. `actions`가 리뷰에서 보이는 자리 밖에서 채워지는 일을 막음(#62). 정의 파일과 같은 검사(`loader`의 `parse`)를 써서 UTF-8이 아닌 `!!binary`도 거부함
- `bot.yaml`에 YAML 문서가 둘 이상이면 `yaml` 오류. 첫 문서만 읽으면 대조한 `actions`가 봇의 실제 목록과 다를 수 있음(#77). 빈 파일, 문법 오류, 중복 키도 같은 코드임
- `bot.yaml`이 하나도 없으면 오류. 경로를 잘못 준 경우를 잡음
- 반대 방향(봇이 적은 액션이 없는 이름인지)은 bot-runtime이 봄

## `ontology lint actions`

```text
ontology lint actions [-handlers <파일>] [-bots <폴더>]
```

- 지금 폴더의 `types/`, `links/`를 먼저 읽고 `actions/`를 검사함. `types/`, `links/`가 틀리면 그 오류만 내고 끝냄
- 플래그는 `actions` 뒤에 적음. `lint` 앞의 플래그와 모르는 인자는 오류
- 성공하면 종료 코드 0이고 표준 출력은 아래와 같음. 액션은 이름순. bot-guard 허용 목록 PR이 `(id, 버전)` 줄을 옮겨 적음

```text
block_ip 11f7def199f8abaa
unblock_ip 03628c0f6ad65820
액션 유형 2개 통과
대조하지 않음: 핸들러 목록(-handlers), 봇 정의(-bots)
```

- 마지막 줄은 주지 않은 플래그만 적고, 둘 다 주면 나오지 않음
- 실패하면 종료 코드 1, 표준 출력은 비고 표준 오류에 `Problems`를 한 줄에 하나씩 찍음. 핸들러와 봇 대조는 둘 다 돌린 뒤 합쳐서 냄
- `lint types`의 동작과 출력은 그대로 둠

## 오류와 실패 때 동작

### 오류 코드

`File`은 `actions/<id>.yaml`. `E`는 `/ontology_edits/<i>`, `V`는 `/validation/<i>`임.

| 코드 | 때 | `Pointer` |
|---|---|---|
| `yaml`, `merge_key`, `schema/<키워드>`, `schema/value`, `unexpected_file` | `docs/design/tasks/on-schema.md`와 같음 | 같음 |
| `no_actions` | `actions/`가 없거나 비어 있음. `File`은 `actions` | 빈 글자 |
| `name_mismatch` | 파일 이름과 `id`가 다름 | `/id` |
| `too_long` | `description`·`message` 512바이트, `values` 값 1024바이트 초과 | 그 값 |
| `duplicate_parameter`, `duplicate_check` | 이름이나 검증 `id`가 다시 나옴 | 뒤에 나온 `name`, `id` |
| `empty_range` | `int`의 `min`이 `max`보다 큼 | `/parameters/<i>/min` |
| `unknown_type`, `unknown_link` | 정의 집합에 없는 유형, 링크 | 이름을 적은 자리 |
| `unknown_parameter` | `target`, 편집, `audit`이 없는 파라미터를 가리킴 | 이름을 적은 자리 |
| `target_param` | 「대상」의 파라미터 규칙 위반 | `/target/param` |
| `unknown_rule` | 등록되지 않은 규칙 함수 | `V/rule/name` |
| `rule_args` | 인자가 없거나 받지 않는 인자. 인자마다 하나 | `V/rule/args` |
| `rule_arg` | 인자 값이 종류에 맞지 않음. 없는 파라미터도 여기 | `V/rule/args/<인자>` |
| `rule_stages` | 단계가 함수의 단계와 다름. 적은 순서는 보지 않음 | `V/stages` |
| `edit_writer` | 쓰는 쪽이 `action`이 아닌 속성, 유형(`create`), 링크 | `E/set/<속성>`, `E/create`, `E/link` |
| `edit_deprecated` | `deprecated`인 속성, 유형(`create`, `update`, 링크 끝의 파라미터), 링크 | `E/set/<속성>`, `E/create`, `E/update`, `E/from/param`·`E/to/param`, `E/link` |
| `edit_common` | `set`에 공통 속성 | `E/set/<속성>` |
| `edit_audit` | 감사 기록 유형을 만들거나 고침, 그 유형에서 나가는 링크 | `E/create`, `E/update`, `E/from` |
| `unknown_property` | 유형에 없는 속성 | `E/set/<속성>` |
| `edit_type` | 값과 속성의 형식이 다름. `now_plus`, `update`, 링크 끝의 파라미터 타입이 틀림 | `E/set/<속성>`, `E/set/<속성>/now_plus`, `E/update`, `E/from/param`·`E/to/param` |
| `duplicate_create` | 같은 유형을 두 번 만듦 | `E/create` |
| `not_created` | 앞에서 만들지 않은 유형을 링크 끝에 씀 | `E/from/created`, `E/to/created` |
| `link_end` | 링크 정의에 없는 끝 짝 | `E` |
| `unknown_action`, `revert_self`, `revert_target` | 되돌리기 액션이 없음, 자기 자신, 대상 유형이 다름 | `/revert/action` |
| `revert_expiry` | 만료로 되돌리는데 필수 `duration` 파라미터가 없음 | `/revert/kind` |
| `unknown_handler` | 핸들러 목록에 없음 | `/effect/handler` |
| `unknown_bot`, `bot_action_missing` | 봇 정의가 없음, 봇의 `actions`에 이 액션이 없음 | `/proposers/bots/<j>` |

### 동작

- 정의가 잘못됐으면 `LoadActions`는 `nil`과 `Problems`를 돌려줌. 통과한 정의만 골라 쓰는 경로를 두지 않음
- 첫 오류에서 멈추지 않고 같은 단계의 오류를 모두 모음
- 한 원인이 오류 하나로 나오게 함. 유형이나 파라미터를 찾지 못하면 그 값에 기대는 뒤 검사를 건너뜀
- 파일 읽기 실패, 핸들러 목록의 형식 오류, `bot.yaml`의 `id`·`actions` 오류는 `Problems`가 아닌 보통 오류이고 경로를 담음. `bot.yaml`의 `yaml`·`merge_key`·`schema/value`는 `Problems`임. CLI는 똑같이 종료 코드 1

## 고칠 파일

| 파일 | 바꾸는 것 |
|---|---|
| `schema/action_type.v1.json` | 새 파일. 위 본문 그대로 |
| `defs/action.go` | 새 파일. 위 공개 인터페이스와 검사 |
| `defs/action_test.go` | 새 파일. 아래 테스트. 기준 정의는 글자 상수로 두고 `fstest.MapFS`에 넣음 |
| `cmd_lint.go` | 새 파일. 두 스키마의 `//go:embed`, `runLint`, `lint actions` |
| `main.go` | `lint`를 `runLint`에 연결하고 사용법에 `lint actions` 한 줄. 이슈 #5의 PR이 `main.go`에 넣은 `runLint`와 스키마 embed는 `cmd_lint.go`로 옮김 |
| `main_test.go` | `lint actions` 테스트. 이슈 #5의 `TestLintTypes`가 `lint actions`를 틀린 인자로 보는 사례 하나는 삭제 |
| `README.md` | 명령 예시와 「검사」 절에 `lint actions` |

- CI의 `go run . lint actions` 단계는 `actions/`가 생기는 이슈 #7에서 더함. 지금 넣으면 `no_actions`로 실패함
- `defs/schema.go`, `schema/ontology.v1.json`, `types/`, `links/`는 고치지 않음

## 테스트

### 테스트 함수

`defs/action_test.go`의 이름은 모두 `TestAction`으로 시작함. 검증 명령의 `-run Action`에 걸리게 하려는 것임.

| 이름 | 확인하는 것 |
|---|---|
| `TestActionValid` | 기준 파일 셋이 통과하고 파라미터 순서, `Max`, `Rule.Args`, `OntologyEdits` 값이 파일과 같음 |
| `TestActionVersion` | 기준 `block_ip`의 버전이 글자로 적은 `11f7def199f8abaa`. 주석 한 줄을 더하면 달라짐 |
| `TestActionInvalid/<사례>` | 아래 표. 사례마다 `Problems`가 정확히 하나이고 `File`, `Pointer`, `Code`가 같음. 결과 매핑은 `nil` |
| `TestActionRequiredFields/<필드>` | 최상위 필드 17개를 하나씩 빼면 `schema/required` 하나 |
| `TestActionPolicyApprovalOnlyReviewComment/<id>` | `risk: low`, `approvals: 0`인 정의가 다른 아홉 id에서 모두 `/submission/approvals`의 `schema/minimum`으로 실패 |
| `TestActionEditRejectsCommon/<이름>` | 공통 속성 여섯을 `set`에 적으면 `edit_common` |
| `TestActionRules/<함수>` | 함수 22개마다 맞는 호출이 통과하고, 인자를 하나씩 빼면 `rule_args`, 단계를 바꾸면 `rule_stages` |
| `TestActionRuleNames` | `RuleNames()`가 테스트에 글자로 적은 22개와 같음 |
| `TestActionFiles` | `actions/` 없음(`no_actions`), `x.yml`(`unexpected_file`), 빈 파일과 중복 키(`yaml`), 읽기 실패(보통 오류) |
| `TestActionSetChecksWaitForFiles` | `unblock_ip`이 스키마에서 실패하면 `block_ip`의 `unknown_action`은 나오지 않음 |
| `TestActionProblemsSorted` | 파일 둘의 오류가 모두 나오고 50번 돌려도 순서가 같음 |
| `TestActionHandlers` | 목록에 없는 `guard` 핸들러만 `unknown_handler`. `publisher`는 나오지 않음. 빈 줄, 중복, 틀린 이름이 든 목록은 오류 |
| `TestActionBots` | `unknown_bot`, `bot_action_missing`, `bot.yaml` 없음, `id`와 폴더 이름이 다름, `actions` 없음 |
| `TestActionBotsMergeKeyAndNonUTF8` | 최상위와 안쪽의 병합 키, `!!merge` 태그만 붙인 키가 모두 `merge_key`. UTF-8이 아닌 `!!binary`는 `schema/value`. 따옴표를 친 `"<<"`는 보통 키 |
| `TestActionBotsSingleDocument` | 둘째 문서가 있으면 비어 있거나 깨졌어도 `yaml`. 빈 파일과 읽지 않는 필드의 중복 키도 `yaml`. 시작(`---`)·끝(`...`) 표시만 있는 파일은 통과 |

`main_test.go`:

| 이름 | 확인하는 것 |
|---|---|
| `TestLintActions` | 임시 폴더의 정의가 통과하고 출력이 위 형식과 같음. 플래그를 주면 「대조하지 않음」에서 빠짐 |
| `TestLintActionsRejects` | 틀린 정의, 없는 핸들러, 없는 파일, 모르는 인자가 종료 코드 1이고 표준 출력이 빔 |

- 열거하는 이름(다른 아홉 id, 공통 속성 여섯, 규칙 22개, 최상위 필드 17개)은 테스트에 글자로 적음. 구현의 목록을 돌면 구현에서 하나를 빼도 통과함
- 아홉 id: `block_ip`, `unblock_ip`, `create_issue`, `close_issue`, `promote_deploy`, `rollback_deploy`, `mute_alert`, `unmute_alert`, `dismiss_review_comment`

### 테스트가 쓰는 정의 집합

| 이름 | 쓰는 쪽과 속성 |
|---|---|
| `IpBlock` | `common.writer: action`. `action`: `cidr`·`reason`(string), `expires_at`·`removed_at`(timestamp), `readback_ok`(bool). `source:gateway`: `seen_in`(string). `derived`: `hits`(int). `deprecated`: `old_note`(string, `action`) |
| `Legacy` | `action`. `deprecated`인 유형. `note`(string) |
| `Approval` | `action`. `approver`(string) |
| `Alert`, `Incident`, `PullRequest` | `source:alert`, `source:incident`, `source:github`. 속성 하나씩(`rule` string, `title` string, `number` int) |
| `Mute` | `action`. `until`(timestamp) |
| `block_for` | `action`. `IpBlock` → `Incident`, `Alert` |
| `block_only` | `action`. `IpBlock` → `Incident` |
| `from_source` | `source:gateway`. `IpBlock` → `Incident`, `Alert` |
| `approval_of` | `action`. `Approval` → `Incident`, `Alert` |
| `block_old` | `action`. `deprecated`인 링크. `IpBlock` → `Incident`, `Alert` |
| `legacy_link` | `action`. `IpBlock`, `Legacy` → `Alert`, `Legacy` |

- `TestActionRules`는 여기에 `CheckRun`, `Service` 유형을 더함

### 잘못된 예시

기준 파일은 부록의 `block_ip`(B), `unblock_ip`(U), `post_review_comment`(P)이고 셋을 함께 둔 상태에서 하나만 고침. `a → b`는 처음 나온 `a`를 `b`로 바꾼다는 뜻임. 순서는 `docs/design/action-types.md` 「필드 규칙」 표를 따르고 나머지 규칙을 뒤에 둠.

| 사례 | 기준 | 바꾸는 것 | 기대 위치 | 기대 코드 |
|---|---|---|---|---|
| `risk_high_one_approval` | B | `approvals: 2` → `approvals: 1` | `/submission/approvals` | `schema/minimum` |
| `risk_high_publisher` | B | `executor: guard` → `executor: publisher` | `/executor` | `schema/const` |
| `risk_high_revert_none` | B | `revert: {kind: action_and_expiry, action: unblock_ip}` → `revert: {kind: none}` | `/revert/kind` | `schema/enum` |
| `risk_medium_no_approval` | U | `approvals: 0`, `approver_roles: []` | `/submission/approvals` | `schema/minimum` |
| `risk_low_no_approval` | U | `risk: low`, `approvals: 0`, `approver_roles: []` | `/submission/approvals` | `schema/minimum` |
| `policy_medium` | P | `risk: low` → `risk: medium` | `/submission/approvals` | `schema/minimum` |
| `policy_guard_executor` | P | `executor: publisher` → `executor: guard` | `/executor` | `schema/const` |
| `policy_with_roles` | P | `approver_roles: []` → `approver_roles: [member]` | `/submission/approver_roles` | `schema/maxItems` |
| `approver_roles_empty` | B | `[security-approver]` → `[]` | `/submission/approver_roles` | `schema/minItems` |
| `param_type_unknown` | B | `type: cidr,` → `type: ip,` | `/parameters/0/type` | `schema/enum` |
| `param_string_unbounded` | B | 둘째 파라미터로 `{name: note, type: string, required: true}`를 더함 | `/parameters/1` | `schema/required` |
| `param_int_unbounded` | B | 둘째 파라미터로 `{name: note, type: int, min: 1, required: true}`를 더함 | `/parameters/1` | `schema/required` |
| `param_int_empty_range` | B | 둘째 파라미터로 `{name: note, type: int, min: 2, max: 1, required: true}`를 더함 | `/parameters/1/min` | `empty_range` |
| `param_duration_unbounded` | B | `max: 86400` 삭제 | `/parameters/1` | `schema/required` |
| `param_duration_text` | B | `max: 86400` → `max: 24h` | `/parameters/1/max` | `schema/type` |
| `param_enum_without_values` | B | `values_from: config.gateways` 삭제 | `/parameters/2` | `schema/required` |
| `param_enum_two_sources` | B | `values_from: config.gateways, ` → `values_from: config.gateways, values: [a], ` | `/parameters/2/values` | `schema/maxItems` |
| `param_cidr_extra` | B | `type: cidr,` → `type: cidr, max_bytes: 9,` | `/parameters/0` | `schema/additionalProperties` |
| `param_object_ref_untyped` | B | `object_types: [Alert, Incident]` 삭제 | `/parameters/3` | `schema/required` |
| `param_object_ref_unknown` | B | 둘째 파라미터로 `{name: note, type: object_ref, object_types: [Ghost], required: true}`를 더함 | `/parameters/1/object_types/0` | `unknown_type` |
| `param_markdown_unbounded` | P | `max_bytes: 8192` 삭제 | `/parameters/1` | `schema/required` |
| `param_markdown_too_big` | P | `8192` → `8193` | `/parameters/1/max_bytes` | `schema/maximum` |
| `param_attachment_unbounded` | B | 둘째 파라미터로 `{name: note, type: attachment, required: true}`를 더함 | `/parameters/1` | `schema/required` |
| `param_string_list_unbounded` | B | 둘째 파라미터로 `{name: note, type: string_list, max_items: 3, required: true}`를 더함 | `/parameters/1` | `schema/required` |
| `param_required_missing` | B | 둘째 파라미터로 `{name: note, type: sha}`를 더함 | `/parameters/1` | `schema/required` |
| `param_twice` | B | 둘째 파라미터로 `{name: cidr, type: cidr, required: true}`를 더함 | `/parameters/1/name` | `duplicate_parameter` |
| `param_attachments_nine` | B | `attachment` 파라미터 아홉 개를 더함 | `/parameters` | `schema/maxContains` |
| `rule_free_text` | B | `{name: no_active_overlap, args: {param: cidr}}` → `not exists IpBlock[active]` | `/validation/1/rule` | `schema/type` |
| `rule_unknown` | B | `{name: no_active_overlap,` → `{name: looks_fine,` | `/validation/1/rule/name` | `unknown_rule` |
| `rule_arg_missing` | B | `ranges: [private, reserved, loopback, link_local]` 삭제 | `/validation/0/rule/args` | `rule_args` |
| `rule_arg_unknown` | B | `args: {param: cidr}}` → `args: {param: cidr, force: 1}}` | `/validation/1/rule/args` | `rule_args` |
| `rule_arg_wrong_type` | B | `args: {param: cidr}}` → `args: {param: ttl}}` | `/validation/1/rule/args/param` | `rule_arg` |
| `rule_range_unknown` | B | `[private, reserved,` → `[privat, reserved,` | `/validation/0/rule/args/ranges` | `rule_arg` |
| `rule_execute_dropped` | B | `stages: [propose, sign, execute]` → `stages: [propose, sign]` | `/validation/0/stages` | `rule_stages` |
| `rule_execute_needs_store` | B | `stages: [propose, sign]` → `stages: [propose, sign, execute]` | `/validation/1/stages` | `rule_stages` |
| `rule_id_twice` | B | `id: no_active_overlap` → `id: public_only` | `/validation/1/id` | `duplicate_check` |
| `role_scope_unknown` | B | `role_scope: global` → `role_scope: any` | `/submission/role_scope` | `schema/enum` |
| `distinct_false` | B | `distinct: true` → `distinct: false` | `/submission/distinct` | `schema/const` |
| `self_approval_allowed` | B | `self_approval: forbid` → `self_approval: allow` | `/submission/self_approval` | `schema/const` |
| `bind_sha_unknown` | B | `bind_sha: none` → `bind_sha: head` | `/submission/bind_sha` | `schema/enum` |
| `expires_in_text` | B | `expires_in: 1800` → `expires_in: 30m` | `/submission/expires_in` | `schema/type` |
| `readback_missing` | B | `readback: required` 삭제 | `/effect` | `schema/required` |
| `readback_optional` | B | `readback: required` → `readback: optional` | `/effect/readback` | `schema/const` |
| `idempotency_key_other` | B | `idempotency_key: proposal_id` → `idempotency_key: cidr` | `/effect/idempotency_key` | `schema/const` |
| `revert_action_missing` | B | `action: unblock_ip` 삭제 | `/revert` | `schema/required` |
| `revert_action_extra` | U | `{kind: none}` → `{kind: none, action: block_ip}` | `/revert` | `schema/maxProperties` |
| `revert_action_unknown` | B | `action: unblock_ip` → `action: ghost` | `/revert/action` | `unknown_action` |
| `revert_action_self` | B | `action: unblock_ip` → `action: block_ip` | `/revert/action` | `revert_self` |
| `revert_target_differs` | B | `action: unblock_ip` → `action: post_review_comment` | `/revert/action` | `revert_target` |
| `revert_expiry_without_duration` | U | `{kind: none}` → `{kind: expiry}` | `/revert/kind` | `revert_expiry` |
| `version_literal` | B | `version: auto` → `version: 0123456789abcdef` | `/version` | `schema/const` |
| `edit_source_property` | B | `cidr: {param: cidr}` → `seen_in: {param: cidr}` | `/ontology_edits/0/set/seen_in` | `edit_writer` |
| `edit_update_source_property` | U | `removed_at: {now: true}` → `seen_in: {proposal: reason}` | `/ontology_edits/0/set/seen_in` | `edit_writer` |
| `edit_derived_property` | B | `cidr: {param: cidr}` → `hits: {const: 1}` | `/ontology_edits/0/set/hits` | `edit_writer` |
| `edit_create_source_object` | B | 첫 편집으로 `{create: Alert, set: {rule: {param: cidr}}}`를 더함 | `/ontology_edits/0/create` | `edit_writer` |
| `edit_source_link` | B | `link: block_for` → `link: from_source` | `/ontology_edits/1/link` | `edit_writer` |
| `edit_common_property` | B | `cidr: {param: cidr}` → `observed_at: {now: true}` | `/ontology_edits/0/set/observed_at` | `edit_common` |
| `edit_audit_object` | B | 첫 편집으로 `{create: Approval, set: {approver: {param: cidr}}}`를 더함 | `/ontology_edits/0/create` | `edit_audit` |
| `edit_audit_link` | B | 둘째 파라미터로 `{name: ap, type: object_ref, object_types: [Approval], required: true}`, 첫 편집으로 `{link: approval_of, from: {param: ap}, to: {param: evidence}}`를 더함 | `/ontology_edits/0/from` | `edit_audit` |
| `edit_unknown_property` | B | `cidr: {param: cidr}` → `cidrs: {param: cidr}` | `/ontology_edits/0/set/cidrs` | `unknown_property` |
| `edit_unknown_type` | B | 첫 편집으로 `{create: Ghost, set: {a: {now: true}}}`를 더함 | `/ontology_edits/0/create` | `unknown_type` |
| `edit_unknown_link` | B | `link: block_for` → `link: ghost` | `/ontology_edits/1/link` | `unknown_link` |
| `edit_unknown_param` | B | `cidr: {param: cidr}` → `cidr: {param: ghost}` | `/ontology_edits/0/set/cidr/param` | `unknown_parameter` |
| `edit_value_type` | B | `cidr: {param: cidr}` → `cidr: {param: ttl}` | `/ontology_edits/0/set/cidr` | `edit_type` |
| `edit_expiry_not_duration` | B | `now_plus: ttl` → `now_plus: cidr` | `/ontology_edits/0/set/expires_at/now_plus` | `edit_type` |
| `edit_create_twice` | B | 첫 편집으로 `{create: IpBlock, set: {cidr: {param: cidr}}}`를 더함 | `/ontology_edits/1/create` | `duplicate_create` |
| `edit_link_not_created` | B | `{created: IpBlock}` → `{created: Alert}` | `/ontology_edits/1/from/created` | `not_created` |
| `edit_link_end` | B | `link: block_for` → `link: block_only` | `/ontology_edits/1` | `link_end` |
| `edit_update_not_object` | B | 첫 편집으로 `{update: cidr, set: {removed_at: {now: true}}}`를 더함 | `/ontology_edits/0/update` | `edit_type` |
| `edit_deprecated_property` | B | `reason: {proposal: reason}` → `old_note: {proposal: reason}` | `/ontology_edits/0/set/old_note` | `edit_deprecated` |
| `edit_update_deprecated_property` | U | `removed_at: {now: true}` → `old_note: {proposal: reason}` | `/ontology_edits/0/set/old_note` | `edit_deprecated` |
| `edit_create_deprecated_object` | B | 첫 편집으로 `{create: Legacy, set: {note: {proposal: reason}}}`를 더함 | `/ontology_edits/0/create` | `edit_deprecated` |
| `edit_update_deprecated_object` | B | `Legacy`를 받는 파라미터 `old`와 첫 편집 `{update: old, set: {note: {proposal: reason}}}`를 더함 | `/ontology_edits/0/update` | `edit_deprecated` |
| `edit_deprecated_link` | B | `link: block_for` → `link: block_old` | `/ontology_edits/1/link` | `edit_deprecated` |
| `edit_link_from_deprecated_object` | B | 링크 편집을 `legacy_link`로 바꾸고 `from`에 `Legacy`를 받는 파라미터를 씀 | `/ontology_edits/1/from/param` | `edit_deprecated` |
| `edit_link_to_deprecated_object` | B | 링크 편집을 `legacy_link`로 바꾸고 `to`에 `[Alert, Legacy]`를 받는 파라미터를 씀 | `/ontology_edits/1/to/param` | `edit_deprecated` |
| `edit_link_created_deprecated_object` | B | 첫 편집으로 `Legacy`를 만들고 `legacy_link`의 `to`에 `{created: Legacy}`를 씀 | `/ontology_edits/0/create` | `edit_deprecated` |
| `target_param_unknown` | U | `param: ip_block, object` → `param: ghost, object` | `/target/param` | `unknown_parameter` |
| `target_type_unknown` | P | `object_type: PullRequest` → `object_type: Ghost` | `/target/object_type` | `unknown_type` |
| `target_optional` | P | `[PullRequest], required: true` → `[PullRequest], required: false` | `/target/param` | `target_param` |
| `target_other_type` | P | `object_type: PullRequest` → `object_type: Alert` | `/target/param` | `target_param` |
| `target_not_text` | B | `target: {param: cidr` → `target: {param: ttl` | `/target/param` | `target_param` |
| `target_existing_not_ref` | B | `creates: true` 삭제 | `/target/param` | `target_param` |
| `proposers_empty` | B | `{bots: [ops-board], roles: [security-oncall]}` → `{}` | `/proposers` | `schema/minProperties` |
| `owner_team_shape` | B | `team:security` → `security` | `/owner_team` | `schema/pattern` |
| `description_too_long` | B | `description`에서 `게이트웨이에서` → `가` 171개(전체 512바이트 초과) | `/description` | `too_long` |
| `description_control` | B | `description`을 `"a\u0085b"`로 | `/description` | `schema/pattern` |
| `limits_zero` | B | `per_day: 50` → `per_day: 0` | `/limits/per_day` | `schema/minimum` |
| `audit_unknown_param` | B | `record: [cidr,` → `record: [ghost,` | `/audit/record/0` | `unknown_parameter` |
| `sensitive_unknown_param` | B | `sensitive_params: []` → `sensitive_params: [ghost]` | `/audit/sensitive_params/0` | `unknown_parameter` |
| `field_unknown` | B | 최상위에 `force: true`를 더함 | 빈 글자 | `schema/additionalProperties` |
| `api_version_unknown` | B | `action_type.v1` → `action_type.v2` | `/api_version` | `schema/const` |
| `id_file_differs` | U | `id: unblock_ip` → `id: unblock_ips` | `/id` | `name_mismatch` |

### 안전장치를 빼면 실패해야 하는 테스트

| 안전장치 | 빼는 것 | 실패해야 하는 테스트 |
|---|---|---|
| approvals 0은 `post_review_comment`만 | 스키마 최상위 `allOf`의 `low` 항목 | `TestActionInvalid/risk_low_no_approval`, `TestActionPolicyApprovalOnlyReviewComment` |
| approvals 0은 `post_review_comment`만 | `low` 항목의 예외 id를 하나 더 늘림(예: `dismiss_review_comment`) | `TestActionPolicyApprovalOnlyReviewComment/dismiss_review_comment` |
| approvals 0은 `post_review_comment`만 | `allOf`의 `medium` 항목 | `TestActionInvalid/risk_medium_no_approval`, `policy_medium` |
| approvals 0은 `post_review_comment`만 | `approvals: 0`의 `publisher` 조건 | `TestActionInvalid/policy_guard_executor` |
| high는 2인 이상 | `high` 항목의 `minimum: 2`를 1로 | `TestActionInvalid/risk_high_one_approval` |
| high는 2인 이상 | `high` 항목의 `executor`, `revert` 조건 | `TestActionInvalid/risk_high_publisher`, `risk_high_revert_none` |
| readback 필수 | `effect.required`에서 `readback` | `TestActionInvalid/readback_missing` |
| readback 필수 | `readback`의 `const` | `TestActionInvalid/readback_optional` |
| `writer: action`만 편집 | 속성의 `writer` 비교 | `TestActionInvalid/edit_source_property`, `edit_update_source_property`, `edit_derived_property` |
| `writer: action`만 편집 | 유형과 링크의 `writer` 비교 | `TestActionInvalid/edit_create_source_object`, `edit_source_link` |
| `deprecated` 편집 거부 | 속성의 `deprecated` 비교 | `TestActionInvalid/edit_deprecated_property`, `edit_update_deprecated_property` |
| `deprecated` 편집 거부 | 유형의 `deprecated` 비교(`create`, `update`, 링크 끝) | `TestActionInvalid/edit_create_deprecated_object`, `edit_update_deprecated_object`, `edit_link_from_deprecated_object`, `edit_link_to_deprecated_object` |
| `deprecated` 편집 거부 | 링크의 `deprecated` 비교 | `TestActionInvalid/edit_deprecated_link` |
| 감사 기록 위조 거부 | 감사 유형 비교 | `TestActionInvalid/edit_audit_object`, `edit_audit_link` |
| 등록된 규칙만 | 규칙 이름 조회 | `TestActionInvalid/rule_unknown` |
| 실행 직전 재검증 유지 | 단계 비교 | `TestActionInvalid/rule_execute_dropped`, `rule_execute_needs_store` |
| `duration`은 초 단위 정수 | `max`의 `type`에 `string` 추가 | `TestActionInvalid/param_duration_text` |

### 「필드 규칙」과 사례

| 「필드 규칙」의 행 | 사례 |
|---|---|
| `risk` | `risk_*`, `policy_*` |
| `parameters.type` | `param_*` |
| `validation.rule` | `rule_*` |
| `submission.role_scope` | `role_scope_unknown`. 소유 팀을 찾는 동작은 `bot-approval`이 테스트함 |
| `submission.bind_sha` | `bind_sha_unknown`. SHA 비교는 실행기가 테스트함 |
| `effect.readback` | `readback_*` |
| `revert.action` | `revert_*` |
| `version` | `version_literal`, `TestActionVersion` |

## 검증 명령

```sh
go mod tidy
test -z "$(gofmt -l .)" && go vet ./... && golangci-lint run ./...
go test ./defs/... -run Action
go test ./...                       # CLI와 기존 정의 검사 회귀
go run . lint types
git diff --exit-code origin/main -- defs/schema.go schema/ontology.v1.json schema.yaml go.mod
```

- `go test -v ./defs/... -run Action` 출력에 `SKIP`이 없어야 함
- 새 의존성은 없음

## 형식을 바꿀 때

- `action_type.v1`로 통과하던 파일은 다음 커밋에서도 통과해야 함. 선택 필드, 규칙 함수, 허용 값 추가만 `v1` 안에서 함
  - 대조하는 `types/`와 `links/`가 바뀌면 같은 파일도 실패할 수 있음. `deprecated`를 더하는 PR이 그 경우이고 액션 정의를 함께 고침
- 필수 필드 추가, 이름 변경, 허용 값 삭제는 `schema/action_type.v2.json`을 새로 만듦
- 정의 파일을 고치면 버전이 바뀜. 이미 나간 제안은 제안 당시 버전으로 처리함

## 기존 문서와 다른 점

`docs/design/action-types.md`는 이 작업의 수정 범위 밖이라 고치지 않음.

| 자리 | 적힌 내용 | 이 계약 |
|---|---|---|
| 예시의 시간 값 | `max: 24h`, `expires_in: 30m` | 초 단위 정수 `86400`, `1800` |
| 예시의 `rule` | `prefix_len >= 24 (v4), >= 48 (v6)`, `not exists IpBlock[...]` | 「필드 규칙」의 「자유 식을 받지 않는다」에 맞춰 `{name, args}` |
| 예시의 `ontology_edits` | `create: IpBlock {..., expires_at: now+ttl}`, `link: block_for -> $evidence` | `set`과 `from`·`to` 매핑 |
| 예시의 첫 줄 | `api_version` 없음 | 필수 |
| 「필드 규칙」의 `parameters.type` | 배열 타입 없음 | `string_list` 추가. `create_issue`의 `labels`, `mute_alert`의 `matchers`가 씀 |
| `string 120자`, `string 512자` | 글자 수 | 바이트. UTF-8 글자는 최대 4바이트라 120자를 모두 받으려면 `max_bytes: 480` |
| `promote_deploy`의 승인 | tier 1은 2인, 나머지 1인 | `risk: high`는 늘 2인 이상. 대상에 따라 승인 수를 낮추는 필드를 두지 않으므로 모든 서비스가 2인 |
| `create_issue`의 대상 | `Repo` 또는 Jira 프로젝트 | `object_type: Issue`, `creates: true`. 되돌리기 `close_issue`와 대상 유형이 같아야 함 |
| `create_issue`의 검증 | 본문에 `data:customer` 객체 내용이 없음 | 글 내용은 결정적으로 판정할 수 없어 근거 객체의 표지를 봄(`evidence_not_marked`) |

## 다음 작업에 넘기는 것

- 이슈 #7
  - `create_issue`는 `role_scope: target_owner`인데 대상이 아직 없는 객체라 소유 팀을 따라갈 시작점이 없음. `container`에서 소유 팀을 찾는 경로는 domain-ontology.md 「Issue의 소유 팀」에 정함. 검사기는 이 조합을 막지 않음
  - `unmute_alert`는 `Mute`를 고쳐야 하므로 `alert`와 별도로 `object_ref(Mute)` 파라미터가 필요함
- `bot-guard#4`
  - `-handlers`가 읽을 목록 파일을 저장소에 두고, 등록된 핸들러와 같은지 그 저장소의 테스트로 확인함
  - `execute` 단계 함수 여섯과 파라미터 값 규칙을 구현함. 정의의 시간 값은 초 단위 정수임
- 이슈 #31: `RuleNames()`의 이름마다 구현이 있는지 테스트함. 승인 문서 상한(봉투 16384바이트)을 넘을 제안을 접수 때 거부함. 파라미터마다 상한 안이어도 합치면 넘을 수 있음

## 확인한 것

- 위 스키마와 규칙의 Go 프로토타입에서 기준 파일 셋이 통과하고 잘못된 예시 85개가 표의 위치와 코드로 하나씩 실패함(Go 1.27.5, `jsonschema/v6` v6.0.3, `yaml.v3` v3.0.1). 프로토타입은 저장소에 넣지 않음
- 최상위 필드 17개, 공통 속성 여섯, 다른 아홉 id의 정책 승인도 하나씩 넣어 실패를 확인함
- 안전장치 표의 항목을 프로토타입에서 하나씩 빼면 적어 둔 `TestActionInvalid` 사례가 실패함. 예외 id를 하나 늘리면 `TestActionInvalid`는 통과하고 아홉 id를 도는 테스트만 실패함
- 이슈 #5의 PR에 있는 객체 유형 24개, 링크 유형 27개 위에 첫 액션 다섯과 되돌리기 다섯을 이 형식으로 적어 모두 통과함. 규칙 함수 20개가 한 번 이상 쓰임
- 같은 PR의 CLI에 `lint actions`를 붙여 출력, 종료 코드, 핸들러와 봇 대조를 돌려 봄. 기존 테스트도 통과함
- 승인 문서의 값 타입, 상한, `duration`의 초 단위는 위에 링크한 두 계약에서 확인함
- `KeywordPath()`와 오류 종류: https://pkg.go.dev/github.com/santhosh-tekuri/jsonschema/v6@v6.0.3/kind

## 확인하지 못한 것

- 규칙 함수의 판정이 Go와 Rust에서 같은지. 이슈 #32의 공용 벡터에서 확인함
- bot-guard의 핸들러 목록과 실제 봇 정의로 한 대조. 두 저장소에 아직 목록과 운영 정의가 없음
- `config.<이름>`이 온톨로지 서비스와 실행기 설정에 실제로 있는지. 검사기는 이름 모양만 봄
- 다른 JSON Schema 구현이 `\p{Cc}`를 같게 해석하는지 [미확인]

## 부록: 테스트 기준 파일

운영 정의가 아님. `block_ip`에는 `docs/design/action-types.md`의 검증 규칙 넷 중 둘만 있음.

`block_ip`(B). 끝의 줄바꿈 하나까지 포함한 SHA-256 앞 16자가 `11f7def199f8abaa`임.

```yaml
api_version: action_type.v1
id: block_ip
version: auto
description: 게이트웨이에서 IP 대역을 만료 시각까지 차단한다
owner_team: team:security
risk: high
executor: guard
target: {param: cidr, object_type: IpBlock, creates: true}
parameters:
  - {name: cidr, type: cidr, required: true}
  - {name: ttl, type: duration, required: true, max: 86400}
  - {name: gateway, type: enum, values_from: config.gateways, required: true}
  - {name: evidence, type: object_ref, object_types: [Alert, Incident], required: true}
proposers: {bots: [ops-board], roles: [security-oncall]}
validation:
  - id: public_only
    rule: {name: cidr_not_in, args: {param: cidr, ranges: [private, reserved, loopback, link_local]}}
    stages: [propose, sign, execute]
    message: 사설·예약 대역은 차단할 수 없음
  - id: no_active_overlap
    rule: {name: no_active_overlap, args: {param: cidr}}
    stages: [propose, sign]
submission:
  approvals: 2
  approver_roles: [security-approver]
  role_scope: global
  distinct: true
  self_approval: forbid
  bind_sha: none
  expires_in: 1800
effect: {handler: block_ip, idempotency_key: proposal_id, readback: required}
ontology_edits:
  - create: IpBlock
    set:
      cidr: {param: cidr}
      expires_at: {now_plus: ttl}
      reason: {proposal: reason}
      readback_ok: {const: true}
  - {link: block_for, from: {created: IpBlock}, to: {param: evidence}}
revert: {kind: action_and_expiry, action: unblock_ip}
limits: {per_target_open_proposals: 1, per_day: 50}
audit: {sensitive_params: [], record: [cidr, ttl, gateway, evidence]}
```

`unblock_ip`(U):

```yaml
api_version: action_type.v1
id: unblock_ip
version: auto
description: IP 차단을 만료 전에 해제한다
owner_team: team:security
risk: medium
executor: guard
target: {param: ip_block, object_type: IpBlock}
parameters:
  - {name: ip_block, type: object_ref, object_types: [IpBlock], required: true}
proposers: {roles: [security-oncall]}
validation: []
submission: {approvals: 1, approver_roles: [security-approver], role_scope: global, distinct: true, self_approval: forbid, bind_sha: none, expires_in: 1800}
effect: {handler: unblock_ip, idempotency_key: proposal_id, readback: required}
ontology_edits:
  - {update: ip_block, set: {removed_at: {now: true}}}
revert: {kind: none}
limits: {per_target_open_proposals: 1, per_day: 50}
audit: {sensitive_params: [], record: [ip_block]}
```

`post_review_comment`(P):

```yaml
api_version: action_type.v1
id: post_review_comment
version: auto
description: 리뷰 댓글을 게시한다
owner_team: team:devex
risk: low
executor: publisher
target: {param: pr, object_type: PullRequest}
parameters:
  - {name: pr, type: object_ref, object_types: [PullRequest], required: true}
  - {name: summary, type: markdown, max_bytes: 8192, required: true}
proposers: {bots: [review-bot]}
validation: []
submission: {approvals: 0, approver_roles: [], role_scope: global, distinct: true, self_approval: forbid, bind_sha: repo_head, expires_in: 1800}
effect: {handler: post_review_comment, idempotency_key: proposal_id, readback: required}
ontology_edits: []
revert: {kind: none}
limits: {per_target_open_proposals: 1, per_day: 50}
audit: {sensitive_params: [], record: [pr]}
```
