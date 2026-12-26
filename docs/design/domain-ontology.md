# 도메인 온톨로지 초안

bot-loop가 다루는 업무 대상을 객체 유형과 링크 유형으로 정의한 초안이다. 정의 형식은 `ontology.v1`이고(architecture.md), 이 문서의 표가 첫 정의 파일의 원본이 된다.

## 표기 규칙

- 객체 ID는 `<유형>:<출처 자연 키>` 문자열이다. 예: `pr:R_kgDOWcgrvg#123`, `endpoint:api/GET /orders/{id}`
  - 출처가 주는 불변 키를 쓴다. 이름이 바뀌는 값(저장소 이름, 사람 이름)은 속성으로 둔다
  - GitHub 저장소와 이슈는 `node_id`, 저장소에 딸린 PR·커밋·체크는 저장소의 `node_id`에 번호나 SHA를 붙인 값(`collect-github.md` 「객체」), Slack 사용자는 `U...` ID, Jira 이슈는 숫자 `id`를 키로 쓰고 사람이 읽는 키(`acme/api`, `PROJ-12`)는 속성으로 둔다
- 속성마다 쓰는 쪽(owner)이 하나다
  - `source`: 수집기가 출처에서 읽어 쓴다. 액션은 이 속성을 직접 바꾸지 못한다
  - `action`: 온톨로지 액션 유형만 쓴다(Proposal, Approval, 담당 지정 등)
  - `derived`: 다른 객체에서 계산해(집계, 최근 값) 저장하는 열이다. 계산 작업이 덮어쓴다. 저장하지 않는 계산은 속성으로 두지 않고 저장된 질의에 둔다
- 객체 유형 표의 「쓰는 쪽」은 공통 속성과 속성의 기본값이다. 다른 쪽이 쓰는 속성은 `` `label`(action) ``, `` `stale`(derived) ``처럼 이름 바로 뒤 괄호의 첫 말로 적는다
- 모든 객체에 공통 속성을 둔다

| 속성 | 뜻 |
|---|---|
| `id` | 위 형식의 객체 ID |
| `source_system`, `source_version` | 출처와 그 출처의 버전 값(GitHub `updated_at`, Jira `updated`, OTel 집계 창 끝과 `revision`). 오래된 버전이 새 버전을 덮지 못하게 비교한다 |
| `observed_at` | 수집기가 마지막으로 출처와 맞춘 시각 |
| `deleted_at` | 출처에서 지워졌거나 접근할 수 없게 된 시각. 행은 보관 기간까지 남긴다 |
| `markings` | 접근 표지. `repo:<id>`, `team:<id>`, `data:customer`, `pii` 등(architecture.md 「권한」). 저장하기 전에 지워진 객체는 `tombstone`(collector.md 「쓰기 규칙」) |

- 신선도는 「출처 변경 → 온톨로지 반영」 지연의 목표다. 웹훅 경로 p95 목표와 전체 재대조 주기를 함께 적는다. 재대조는 웹훅을 놓쳤을 때의 상한이다
  - 표의 「즉시」, 「실행 직후」, 「정의 병합 직후」는 정의의 `1m`이다. `/` 뒤가 없거나 「없음」이면 재대조가 없다

## 객체 유형

### 코드와 변경

