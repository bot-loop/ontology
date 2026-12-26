# 액션 유형

봇과 사람이 바깥 시스템이나 온톨로지를 바꾸는 일은 모두 액션 유형으로 정의한다. 정의 하나가 파라미터, 검증, 승인 조건, 실행, 확인, 되돌리기, 감사 기록을 한 번에 정한다. 정의 파일의 원본은 `ontology` 저장소 `actions/<id>.yaml`이고 `action_type.v1` JSON Schema로 검사한다.

## 흐름

```text
봇(에이전트, 처리기) 또는 사람
   │ 제안: action_type, params, reason, evidence
   ▼
온톨로지 API ── 파라미터 검사, 검증 규칙 1차 ──▶ Proposal 객체(pending)
   │
   ▼
bot-approval ── 승인 조건(수, 역할, 자기 승인 금지, SHA, 만료), 검증 규칙 2차 ──▶ 서명한 승인 문서(v2)
   │
   ▼
실행기(bot-guard, 게시 전용 액션은 게시기) ── 서명·만료·허용 목록·1회 실행, 인자 재검증 ──▶ 바깥 시스템
   │ readback
   ▼
Execution 객체, 온톨로지 편집(IpBlock 생성 등), bot-record span
   │ 나중에
   ▼
Outcome 객체(사람의 결과로 재채점)
```

- 검증 규칙은 세 번 돈다. 제안할 때(온톨로지 API), 서명 직전(bot-approval), 실행 직전(실행기)
  - 제안과 서명 사이에 객체 상태가 바뀔 수 있어서다(예: 그사이 같은 대역이 이미 차단됨)
  - 실행기는 객체 저장소를 읽지 않는다. 실행기에서는 서명된 파라미터만으로 판단할 수 있는 규칙(형식, 범위, 허용 목록)만 다시 본다. 정의에서 규칙마다 `stages`로 어디서 도는지 적는다
- 모델은 제안까지만 한다. 제안 API는 봇 서비스 계정에 「제안」 권한만 주고, 승인과 실행 권한은 사람과 실행기에만 있다(architecture.md 「권한」)

## 정의 형식 `action_type.v1`

```yaml
id: block_ip                     # ^[a-z][a-z0-9_]{0,63}$, 승인 문서의 action과 같음
version: auto                    # 저장소 검사기가 정의 파일 내용의 SHA-256 앞 16자를 채움
description: 게이트웨이에서 IP 대역을 만료 시각까지 차단한다
owner_team: team:security
risk: high                       # low | medium | high. 승인 수 하한과 실행기 선택을 검사기가 확인
executor: guard                  # guard(bot-guard 실행기) | publisher(모델 없는 게시기)

target:
  param: cidr                    # 대상 객체를 정하는 파라미터. 승인 문서의 target
  object_type: IpBlock           # 만들 객체면 creates: true
  creates: true

parameters:
  - {name: cidr, type: cidr, required: true}
  - {name: ttl, type: duration, required: true, max: 24h}
  - {name: gateway, type: enum, values_from: config.gateways, required: true}
  - {name: evidence, type: object_ref, object_types: [Alert, Incident], required: true}

proposers:                       # 누가 제안할 수 있는지
  bots: [ops-board]
  roles: [security-oncall]

validation:                      # 결정적 검사. 모델을 부르지 않음
  - id: public_only
    rule: cidr_not_in(private, reserved, loopback, link_local)
    stages: [propose, sign, execute]
    message: 사설·예약 대역은 차단할 수 없음
  - id: max_width
    rule: prefix_len >= 24 (v4), >= 48 (v6)
    stages: [propose, sign, execute]
  - id: not_allowlisted
    rule: cidr_disjoint(config.never_block)
    stages: [propose, sign, execute]
  - id: no_active_overlap
    rule: not exists IpBlock[active, overlaps(cidr)]
    stages: [propose, sign]

submission:                      # 승인 조건. bot-approval이 클릭 시점에 다시 판단
  approvals: 2
  approver_roles: [security-approver]
  role_scope: global             # global | target_owner(대상 객체 소유 팀 안의 역할)
  distinct: true
  self_approval: forbid          # 제안자, on_behalf_of 모두 승인 불가
  bind_sha: none                 # none | repo_head | config_head
  expires_in: 30m

effect:
  handler: block_ip              # 실행기 허용 목록의 핸들러 이름
  idempotency_key: proposal_id
  readback: required             # 실행 뒤 대상 시스템을 다시 읽어 파라미터와 같은지 확인

ontology_edits:                  # readback 성공 뒤 온톨로지에 쓰는 것
  - create: IpBlock {cidr, gateway, expires_at: now+ttl, reason, applied_at: now, readback_ok: true}
  - link: block_for -> $evidence

revert:
  kind: action_and_expiry        # none | action | expiry | action_and_expiry
  action: unblock_ip

limits:
  per_target_open_proposals: 1
  per_day: 50

audit:
  sensitive_params: []           # 기록할 때 가릴 파라미터
  record: [cidr, ttl, gateway, evidence]
```