| 유형 | 주요 속성 | 출처 | 신선도(웹훅 p95 / 재대조) | 쓰는 쪽 |
|---|---|---|---|---|
| `Repo` | `full_name`, `default_branch`, `visibility`, `archived`, `topics`, `codeowners_sha` | GitHub REST·웹훅 `repository` | 2분 / 6시간 | `source:github` |
| `Service` | `name`, `tier`(1~3), `runtime`, `deploy_target`, `slo_ref` | 서비스 카탈로그 파일(저장소 안 `service.yaml`) | 2분(push 웹훅) / 6시간 | `source:catalog` |
| `PullRequest` | `number`, `title`, `state`, `draft`, `author`, `base`, `head_sha`, `merge_sha`, `merged_at`, `closed_at`, `changed_paths_ref`, `labels` | GitHub 웹훅 `pull_request` | 2분 / 1시간(열린 것만) | `source:github` |
| `Commit` | `sha`, `author_login`, `committed_at`, `message_title`, `paths_ref` | GitHub 웹훅 `push` | 2분 / 6시간 | `source:github` |
| `Finding` | `rule_id`, `rule_version`, `path`, `line`, `severity`, `severity_raw`, `category`, `review_sha`, `label`(action, 6분류), `applied_before_merge`(derived), `outdated_7d`(derived) | review-bot 실행 기록(bot-record span), 사람 라벨은 액션 | 실행 직후 / 하루 | `source:botrun` |
| `CheckRun` | `name`, `head_sha`, `status`, `conclusion`, `started_at`, `completed_at`, `attempt`, `workflow_ref` | GitHub 웹훅 `check_run`·`workflow_run` | 2분 / 1시간 | `source:github` |
| `Deploy` | `service`, `env`, `version`, `image_digest`, `config_commit`, `started_at`, `finished_at`, `result`, `rolled_back_at` | 설정 저장소 커밋, Argo CD 이벤트, deploy-check 실행 기록 | 2분 / 1시간 | `source:deploy` |

### 운영

| 유형 | 주요 속성 | 출처 | 신선도 | 쓰는 쪽 |
|---|---|---|---|---|
| `Endpoint` | `service`, `method`, `route`(템플릿), `p50_ms_by_hour`(derived, 최근 14일), `p99_ms_by_hour`(derived, 최근 14일), `req_per_h`, `error_rate`, `slow_hours_14d`(derived) | OTel span 집계(ops-board DDSketch), servicegraph | 1시간 집계 창 / 하루 | `source:ops_board` |
| `Alert` | `rule`, `severity`, `fired_at`, `resolved_at`, `fingerprint`, `reactions`, `noise_votes` | 알림 관리자 웹훅, 메신저 반응 | 1분 / 15분 | `source:alert` |
| `Incident` | `title`, `severity`, `opened_at`, `mitigated_at`, `resolved_at`, `commander`, `postmortem_ref` | 장애 도구 또는 Jira 장애 프로젝트 | 2분 / 1시간 | `source:incident` |
| `IpBlock` | `cidr`, `reason`, `expires_at`, `applied_at`, `readback_ok`, `removed_at`, `gateway` | 액션 `block_ip` 결과와 게이트웨이 차단 목록 readback | 실행 직후 / 15분(차단 목록 재대조) | `action` |
| `Mute` | `alert_rule`(derived), `scope`, `until`, `reason` | 액션 `mute_alert` 결과와 알림 관리자 readback | 실행 직후 / 15분 | `action` |

### 일과 사람

| 유형 | 주요 속성 | 출처 | 신선도 | 쓰는 쪽 |
|---|---|---|---|---|
| `Issue` | `tracker`(`github`, `jira`), `key`, `title`, `status`, `status_category`, `assignee`, `reporter`, `labels`, `due`, `updated_at`, `url`, `body_hash` | Jira 웹훅·REST, GitHub `issues` 웹훅 | 2분 / 1시간 | `source:issue` |
| `Person` | `display_name`, `github_login`, `slack_user_id`, `jira_account_id`, `active` | 사내 디렉터리(SCIM 또는 IdP), 각 도구 ID 대응표 | 1시간 / 하루 | `source:idp` |
| `Team` | `name`, `slug`, `parent`, `oncall_schedule_ref`, `channel_id` | IdP 그룹 또는 GitHub 팀 | 1시간 / 하루 | `source:idp` |
| `Unit` | `name`, `kind`(조직 단위), `lead` | 조직도 | 하루 / 하루 | `source:idp` |
| `Doc` | `kind`(`wiki`, `spec`, `plan`, `runbook`), `title`, `url`, `source_hash`, `canonical`(정본 여부), `stale`(derived) | llm-wiki 저장소, 문서 도구 내보내기 | 10분(push) / 하루 | `source:doc` |
| `Thread` | `channel_id`, `thread_ts`, `started_at`, `bot_replies`, `resolved` | Slack 이벤트(관문 inbox) | 1분 / 없음(이벤트로만) | `source:slack` |

- `Person`은 연락에 필요한 ID만 둔다. 이메일, 전화번호, 직급은 두지 않는다
- `Thread`는 메시지 본문을 저장하지 않는다. 본문이 필요하면 bot-record의 `bot.input_ref`처럼 가려진 저장 위치를 가리킨다