### 필드 규칙

| 필드 | 규칙 |
|---|---|
| `risk` | `high`는 `approvals >= 2`, `executor: guard`, `revert != none`. `medium`은 `approvals >= 1`. `low`도 `approvals >= 1`이 기본이고, `approvals: 0`(정책 승인)은 `post_review_comment` 하나만 허용 |
| `parameters.type` | `string`(길이 상한 필수), `int`(범위 필수), `duration`(상한 필수), `enum`, `cidr`, `sha`, `object_ref`(허용 객체 유형 필수), `markdown`(바이트 상한 필수), `attachment`(내용은 승인 문서 밖, 해시만 서명) |
| `validation.rule` | 등록된 규칙 함수 이름과 인자. 자유 식을 받지 않는다. 규칙 함수는 온톨로지 서비스와 실행기에 같은 테스트 벡터로 구현 |
| `submission.role_scope` | `target_owner`면 대상 객체에서 `repo_owned_by`·`path_owned_by`·`deploy_of`를 따라 소유 팀을 찾고(Issue는 domain-ontology.md 「Issue의 소유 팀」, 새 PR은 「새 PR의 소유 팀」) 그 팀 안에서 역할을 가진 사람만 셈 |
| `submission.bind_sha` | `repo_head`는 대상 저장소 기본 브랜치나 PR head(`open_pr`은 `base` 브랜치의 head), `config_head`는 설정 저장소 head. 승인 문서의 `bound_sha`로 들어가고 실행기가 실행 직전 다시 비교 |
| `effect.readback` | `required`만 허용. readback 실패는 실행 실패로 기록하고 재실행하지 않는다(bot-approval의 1회 실행 규칙) |
| `revert.action` | 같은 저장소에 정의된 다른 액션 유형이어야 함. 되돌리기도 제안·승인·실행을 거친다 |
| `version` | 정의를 바꾸면 버전이 바뀐다. 이미 나간 제안은 제안 당시 버전으로 승인·실행하고, 실행기는 허용 목록에 그 버전이 있을 때만 실행 |

- 검사기(`ontology lint actions`)가 위 규칙과 함께 확인하는 것
  - `effect.handler`가 bot-guard 허용 목록 이름과 같은지(bot-guard 저장소의 핸들러 목록 파일과 대조)
  - `proposers.bots`의 봇 정의가 이 액션을 `actions`에 적었는지(bot-runtime `bot.v1`과 대조)
  - `revert.action`이 있고 그 액션의 `target.object_type`이 같은지

## 승인 문서와의 관계

지금 승인 문서 v1(bot-guard README 「승인 문서 형식 v1」)은 `action`, `target`, `reason`, `bound_sha` 넷으로 대상을 정한다. 파라미터가 여럿인 액션 유형(TTL, 게이트웨이, 댓글 위치)을 담을 자리가 없다. 그래서 v2를 정의한다.

| v2 필드 | 출처 | 실행기 검사 |
|---|---|---|
| v1 필드 10개 | 그대로 | 그대로 |
| `action_type_version` | 정의 버전(16진 16자) | `guard.toml` 허용 목록에 `(action, version)` 쌍이 있어야 실행 |
| `params` | 정의의 파라미터를 정의 순서대로 담은 JSON 객체 | 정의의 `execute` 단계 검증 규칙을 실행기가 다시 돌림 |
| `attachments` | `[{name, sha256, size}]` | 함께 받은 첨부 바이트의 SHA-256과 크기를 비교. 다르면 거부 |

- 서명 대상은 v1과 같이 payload 바이트 그대로다. 도메인 접두사는 `bot-loop/approval/v2\0`로 바꿔 v1 문서를 v2로 재사용하지 못하게 한다
- `target`은 정의의 `target.param` 값을 그대로 넣는다. 실행기의 대상 허용 목록 검사가 v1과 같은 자리에서 돈다
- 첨부는 리뷰 댓글 본문, 이슈 본문처럼 16KiB 봉투에 넣기 큰 값에만 쓴다. 실행기는 첨부를 표준 입력이나 파일로 받아 해시를 맞춘 뒤에만 쓴다
- v1은 실행기가 운영에 나간 적이 없다. v2만 운영 형식으로 두고 bot-approval의 v1 발급과 bot-guard의 v1 검증·테스트 벡터를 지운다(ADR-0003)

## 공통 감사 필드

액션 한 건은 Proposal, Approval(여럿), Execution, Outcome 객체로 남고 같은 내용이 bot-record span으로도 나간다. 객체는 질의용, span은 trace로 경과를 보는 용도다.

| 필드 | 어디에 | 내용 |
|---|---|---|
| `proposal_id` | 모두 | 제안 ID. 승인 문서의 `proposal_id` |
| `action_type`, `action_type_version` | Proposal | 정의와 버전 |
| `params` | Proposal | `sensitive_params`는 해시만 |
| `requested_by`, `on_behalf_of` | Proposal | 봇이면 `bot:<id>`, 사람이면 `person:<id>`. 봇이 사람 요청으로 움직였으면 그 사람 |
| `proposed_in` | Proposal | 제안한 BotRun의 trace ID |
| `evidence_refs` | Proposal | 근거 객체 ID 목록 |
| `approver`, `role_at_decision`, `decided_at` | Approval | 클릭 시점에 확인한 역할 |
| `key_id`, `nonce` | Execution | 승인 문서 서명 키와 1회 값 |
| `executor_version`, `external_ref`, `readback_ok` | Execution | 실행기 판, 바깥 시스템의 결과 ID(이슈 URL, 커밋 SHA, 리뷰 ID) |
| `refusal` | `proposal_event` 표 | 거부 코드(`validation:<id>`, `self_approval`, `sha_mismatch`, `expired` 등). 상태 바뀜마다 한 행이고 코드 밖의 글은 DB가 거부한다 |

- bot-record span 속성 대응: `bot.proposed_action`(JSON), `bot.approval_status`, `bot.approved_by`, `bot.approval_bound_sha`, `bot.approval_expires_at`은 지금 스키마에 있다. `bot.action_type_version`, `bot.proposal_id`, `bot.refusal`을 더한다(bot-record 스키마 이슈)

## 첫 액션 유형 다섯

### `block_ip` IP 대역 차단

위 예시가 전체 정의다. 요점만 적는다.

- 제안: ops-board(5분 창 규칙 탐지), 보안 온콜
- 승인: `security-approver` 2인, 자기 승인 금지, 30분 만료
- 실행: bot-guard `block_ip` 핸들러가 게이트웨이 차단 목록에 만료와 함께 넣고 readback
- 되돌리기: `unblock_ip`(승인 1인, `security-approver`)와 만료 자동 해제. 만료 청소는 실행기의 예약 작업이 하고 결과를 IpBlock `removed_at`에 남김
- 재채점: 해제 사유가 `false_positive`면 `Outcome(kind=wrong_block)`. ops-board 측정 이슈의 오차단 수가 이 값을 센다
- 기존 코드: bot-approval `ipblock`의 검사(사설·예약·너무 넓은 대역, 허용 목록, 만료 필수, readback)를 그대로 검증 규칙으로 옮긴다

### `post_review_comment` 리뷰 댓글 게시

| 항목 | 값 |
|---|---|
| risk, executor | `low`, `publisher` |
| 대상 | `PullRequest` |
| 파라미터 | `pr`(object_ref PullRequest), `head_sha`(sha), `comments`(attachment, 줄 지적 배열 JSON, 최대 30개), `summary`(markdown, 8KiB) |
| 제안 | review-bot |
| 검증 | 대상 PR이 이 실행을 부른 PR과 같음, `head_sha`가 PR의 현재 head와 같음, 지적마다 `path`가 PR 변경 경로 안에 있음, 같은 실행에서 요약 댓글 하나 |
| 승인 | 0(정책 승인). 승인자 칸에 `policy:post_review_comment@<version>`을 넣어 서명 |
| 실행 | 게시기가 PR 리뷰 API로 한 번에 올림. readback은 올린 리뷰 ID로 다시 읽어 댓글 수 비교. 리뷰 ID는 `Execution.external_ref`에 남김 |
| 되돌리기 | `dismiss_review_comment`(사람 1인 승인, 대상 저장소 소유 팀 `member`). 철회할 `review_id`가 대상 `pr`에 올린 리뷰인지 확인함(`review_of_pr`) |
| 재채점 | Finding별 `applied_before_merge`, `outdated_7d`, 사람 라벨 6분류 |