### 봇과 결정

| 유형 | 주요 속성 | 출처 | 신선도 | 쓰는 쪽 |
|---|---|---|---|---|
| `Bot` | `bot_id`, `definition_version`, `owner_team`, `kind`, `data_scope`, `enabled`, `budget` | bot-runtime 봇 정의(`bot.v1`) | 정의 병합 직후 / 하루 | `source:botdef` |
| `BotRun` | `trace_id`, `bot`, `trigger`, `task_key`, `execution_status`, `model`, `prompt_version`, `cost_usd`, `latency_ms`, `verified`, `unverified` | bot-record span(OTel Collector → 온톨로지 수집기), software-factory 저널 | 1분 / 하루(대사와 같은 창) | `source:botrun` |
| `Proposal` | `action_type`, `action_type_version`, `params`, `reason`, `bound_sha`, `requested_by`(봇 또는 사람), `on_behalf_of`, `status`, `expires_at`, `evidence_refs` | 액션 제안(온톨로지 API) | 즉시 / 하루 | `action` |
| `Approval` | `proposal`, `approver`, `decision`(`approve`, `reject`), `decided_at`, `role_at_decision` | bot-approval 이벤트 | 즉시 / 하루 | `action` |
| `Execution` | `proposal`, `envelope_nonce`, `executor_version`, `started_at`, `result`, `readback_ok`, `external_ref` | bot-guard 실행 기록 | 즉시 / 하루 | `action` |
| `Outcome` | `subject`(Proposal 또는 Finding), `kind`, `value`, `decided_by`(`human`, `rule`), `decided_at` | 재채점 작업, 사람 라벨 액션 | 하루 | `action` |

- `Outcome`이 Palantir의 액션 기록과 우리 구성이 갈라지는 자리다. 결정 기록에 더해 「그 결정이 나중에 맞았는지」를 사람의 결과로 붙인다(mapping.md 「다르게 할 것」)
  - 예: `block_ip` 제안 → 3일 뒤 오차단으로 해제됨, `post_review_comment` → 머지 전 반영됨, `promote_deploy` → 14일 안 되돌림 없음

## 링크 유형

| 링크 | 방향(카디널리티) | 근거 데이터 | 쓰는 쪽 |
|---|---|---|---|
| `repo_owned_by` | Repo → Team (N:1, 기본 소유) | CODEOWNERS 기본 규칙 | `source:github` |
| `path_owned_by` | Repo → Team (N:M, 경로 단위, 속성 `pattern`) | CODEOWNERS | `source:github` |
| `service_in_repo` | Service → Repo (N:1) | `service.yaml` 위치 | `source:catalog` |
| `endpoint_of` | Endpoint → Service (N:1) | OTel `service.name` | `source:ops_board` |
| `calls` | Endpoint → Endpoint (N:M, 속성 `calls_per_h`, `p50_ms`) | OTel servicegraph | `source:ops_board` |
| `pr_in` | PullRequest → Repo (N:1) | GitHub | `source:github` |
| `pr_contains` | PullRequest → Commit (1:N) | GitHub | `source:github` |
| `pr_fixes` | PullRequest → Issue (N:M) | PR 본문 키, Jira 개발 패널 | `source:github` |
| `finding_on` | Finding → PullRequest (N:1) | review-bot 기록 | `source:botrun` |
| `check_for` | CheckRun → Commit (N:1) | GitHub | `source:github` |
| `deploy_of` | Deploy → Service (N:1) | 설정 저장소 경로 | `source:deploy` |
| `deploy_includes` | Deploy → Commit (N:M, 지난 배포와의 차이) | 이미지 라벨의 커밋, 비교 API | `source:deploy` |
| `alert_on` | Alert → Endpoint 또는 Service (N:1) | 알림 라벨 | `source:alert` |
| `incident_from` | Incident → Alert (1:N) | 장애 도구 | `source:incident` |
| `block_for` | IpBlock → Incident 또는 Alert (N:1) | 제안의 근거 | `action` |
| `mute_of` | Mute → Alert (N:1) | 액션 `mute_alert`의 대상 | `action` |
| `assigned_to` | Issue → Person (N:1) | 트래커 | `source:issue` |
| `issue_in` | Issue → Repo (N:1, GitHub 이슈만) | 트래커 | `source:issue` |
| `member_of` | Person → Team (N:M), Team → Unit (N:1) | IdP | `source:idp` |
| `authored` | Person → PullRequest·Commit (1:N) | 로그인 대응표 | `source:github` |
| `doc_mentions` | Doc → Service·Endpoint·Repo (N:M, 속성 `evidence_span`) | 규칙 추출(경로, 서비스 이름, 용어집) | `source:doc_extract` |
| `doc_owned_by` | Doc → Team (N:1) | 정본 프런트매터 | `source:doc` |
| `run_of` | BotRun → Bot (N:1) | span `bot.id` | `source:botrun` |
| `run_on` | BotRun → PullRequest·Issue·Thread·Deploy·Alert (N:1) | span `bot.task_key`, `bot.pr_number`, `bot.thread_id` | `source:botrun` |
| `proposed_in` | Proposal → BotRun (N:1) | 제안의 `traceparent` | `action` |
| `proposal_targets` | Proposal → 대상 객체 (N:1) | 액션 유형의 대상 파라미터 | `action` |
| `approval_of`, `execution_of` | Approval·Execution → Proposal (N:1) | 승인·실행 기록 | `action` |
| `outcome_of` | Outcome → Proposal·Finding (N:1) | 재채점 | `action` |