- 사람 승인 없는 정책 승인은 이 액션 하나만 허용한다(ADR-0003). 리뷰 댓글은 되돌릴 수 있고 PR 하나에 갇힌다. 대신 실행기를 게시기로 좁히고 게시기는 변경 토큰이 없다(댓글 쓰기 권한만)
- 이 액션을 액션 유형으로 두는 이유는 감사 기록과 재채점을 다른 액션과 같은 Proposal·Execution·Outcome 모양으로 모으기 위해서다
- `dismiss_review_comment`는 `pr`의 소유 팀이 승인하고 `review_id`의 리뷰를 철회한다. 둘이 어긋나면 승인 권한이 없는 저장소의 리뷰가 철회되므로 제안과 서명 단계에서 소속을 본다. `external_ref`가 `review_id`인 실행이 `pr`를 대상으로 한 `post_review_comment` 제안의 것이어야 하고, 어긋나면 `validation:review_of_pr`로 거부한다
  - 확인은 규칙 함수가 맡는다. 근거인 실행 기록이 객체 저장소에 있고 실행기는 객체 저장소를 읽지 않는다. 리뷰가 달린 PR은 바뀌지 않아 서명 뒤에 결과가 달라지지 않는다
  - 실행 기록이 없는 리뷰(사람이 쓴 리뷰, 다른 봇이 직접 올린 리뷰)는 `dismiss_review_comment`로 철회하지 못한다
- PR 작성자라는 이유로 `dismiss_review_comment`를 승인할 수는 없다. 승인자는 대상 저장소 소유 팀의 `member`만이다
  - `approver_roles`는 역할 이름만 받고 PR 작성자는 대상마다 달라지는 속성이라 역할로 적을 수 없다
  - 작성자를 승인자로 인정하면 저장소 소유 팀 밖의 사람도 자기 PR의 리뷰를 치울 수 있다
  - 작성자가 소유 팀의 `member`이고 제안자가 아니면 그 역할로 승인할 수 있다

### `create_issue` 이슈 생성

| 항목 | 값 |
|---|---|
| risk, executor | `medium`, `guard` |
| 대상 | `Repo`(GitHub) 또는 Jira 프로젝트 |
| 파라미터 | `tracker`(enum), `container`(repo 또는 project 키), `title`(string 480바이트), `body`(attachment, 64KiB), `labels`(enum 배열, 허용 목록), `dedupe_key`(string 128자), `evidence`(object_ref Endpoint·Alert·Finding·Thread) |
| 제안 | ops-board(늘 느린 엔드포인트), work-bot(메신저 요청), 사람 누구나 |
| 검증 | `container`가 허용 목록 안, 같은 `dedupe_key`로 열린 이슈나 대기 제안 없음, 라벨이 허용 목록 안, 본문에 `data:customer` 표지 객체 내용이 없음 |
| 승인 | 1인, `role_scope: target_owner`(`container`의 소유 팀 구성원, domain-ontology.md 「Issue의 소유 팀」), 자기 승인 금지 |
| 실행 | bot-guard 이슈 핸들러. 본문 끝에 `proposal_id`를 넣어 재시도해도 같은 이슈를 찾게 함. readback으로 제목·라벨 비교 |
| 되돌리기 | `close_issue`(승인 1인, 같은 범위) |
| 재채점 | 이슈 종료 뒤 대상 Endpoint의 p50 변화(`p50_delta_ms`), 30일 안에 「중복」·「안 함」으로 닫힘 |

#### 화면 QA 실패의 제안

`uiqa issue-draft`(`ui-qa` 저장소)는 실패한 TC 하나로 `create_issue` 초안을 만들고 게시하지 않는다. 이 초안은 사람만 제안한다.

| 항목 | 결정 |
|---|---|
| 제안하는 봇 | `ui-qa`를 `proposers.bots`에 넣지 않음 |
| 실패를 가리키는 유형 | `BotRun`. 지금은 `evidence`에 넣지 않음 |
| 사람이 넣는 근거 | `Endpoint`(기대와 다른 요청의 엔드포인트) 또는 `Thread`(실패를 알린 스레드) |