- 링크도 속성처럼 쓰는 쪽이 하나다. `doc_mentions`는 규칙 추출기만, `assigned_to`는 트래커 수집기만 쓴다
- 담당 지정처럼 사람이 정하는 링크는 출처 시스템(Jira 담당자, CODEOWNERS)을 바꾸는 액션으로 만든다. 온톨로지 안에만 있는 담당 링크는 두지 않는다

### 쓰는 쪽을 정한 근거

- `Finding.applied_before_merge`, `outdated_7d`는 `derived`다
  - review-bot의 채점(`score merged`, `score outdated`)이 리뷰한 커밋, 머지 커밋, 그 뒤 이력을 견줘 계산하는 값이다
  - 머지와 7일 창이 지나야 정해진다. 실행 직후의 실행 기록에는 없어 `source:botrun`이 쓸 수 없고, 사람이나 액션이 고치는 값도 아니다
- `repo_owned_by`의 쓰는 쪽은 `source:github` 하나다
  - 링크는 행 전체를 쓰는 쪽이 하나다. CODEOWNERS와 카탈로그 둘이 쓰면 값이 다를 때 뒤에 쓴 쪽이 승인 팀을 바꾼다
  - CODEOWNERS는 저장소 안에 있고 `path_owned_by`와 원본이 같다. 카탈로그(`service.yaml`)는 서비스 단위라 저장소 하나에 여럿일 수 있다
  - CODEOWNERS 기본 규칙이 없는 저장소는 링크가 없고, 소유 팀이 필요한 승인은 거부된다

### Issue의 소유 팀

`role_scope: target_owner`인 `create_issue`, `close_issue`의 소유 팀은 아래 순서로 찾는다. 어느 단계든 값이 없으면 승인을 거부한다.

| 트래커 | `create_issue`(대상 이슈가 아직 없음) | `close_issue`(대상 `Issue`) |
|---|---|---|
| GitHub | `container`와 `full_name`이 같은 `Repo` → `repo_owned_by` → `Team` | `Issue` → `issue_in` → `Repo` → `repo_owned_by` → `Team` |
| Jira | 설정 `config.jira_project_owners`에서 `container`(프로젝트 키)의 팀 | 같은 설정에서 `Issue.key`의 프로젝트 키(`PROJ-12`면 `PROJ`)의 팀 |

- Jira 프로젝트와 팀을 잇는 객체가 없어 설정으로 둔다
- `issue_in`은 GitHub 이슈에만 만든다

### 새 PR의 소유 팀

`open_pr`은 `role_scope: target_owner`인데 승인할 때 대상 PR이 아직 없다. `repo`와 `full_name`이 같은 `Repo` → `repo_owned_by` → `Team`으로 찾는다. 어느 단계든 값이 없으면 승인을 거부한다.

## 회의 메모의 쓰임과 질의

질의는 온톨로지 질의 API의 형식(architecture.md 「질의」)으로 적는다. 모두 읽기 전용이고 호출한 사람(또는 봇이 대신하는 사람)의 권한으로 걸러진다.

### 기획서 → 담당 유닛·담당자 추천

1. `Doc(url=<기획서>)`의 `doc_mentions`로 Service·Endpoint·Repo를 얻는다. 추출 근거 줄(`evidence_span`)을 함께 돌려준다
2. Service → `service_in_repo` → Repo → `path_owned_by`(바뀔 경로가 기획서에 있으면 경로 일치) 또는 `repo_owned_by` → Team → Unit
3. 같은 Repo에서 최근 90일 `authored`가 많은 Person 상위 3명. `active=false`는 뺀다
4. 결과: 팀 후보 1~3, 사람 후보, 각 근거(CODEOWNERS 줄, 최근 PR 번호)

```text
traverse Doc[url=$doc] -doc_mentions-> Service -service_in_repo-> Repo
  -> {owners: Repo -repo_owned_by-> Team -> Unit,
      recent: Repo <-pr_in- PullRequest[merged_at>=90d] <-authored- Person[active] | count by Person | top 3}
```

- 측정: 추천을 그대로 쓴 비율은 `Outcome(kind=assignee_accepted)`로 남긴다(bot-record score `assignee_accepted`)

### 늘 느린 엔드포인트

```text
list Endpoint[slow_hours_14d>=24, p50_ms_by_hour.max>=300]
  where not exists Endpoint <-proposal_targets- Proposal[action_type=create_issue, status in (pending, executed)]
  order by slow_hours_14d desc
```

- `slow_hours_14d`는 최근 14일 가운데 p50이 300ms 이상이고 요청이 10건 이상인 시간 수다. 기준은 ops-board `rules/slow.yaml`이 원본이고 온톨로지는 ops-board가 내보낸 시간별 값에 그 기준을 적용해 계산한다(`collector-endpoint.md`)
- 이미 이슈 제안이 있는 엔드포인트를 빼서 같은 후보를 두 번 올리지 않는다

### 영향 범위 추적

알림 하나에서 시작해 원인 후보와 번진 곳을 함께 본다.

```text
start Alert[id=$alert] -alert_on-> Endpoint as E
upstream:   E -endpoint_of-> Service <-deploy_of- Deploy[started_at in (fired_at-6h, fired_at)]
              -deploy_includes-> Commit <-pr_contains- PullRequest
downstream: E <-calls*1..4- Endpoint -endpoint_of-> Service -service_in_repo-> Repo -repo_owned_by-> Team
```

- `calls` 역방향 4단계까지는 Postgres 재귀 질의로 충분하다(architecture.md 「저장소」). 단계 상한은 API가 강제한다
- 결과에 각 Service의 담당 Team과 온콜 정보를 붙여 알릴 대상을 정한다

### 업무 보드

```text
for Person in Team[slug=$team] <-member_of-:
  Issue[assignee=Person, status_category=in_progress]
  PullRequest[author=Person, state=open] with CheckRun latest conclusion
  BotRun[on_behalf_of=Person, started_at>=1d]
  Proposal[requested_by=Person or approver=Person, status=pending]
```

- 보드의 「했다」 행은 위 객체에서 나온 사실만 쓴다. 모델은 이 결과를 글로 옮기기만 하고 문장마다 근거 객체 ID를 단다(work-bot 현황판 이슈와 같은 규칙)

## software-factory 저널과의 관계

- 지금 `ontology` 저장소의 `task`, `run`, `step`, `context`, `check`는 software-factory 저널 표를 그대로 읽는다
- 새 정의에서는 `run`을 `BotRun(bot=software-factory)`으로, `task`를 `Issue`로 옮기고 `step`은 BotRun의 자식 span으로 둔다. 대응은 bot-record `docs/sf-journal-mapping.md`의 변환을 그대로 쓴다
- 기존 CLI 질의(`list run outcome=escalated` 등)는 새 질의 API 위에서 같은 결과를 내야 한다. 회귀 테스트로 둔다(질의 회귀 테스트 이슈)