- 사람만 제안하는 이유
  - 초안의 상황 설명은 사람이 쓴다. 비어 있으면 ui-qa가 게시를 거부한다
  - 실패 원인 후보(제품, 자동화 등)는 사람이 확정하기 전의 값이다
  - bot-runtime의 `ui-qa` 봇 정의는 CI에서만 도는 `external`이고 `actions`가 비어 있다
- `BotRun`을 고른 이유: ui-qa는 TC 실행마다 span을 하나 남기고 `task_key`가 `ui-qa/<TC id>`다. 다른 유형은 실패 하나를 가리키지 못한다
  - `CheckRun`은 CI job 단위라 여러 TC가 한 객체를 가리킨다
  - `Finding`은 리뷰 봇이 PR에 남긴 지적이다
- `BotRun`을 아직 `evidence`에 넣지 않는 이유
  - 판정이 `fail`인 TC도 `execution_status`는 `success`다. 판정은 span의 `bot.uiqa.verdict`에만 있고 `BotRun`에는 그 속성이 없어 승인자가 실패를 확인할 수 없다
  - ui-qa의 span은 CI artifact로만 남아 온톨로지에 객체가 생기지 않는다
  - `object_types`는 제안자를 구분하지 않는다. 넣으면 `ops-board`와 `work-bot`이 자기 실행을 근거로 댈 수 있다
- 맞는 `Endpoint`나 `Thread`가 없으면 `create_issue`로 제안하지 않는다. 사람이 트래커에 직접 이슈를 만든다
- 위 세 이유가 모두 없어지면 `BotRun`을 넣을지 다시 정한다. 필요한 것은 판정 속성, span 수집, 근거를 `ui-qa`의 실패한 실행으로 좁히는 검증 규칙이다

### `promote_deploy` 배포 승격

| 항목 | 값 |
|---|---|
| risk, executor | `high`, `guard` |
| 대상 | `Service` |
| 파라미터 | `service`(object_ref), `from_env`, `to_env`(enum), `image_digest`(sha256), `check_run`(object_ref, deploy-check 실행), `notes`(attachment, 배포 노트) |
| 제안 | deploy-check(확인 통과 뒤), 서비스 소유 팀 |
| 검증 | `check_run`이 같은 digest에서 통과했고 24시간 안, `from_env`에 그 digest가 실제로 떠 있음(readback 기록), 대상 서비스에 열린 sev1·sev2 Incident 없음, 배포 금지 창 밖 |
| 승인 | tier 1 서비스는 2인, 나머지 1인. `release-approver` 역할, `role_scope: target_owner`, 자기 승인 금지, `bind_sha: config_head`, 2시간 만료 |
| 실행 | bot-guard promote 핸들러가 설정 저장소에 커밋. 부모 커밋이 `bound_sha`와 다르면 거부(비교 후 교체). readback은 배포 도구의 동기화 상태와 실행 중 digest |
| 되돌리기 | `rollback_deploy`(이전 digest로 같은 경로, 승인 1인) |
| 재채점 | 14일 안 되돌림이나 핫픽스(`revert_or_fix_within_14d`), 배포 뒤 1시간 오류율 변화 |

### `mute_alert` 알림 음소거

| 항목 | 값 |
|---|---|
| risk, executor | `medium`, `guard` |
| 대상 | `Alert` 규칙(지문 단위) |
| 파라미터 | `alert`(object_ref), `matchers`(string 배열, 규칙과 라벨), `duration`(duration, 최대 7일), `reason`(string 512자) |
| 제안 | ops-board(14일 4회 반복·반응 없음·「안 봐도 됐어요」 2표 규칙), 온콜 |
| 검증 | `matchers`가 그 알림 규칙 하나에만 맞음(넓은 매처 거부), tier 1 SLO 호출 알림이면 열린 Incident가 있을 때만, 팀당 동시 음소거 20개 이하 |
| 승인 | 1인, `oncall` 역할, `role_scope: target_owner`, 자기 승인 금지, 1시간 만료 |
| 실행 | bot-guard가 알림 관리자 silence API에 만료와 함께 넣고 readback |
| 온톨로지 편집 | `Mute`를 만들어 `scope`에 `matchers`, `until`, `reason`을 쓰고 `mute_of` 링크로 대상 `Alert`에 이음 |
| 되돌리기 | `unmute_alert`(사람 1인 승인, 소유 팀 `oncall`). 해제할 `mute`가 대상 `alert`에 건 음소거인지 확인함(`mute_of_alert`) |
| 재채점 | 음소거 중 같은 규칙으로 실제 장애가 났는지(`Incident.incident_from`이 그 Alert), 만료 뒤 7일 반복 횟수 |

- `unmute_alert`는 `alert`의 소유 팀이 승인하고 `mute`를 바꾼다. 둘이 다른 팀의 것이면 승인 권한이 없는 음소거가 풀리므로 제안과 서명 단계에서 `mute`의 `mute_of` 링크가 `alert`를 가리키는지 본다. 어긋나면 `validation:mute_of_alert`로 거부한다
- `Mute.alert_rule`은 액션이 쓰지 않는 `derived` 속성이다. 계산 작업이 `mute_of`가 가리키는 `Alert.rule`에서 채운다
  - 액션 정의의 값 표현은 대상 객체의 속성을 읽지 못한다. 파라미터로 따로 받으면 `matchers`와 다른 규칙 이름이 적힐 수 있다
- `mute_of` 링크는 `mute_alert`만 만든다. 링크가 없는 음소거(알림 관리자에서 직접 건 것)는 소속을 확인할 수 없어 `unmute_alert`로 해제하지 못한다

## 뒤에 더한 액션 유형

### `open_pr` PR 열기

| 항목 | 값 |
|---|---|
| risk, executor | `medium`, `guard` |
| 대상 | 새 `PullRequest`. 승인 문서의 `target`은 `repo` 값 |
| 파라미터 | `repo`(string 200바이트, `소유자/이름`), `base`(string 200바이트, 기준 브랜치), `title`(string 480바이트), `body`(attachment, 64KiB), `changes`(attachment, 256KiB, 파일 전체 내용 JSON) |
| 제안 | 사람 누구나 |
| 검증 | `repo`가 허용 목록 `config.pr_repos` 안 |
| 승인 | 1인, `member` 역할, `role_scope: target_owner`(`repo`의 소유 팀 구성원, domain-ontology.md 「새 PR의 소유 팀」), 자기 승인 금지, `bind_sha: repo_head`, 24시간 만료 |
| 실행 | bot-guard `open_pr` 핸들러가 새 브랜치에 커밋 하나를 올리고 PR을 엶. `base`의 head가 `bound_sha`와 다르면 거부. readback은 작성자, 기준 브랜치, 제목, 본문, 첫 커밋의 파일 내용 |
| 되돌리기 | 없음. 사람이 PR을 닫음 |

- `changes`의 형식, 바꿀 수 있는 경로, readback 순서의 원본은 `bot-guard` 저장소 `docs/design/v0.1-executor.md`의 「`open_pr`」 절이다
- `config.pr_repos`는 bot-guard `guard.toml`의 `[exec.lists]`에 `pr_repos`로 적는다. 온톨로지 서비스 설정도 같은 이름을 쓴다
  - bot-guard는 `[[exec.open_pr]]`에서 `(repo, base)`와 경로를 한 번 더 본다. 저장소가 두 곳에 모두 있어야 실행한다
  - `open_pr`을 허용 목록에 적고 `pr_repos`를 빠뜨리면 bot-guard가 설정 오류(`list_missing`)로 시작하지 않는다
- 봇은 제안하지 못한다. 지금 PR을 제안하는 봇이 없다. 필요한 봇이 생기면 `proposers.bots`에 더하고 허용 목록의 버전을 올린다
- 되돌리기 액션을 두지 않은 이유: 핸들러는 머지하지 않아 PR을 닫으면 기본 브랜치에 남는 변경이 없다. PR을 닫는 핸들러도 없다

## 다른 저장소에 생기는 일

| 저장소 | 할 일 |
|---|---|
| `ontology` | `action_type.v1` 스키마, 정의 검사기, 제안 API, 검증 규칙 함수(제안 단계) |
| `bot-approval` | 정의에서 승인 조건 읽기, 클릭 시점 역할 확인을 온톨로지 권한 API로, 승인 문서 v2 서명(v1 발급 삭제), `post_review_comment` 정책 승인 |
| `bot-guard` | 승인 문서 v2 검증, `(action, version)` 허용 목록, 실행 단계 검증 규칙(같은 테스트 벡터), 첨부 해시 확인 |
| `bot-record` | span 속성 3개 추가, Outcome을 score로 내보내기 |
| bot-runtime | 게시기가 `executor: publisher` 액션을 승인 문서로 받기, 봇 정의 `actions`와 액션 유형 대조, 올린 리뷰 ID를 `Execution.external_ref`로 기록 |
