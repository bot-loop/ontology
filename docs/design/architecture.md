# 온톨로지 계층 구조

bot-loop 봇들이 업무 대상을 같은 객체와 링크로 읽고, 바꾸는 일은 액션 유형으로만 제안하게 하는 계층이다. 회사에서 운영하는 구성이고, 사내 서버에서 직접 운영한다. 개인 맥 로컬도 같은 이미지와 설정 키로 띄운다(bot-deploy ADR-0006).

## 정한 것

| 항목 | 정한 것 |
|---|---|
| 위치 | `ontology` 저장소를 온톨로지 서비스로 키운다. 정의, 질의 API, 제안 API, 수집기, 색인기를 둔다 |
| 기록 저장소 | Postgres 사내 자체 운영(bot-deploy ADR-0004: 형태 A 쿠버네티스 CloudNativePG 3인스턴스 동기 복제, B 사내 공용 PG, C Compose). WAL 연속 보관과 시점 복구 35일 |
| 검색 | OpenSearch(한국어 형태소 분석기). Postgres에서 다시 만들 수 있는 파생 색인 |
| 객체 저장 모양 | 객체 유형마다 타입 있는 표. 정의에서 마이그레이션 SQL을 만들고 사람이 리뷰해 적용 |
| 수집 | 웹훅은 bot-runtime 관문 inbox를 읽고, 출처마다 정기 전체 재대조. 재처리는 inbox 보관 기간 안에서 |
| 쓰기 | 출처 속성은 수집기만, 온톨로지 고유 속성은 액션 유형만 쓴다. 한 속성에 쓰는 쪽은 하나 |
| 변경 실행 | 봇은 제안만. 승인은 bot-approval, 실행은 bot-guard(게시 전용 액션은 게시기) |
| 권한 | 사람·팀·봇 주체, 역할, 객체 표지(marking). 판단 지점은 온톨로지 API 한 곳, Postgres 행 보안은 이중 방어 |
| 언어 | Go(ADR-0001). 계약은 OpenAPI, JSON Schema로 고정 |

## 위치: 세 대안

| 기준 | `ontology` 저장소 확장(추천) | bot-runtime 안 | 새 저장소 |
|---|---|---|---|
| 하는 일의 결 | 데이터 계층. 정의·질의·수집 | 런타임은 이벤트 실행 계층. 섞이면 스키마 마이그레이션이 런타임 배포를 부름 | 데이터 계층 |
| 가용성 요구 | 읽기 API는 봇이 멈춰도 사람 화면이 씀 | 런타임 장애가 온톨로지 읽기까지 멈춤 | 같음 |
| 기존 자산 | `schema.yaml` 객체·링크·액션 정의, 질의 문법, 저장된 질의, 열린 이슈 0건 | 없음 | 없음. 기존 저장소는 따로 남음 |
| 이름 | 하는 일과 같음 | 다름 | 새로 지어야 함 |
| 비용 | 기존 CLI(SQLite 저널 직접 읽기)와 서비스가 한 저장소에 공존 | 런타임 바이너리가 커짐 | 저장소 하나 늘고 기존 것과 겹침 |

- 기존 CLI는 두 모드로 둔다. `-d <저널>`은 software-factory 단독 사용자를 위한 지금 기능 그대로, `-api <주소>`는 서비스 질의 API 클라이언트
- 액션 유형 정의는 `ontology` 저장소 `actions/`에 두고, bot-approval과 bot-guard는 정의 파일의 버전 해시를 자기 설정에 고정해 읽는다. 정의를 바꾸려면 `ontology` PR과 `bot-guard` 허용 목록 PR이 모두 병합돼야 실행된다. 변경 토큰을 쥔 쪽이 따로 동의하게 하려는 구조다

## 구성 요소

```text
GitHub·Jira·Slack·알림 관리자 ──웹훅──▶ bot-runtime 관문 ─▶ inbox(Postgres, event.v1)
                                                         │ 소비자 커서(ontology)
IdP·디렉터리, 카탈로그 파일 ──정기 읽기──┐                ▼
OTel Collector(bot.run span) ──OTLP──▶ 수집기(Temporal 워크플로) ──▶ 객체 저장소(Postgres)
ops-board 집계(DDSketch 시간 창) ──────┘                                │ 트랜잭션 아웃박스
                                                                        ▼
                                                              색인기 ─▶ OpenSearch
                                                                        │
사람 화면, 봇 워커, bot-guard 도구 프록시 ──▶ 온톨로지 API(질의, 제안, 권한) ◀┘
                                              │ Proposal
                                              ▼
                                        bot-approval ─▶ bot-guard 실행기 ─▶ 바깥 시스템
                                              │                   │ readback 결과
                                              └──── Approval·Execution 객체, bot-record span
```

| 프로세스 | 상태 | 갖는 자격 증명 | 복제 |
|---|---|---|---|
| 온톨로지 API | 없음 | DB `ontology_api` 역할, OpenSearch 읽기 | 3개 이상, 영역 2곳 이상 |
| 수집기 | Temporal에 | 출처별 읽기 전용 자격(GitHub App 읽기 권한 설치, Jira 읽기 계정), DB 출처별 쓰기 역할 | 워커 2개 이상 |
| 색인기 | 아웃박스 커서 | DB 아웃박스 읽기, OpenSearch 쓰기 | 2개(선점 잠금) |
| 파생 속성 작업 | Temporal 예약 | DB 파생 표 쓰기 | 워커 공유 |
| 마이그레이션 Job | 없음 | DB `ontology_migrator`(DDL) | 배포마다 1회 |

- 수집기는 읽기 전용 자격만 갖는다. GitHub App도 bot-guard의 변경용 설치와 따로 만든다
- 모델을 부르는 프로세스는 이 표에 없다. 온톨로지 서비스는 모델을 부르지 않는다
- Temporal은 bot-runtime과 같은 사내 자체 운영 Temporal(bot-deploy ADR-0005)의 `ontology` 네임스페이스를 쓴다

## 저장소

### Postgres를 고른 이유

| 기준 | Postgres | 그래프 DB(Neo4j 등) | 문서 DB |
|---|---|---|---|
| 영향 범위 질의(링크 4단계) | 재귀 CTE로 됨. 단계 상한을 API가 강제 | 가장 자연스러움 | 애플리케이션에서 조립 |
| 액션 기록 무결성(트랜잭션, 제약, 추가 전용 권한) | 강함 | 보통 | 약함 |
| 열 단위 권한(속성 쓰는 쪽 하나를 DB가 강제) | `GRANT ... (column)` | 없음 | 없음 |
| 행 보안 | RLS | 제품별 | 제품별 |
| 운영 도구(백업, 시점 복구, 쿠버네티스 운영자) | 가장 많음 | 적음 | 보통 |
| bot-runtime과 운영 공유 | inbox·Temporal이 이미 Postgres | 운영 대상 하나 더 | 하나 더 |

- 한국어 전문 검색과 유사 검색은 Postgres만으로 약하다(기본 사전에 한국어 형태소 분석이 없음). 그래서 검색은 OpenSearch로 두고 Postgres를 원본으로 한다. OpenSearch가 멈추면 API는 정확 일치 질의만 Postgres로 돌리고 검색 결과에 「검색 색인 사용 불가」를 표시한다
- 클러스터는 bot-runtime(inbox, Temporal 기록 저장소)과 나눈다. Temporal 기록 부하가 온톨로지 질의 지연에 번지지 않게 하고, 장애 범위를 가르기 위해서다
- 운영 형태(쿠버네티스 CloudNativePG, 사내 공용 PG, Compose)와 고가용성·백업·연결 풀·모니터링·보안·용량·런북은 bot-deploy `docs/design/postgres.md`가 원본이다. 이 문서는 온톨로지에 걸린 요구만 적는다

### 표 모양

- 객체 유형마다 표 하나: `obj_pull_request(id text primary key, ... 타입 있는 열, source_version, observed_at, deleted_at, markings text[])`
- 링크 유형마다 표 하나: `link_pr_fixes(from_id, to_id, props jsonb, source_version, observed_at)`, 양 끝 인덱스
- 이력 표: 객체·링크 표마다 `_history`(유효 시작·끝 시각). 트리거로 추가만 한다. 제안이 만들어진 시각의 객체 상태를 다시 볼 수 있다. 모양과 질의는 `docs/design/object-store.md`에 있다
- 액션 기록: `obj_proposal`, `obj_approval`, `obj_execution`, `obj_outcome`, `proposal_event`. 상태 바뀜은 `proposal_event` 행 추가로만 한다. API 역할에는 이 표들의 `UPDATE`, `DELETE` 권한을 주지 않는다. 기록마다 `action_log`에 앞 행의 해시를 넣은 행이 하나 생기고 복구 연습 때 연쇄를 확인한다. 형식은 `docs/design/object-store.md` 「액션 기록의 연쇄」에 있다
- 큰 표(BotRun, Commit, `_history`)는 월 단위 파티션. 나누는 기준과 정리 작업은 `docs/design/object-store.md` 「월 파티션과 보관 기간」에 있다
- 아웃박스: 객체 변경과 같은 트랜잭션에 `outbox` 행을 넣고 색인기가 읽는다

### DB 역할

| 역할 | 권한 |
|---|---|
| `ontology_api` | 객체·링크 표를 RLS가 거른 만큼 읽기(가림 열은 뺌), 이력과 가림 열은 함수로 읽기, 쓰는 쪽이 `action`인 열과 링크 쓰기, 액션 기록 표(`obj_proposal`, `obj_approval`, `obj_execution`, `obj_outcome`, `proposal_event`) `INSERT`만. `obj_proposal.status`와 연쇄 표(`action_log`, `action_log_head`, `action_ref`)는 DB의 트리거만 쓴다 |
| `ontology_sync_<출처>` | 그 출처가 쓰는 표와 열에만 `INSERT`, `UPDATE`(열 단위 `GRANT`). 링크는 `DELETE`까지 |
| `ontology_derive` | 파생 속성 열만. 보관 기간이 지난 것을 지우는 정리 함수의 `EXECUTE` |
| `ontology_migrator` | DDL. 배포 Job만 사용. 실제 역할은 DB 소유자 `ontology`(bot-deploy `docs/design/roles.md`) |
| `ontology_analyst` | 읽기 복제본에서 표지가 없는 객체와 그 링크만 읽기. 가림 열과 이력은 못 읽음. 로그인 하나를 여럿이 써서 사람마다의 표지를 적용할 수 없음 |
| 비상 관리자 | 시간 제한 승인 뒤 발급, 세션 기록 |

### 마이그레이션

- 정의(`ontology.v1`) 변경 PR에서 검사기가 이전 정의와 비교해 마이그레이션 SQL 초안을 만들고, 그 SQL 파일을 같은 PR에 넣는다. 사람이 SQL까지 리뷰한다
  - 명령과 규칙은 `docs/design/migration-gen.md`에 있다
- 확장 후 축소(expand, migrate, contract) 순서만 허용한다. 열 삭제·이름 바꾸기는 두 번의 배포로 나누고, 한 판 전 API가 새 스키마에서 돌아가야 한다(CI가 이전 판 API 테스트를 새 스키마에 돌림)
- 마이그레이션은 배포 전 Job이 `ontology_migrator` 역할로 적용한다. 잠금 시간 상한(`lock_timeout`)을 걸고 넘으면 실패로 끝낸다
- 객체 유형 삭제는 표를 바로 지우지 않고 읽기 전용으로 바꾼 뒤 보관 기간이 지나면 지운다

### 백업과 복구

| 대상 | 방식 | 보관 |
|---|---|---|
| Postgres 전체 | 형태별 백업 도구(CloudNativePG는 Barman Cloud Plugin, Compose는 pgBackRest)로 원격지 S3 호환 저장소에 기본 백업과 WAL | 시점 복구 35일 |
| 액션 기록의 연쇄(`action_log`) | 매일 논리 덤프, Object Lock(compliance 모드) 저장소. `docs/design/worm-export.md` | 5년 |
| 액션 기록의 본문 | 매일 지울 수 있는 다른 버킷에 백업. 지운 기록은 백업에서도 지움 | DB와 같음 |
| OpenSearch | 백업하지 않음. Postgres에서 다시 색인 | 해당 없음 |
| inbox 원본 이벤트(bot-runtime) | bot-runtime 보관 정책 | 30일(재처리 창) |

- 복구 리허설: 매주 자동으로 최신 백업을 별도 인스턴스에 시점 복구하고 표별 행 수, 액션 기록 해시 연쇄, 정의 버전을 확인한다(bot-deploy 공통 복구 리허설 이슈). 실패는 티켓 경보
- 분기마다 사람이 참여하는 데이터센터 장애 리허설을 한다

### 보관 기간과 개인정보

| 데이터 | 보관 | 이유 |
|---|---|---|
| 액션 기록(Proposal, Approval, Execution, Outcome) | DB 13개월, WORM 5년 | 변경 실행의 감사 근거. 회사 감사 정책과 대조는 `사람` 이슈 |
| 객체 이력 `_history` | 13개월 | 1년 전 같은 때와 비교 |
| 지워진 객체(`deleted_at`) | 90일 뒤 이력만 남김 | 출처에서 지워진 것을 오래 노출하지 않음 |
| BotRun, Commit | 처음 저장한 달부터 13개월 | bot-record 재채점 창. Commit은 행이 많아 같은 기간으로 둠(#12) |

- `Person`에는 연락에 필요한 도구별 ID와 표시 이름만 둔다
- 퇴사나 삭제 요청: `Person`의 표시 이름과 도구 ID를 지우고 `person:<id>` 키만 남긴다(가명 처리). 액션 기록의 승인자 칸은 키로 남아 감사 연결이 유지된다(`docs/design/collector-idp.md`). 이 처리의 법적 근거와 기간은 회사 개인정보 담당과 확정한다
- 메시지 본문, 이슈 본문, PR 본문은 객체에 저장하지 않는다. 필요하면 출처 링크와 해시만 둔다. 예외는 액션 첨부(이슈 본문 등)로, 액션 기록과 같은 보관 기간을 따른다
- `data:customer` 표지가 붙은 객체는 외부 모델로 가는 응답에서 빠진다. 봇 정의의 `data_scope`와 같은 규칙
- 저장 암호화는 저장소 계층 키 관리, 전송은 TLS, 비밀값은 비밀값 관리자에서 주입

## 객체 동기화

### 경로 둘

1. 이벤트 경로: 관문 inbox의 이벤트를 `ontology` 소비자 커서로 읽는다. 이벤트 본문으로 바로 쓰지 않고 출처 API로 그 객체를 다시 읽어 쓴다(웹훅 본문이 부분적이거나 순서가 뒤바뀔 수 있음)
2. 재대조 경로: 출처마다 정기적으로 전체(또는 갱신 시각 기준 창)를 읽어 객체 저장소와 비교한다. 놓친 이벤트와 지워진 객체를 여기서 잡는다

- 봇의 실행은 OTel Collector가 보낸 span을 수집기가 바로 받아 쓴다. 응답을 쓰기 뒤에 하고 실패하면 Collector의 디스크 큐가 다시 보내므로 Temporal을 거치지 않는다(`docs/design/collect-botrun.md`)
- 쓰기는 `source_version`이 저장된 값보다 클 때 한다. 같으면 출처를 나중에 읽은 쪽만 쓴다. 오래된 응답이 새 값을 덮지 않는다(`docs/design/collector.md`)
- 쓰기는 객체 ID 기준으로 멱등이다. 같은 이벤트를 두 번 처리해도 결과가 같다
- 재대조에서 발견한 차이 수를 `drift`로 센다. 이벤트 경로가 건강하면 0에 가까워야 한다
- 액션 실행 결과는 실행기의 readback 값을 Execution에 남기고, 바깥 시스템의 객체(이슈)는 수집기가 출처에서 다시 읽어 반영한다. 실행은 성공했는데 온톨로지 반영이 늦는 구간은 Execution의 `external_ref`로 이어 본다
- `IpBlock`은 수집기가 아니라 액션이 쓴다. `block_ip`가 readback 성공 뒤 만들고 `readback_ok`까지 쓰며, 해제와 만료 청소 결과(`removed_at`)도 같다. 쓰는 쪽은 `action` 하나. 게이트웨이의 차단 목록과 비교하는 재대조도 `ontology_api` 역할로 쓴다(`docs/design/collect-ops.md`)

### 장애와 재처리

| 상황 | 동작 |
|---|---|
| 출처 API 실패·속도 제한 | Temporal 활동 재시도(지수 대기, 출처가 준 `Retry-After` 우선). 해당 객체 유형의 신선도 지표가 늘어남 |
| 출처 장시간 중단 | 이벤트는 inbox에 쌓임(30일). 복구 뒤 커서가 따라잡고 재대조가 한 번 더 돈다 |
| 수집기 버그로 잘못 쓴 값 | 고친 판을 배포하고 `ontology resync <유형> --since <시각>`으로 inbox 재처리 + 재대조. 보관 30일 밖이면 저장된 객체 전부를 다시 읽음. 이력 표로 잘못 쓴 구간을 찾음(`docs/design/resync.md`) |
| 정의 변경으로 새 속성 추가 | 해당 유형 전체 재대조를 한 번 돌림(백필). 끝날 때까지 그 속성은 `backfilling` 상태로 API가 표시 |
| Postgres 장애 조치 중 | 수집기는 쓰기 실패를 재시도. 이벤트는 inbox에 남아 잃지 않음 |
| inbox 보관 기간을 넘긴 중단 | 이벤트 재처리 대신 해당 출처 전체 재대조. 재대조만으로 맞출 수 없는 것(지난 Slack 스레드 이벤트)은 빈 구간으로 기록 |

### 신선도 목표

| 묶음 | 객체 유형 | 이벤트 반영 p95 | 재대조 주기 |
|---|---|---|---|
| 운영 | Alert, Incident, IpBlock, Mute, Deploy | 1~2분 | 15분~1시간 |
| 코드 | Repo, PullRequest, Commit, CheckRun | 2분 | 1~6시간 |
| 일 | Issue, Thread | 2분 | 1시간 |
| 조직 | Person, Team, Unit | 1시간 | 하루 |
| 지표 | Endpoint 파생 속성 | 1시간 집계 창 끝에서 10분 | 하루 |
| 봇 | BotRun, Proposal, Approval, Execution | 1분 | 하루(bot-record 대사와 같은 창) |

- API 응답의 객체마다 `observed_at`과 `stale`(목표 초과 여부)을 넣는다. 판정 규칙은 `docs/design/query.md` 「`stale`」. 봇은 `stale` 객체를 근거로 쓸 때 답 카드의 「못 한 것」 칸에 적는다

## 질의

- 객체 집합 질의: 필터, 링크 따라가기, 집계, 정렬, 쪽 나눔(커서). 지금 CLI의 조건 문법(`outcome=escalated`, `'started_at>=7d'`)을 그대로 받는다
- 상한: 링크 따라가기 4단계, 결과 1만 객체, 질의 시간 10초. 넘으면 잘린 결과를 내지 않고 오류로 끝낸다(bot-record 대사가 잘린 수로 대사하지 않는 규칙과 같음)
- 저장된 질의: 지금 `schema.yaml`의 `queries`를 정의 파일로 옮긴다. 봇 도구는 저장된 질의 이름과 파라미터로만 부른다. 자유 질의는 사람 화면과 분석 역할에만 연다
- 요청과 응답, 상한, 오류는 `docs/design/query.md`
- 권한 거름: 결과에서 볼 수 없는 객체는 빠지고, 링크를 따라갈 때도 같다. 빠진 개수는 알려 주지 않는다

## 권한

### 주체와 역할

| 주체 | 인증 | 예 |
|---|---|---|
| 사람 | 사내 SSO(OIDC) | `person:<id>` |
| 팀 | IdP 그룹 동기화 | `team:<slug>` |
| 봇 | bot-runtime이 실행마다 발급하는 짧은 워크로드 토큰(봇 ID, 실행 trace, `on_behalf_of`) | `bot:<id>` |
| 서비스 | 워크로드 아이덴티티 | `svc:bot-approval`, `svc:bot-guard`, `svc:collector-github` |

| 역할 | 범위 | 할 수 있는 일 |
|---|---|---|
| `viewer` | 전체 | 표지가 허용하는 객체 읽기 |
| `member` | 팀 | 그 팀 소유 객체 읽기, 액션 제안 |
| 승인 역할(`security-approver`, `release-approver`, `oncall`) | 전체 또는 팀 | 해당 액션 유형 승인. 액션 정의의 `approver_roles`가 가리킴 |
| `ontology-editor` | 저장소 | 정의 PR 승인(CODEOWNERS) |
| `analyst` | 전체 | 자유 질의, 읽기 전용 DB 복제본 접속(표지 없는 객체만) |
| `admin` | 전체 | 운영. DB 직접 접속은 시간 제한 승인 뒤 세션 기록과 함께 |
| 봇 기본 | 봇 정의 | 정의의 `tools`(저장된 질의)와 `actions`(제안)만 |

- 역할 부여의 원본은 IdP 그룹이다. 온톨로지 화면에서 역할을 바꾸지 않는다
- bot-approval은 클릭 시점에 온톨로지 권한 API로 「승인자가 그 제안의 승인 역할을 지금 갖는지」를 묻는다. 권한 API가 응답하지 않으면 승인을 거부한다(fail closed)
- 읽기 권한과 액션 권한은 따로 판단한다. 객체를 볼 수 있다고 그 객체에 대한 액션을 승인할 수 있는 것은 아니고, 승인 역할은 액션 정의만 정한다

### 객체 단위 권한: 표지

- 모든 객체는 `markings` 배열을 갖는다. 읽으려면 모든 표지를 통과해야 한다(그리고 조건). 주체와 역할의 판단, RLS 정책은 `docs/design/authz.md`에 있다
- 표지 종류

| 표지 | 붙는 곳 | 통과 조건 |
|---|---|---|
| `repo:<id>` | 비공개 저장소의 Repo, PR, Commit, CheckRun, Finding, Issue | GitHub에서 그 저장소 읽기 권한(수집기가 저장소별 접근 목록을 30분마다 동기화). 24시간 넘게 동기화하지 못한 목록은 아무도 통과하지 못함. `markings.md` |
| `team:<slug>` | 팀 내부 Issue 프로젝트, 팀 Doc | 그 팀이나 하위 팀의 구성원 |
| `security` | IpBlock, 보안 Incident, 차단 근거 Alert | `security` 그룹 |
| `data:customer` | 고객 데이터가 들어간 객체 | 사람은 `customer-data` 그룹, 봇은 `data_scope: customer`이고 사내 모델만 |
| `pii` | Person의 도구 ID, 그와 같은 값인 `Commit.author_login`과 `PullRequest.author` | 연락이 필요한 기능(담당 추천 등)과 `admin` |

- 표지는 수집기가 출처 권한에서 계산해 붙인다. 출처에서 권한이 바뀌면 다음 동기화(1시간) 안에 반영된다. 권한 축소가 늦게 반영되는 위험은 「운영 요구사항」의 경보로 본다
- 속성 단위 가림: 표지를 속성에도 붙일 수 있다. 통과하지 못하면 객체는 보이고 그 속성만 빈 값으로 온다(Person의 도구 ID가 첫 사례). DB에서는 그 열의 `SELECT`를 거두고 함수 `person_accounts()`로만 읽는다. `Commit.author_login`과 `PullRequest.author`를 돌려주는 함수는 없고 작성자는 `authored`로 이어진 Person의 ID로 찾는다

### 봇이 읽을 때

- 사람 요청으로 움직이는 봇: 실효 권한 = 봇 정의가 허용한 범위 ∩ `on_behalf_of` 사람의 권한
- 메신저 방에 답을 게시할 때는 여기에 「그 방 구성원 모두가 볼 수 있음」을 더한다. 방 구성원 일부만 볼 수 있는 객체가 근거면 답을 요청자에게만 보낸다. 확인하는 API는 `authz.md` 「방 게시 확인 API」
- 요청자를 알 수 없는 실행은 예약 실행만 받는다. 사람이 시작했거나 끼어든 실행에 요청자가 없으면 거부한다. 규칙은 `docs/design/authz.md` 「봇이 읽을 때」에 있다
- 예약 실행(사람 요청 없음): 봇 정의의 소유 팀 권한으로 제한한다. 소유자를 팀으로 두어 담당자가 바뀌어도 계속 돈다
- 봇 워크로드 토큰은 실행 하나에만 유효하고 실행 시간 상한과 같이 끝난다

### LLM 에이전트의 경계

- 에이전트는 bot-guard 샌드박스 안에서 돌고 온톨로지 API를 직접 부르지 않는다. bot-guard 도구 프록시가 저장된 질의 GET만 넘긴다
- 에이전트가 낼 수 있는 것은 `ProposedAction` 하나다. 워커가 받아 온톨로지 제안 API로 보낸다. 봇 토큰의 범위는 `query`나 `propose` 중 하나이고 승인과 실행의 범위는 없다
- 객체의 글 속성(PR 제목, 이슈 제목, 문서 제목)은 신뢰할 수 없는 입력이다. 제안의 파라미터는 결정적 검증 규칙을 통과해야 하고, `risk: medium` 이상은 사람이 승인한다
- 에이전트가 근거로 쓴 객체 ID는 Proposal `evidence_refs`에 남고, 승인 카드에 그 객체의 현재 값과 `stale` 여부를 함께 보여 준다

## 운영 요구사항

### 가용성 목표

| 대상 | 목표(월) | 측정 |
|---|---|---|
| 질의 API | 99.9% | 5xx와 10초 초과를 실패로 센 요청 비율 |
| 제안 API | 99.9% | 같음 |
| 수집 신선도 | 이벤트 반영이 목표 안에 든 비율 99% | 객체 유형 묶음별 |
| 액션 경로 | 마지막 승인 뒤 실행 시작까지 p95 30초 | bot-approval 승인 시각과 Execution 시작 시각 |

- 99.9%는 한 달 약 43분의 오류 예산이다. 예산을 다 쓰면 기능 배포를 멈추고 안정화 작업만 한다

### RPO와 RTO

- DB 장애의 RPO·RTO는 운영 형태와 서버·장애 영역 수에 따라 다르다. 표는 bot-deploy ADR-0004가 원본이다
- 쿠버네티스 CloudNativePG(형태 A) 목표: 인스턴스·노드 장애 RPO 0·RTO 2분, 데이터센터 장애 RPO 5분·RTO 4시간(원격지 replica cluster가 있을 때)
- Compose 서버 1대(형태 C)는 서버 장애에 RPO가 마지막 WAL 아카이브 이후(약 1~5분), RTO가 원격 백업 복구 시간으로 늘어난다

| 장애 | RPO | RTO |
|---|---|---|
| 잘못된 쓰기·마이그레이션 | 시점 복구로 직전 시각 | 2시간 |
| OpenSearch 손실 | 해당 없음 | 2시간 안 전체 재색인 |

### 관측

- 모든 프로세스가 OTel traces·metrics·logs를 낸다. 제안·승인·실행 경로는 제안한 BotRun의 trace 아래에 붙는다(bot-approval이 이미 하는 방식)

| 지표 | 단위 |
|---|---|
| `ontology_sync_lag_seconds` | 객체 유형·출처별 이벤트 반영 지연 분포 |
| `ontology_inbox_backlog` | 소비자 커서 뒤에 남은 이벤트 수 |
| `ontology_reconcile_drift_total` | 재대조에서 고친 객체 수 |
| `ontology_api_request_duration_seconds` | 경로·상태별 |
| `ontology_authz_denied_total` | 주체 종류·표지별 |
| `ontology_proposals_total` | 액션 유형·상태별 |
| `ontology_execution_readback_failed_total` | 액션 유형별 |
| `ontology_index_lag_seconds` | 아웃박스 → OpenSearch |
| DB | 복제 지연, 연결 수, 잠금 대기, 최근 백업 나이, 복구 연습 결과 |

### 온콜 경보

| 경보 | 조건 | 등급 |
|---|---|---|
| API 오류 예산 소진 | 다중 창 번레이트(1시간 14.4배와 5분, 6시간 6배와 30분) | 호출 |
| 고위험 액션 readback 실패 | `block_ip`, `promote_deploy`에서 1건 이상 | 호출 |
| 운영 묶음 수집 지연 | Alert·Incident·Deploy·IpBlock 반영 지연 15분 초과 | 호출 |
| 그 밖 수집 지연 | 목표의 3배 초과 30분 | 티켓 |
| 재대조 drift 급증 | 하루 drift가 지난 7일 중앙값의 5배 | 티켓 |
| 권한 표지 동기화 실패 | 저장소 접근 목록을 1시간 넘게 맞추지 못한 저장소가 있음(2회 연속 실패). `collector`의 로그 `경보 access:` | 티켓(권한 축소 반영 지연 위험) |
| 색인 지연 | 10분 초과 | 티켓 |
| 액션 기록 내보내기 실패 | `action-log`의 `export`, `verify-export`, `backup`이 0이 아닌 종료 코드로 끝남 | 티켓 |

- DB 경보(주 노드 없음, 동기 대기 없음, 백업 나이, 복구 리허설 실패)는 bot-deploy 경보 규칙에 있다
- 호출 경보마다 런북을 `ontology` 저장소 `docs/runbooks/`에 둔다
- 대사: bot-record 일일 대사에 온톨로지를 넣는다. 그날 BotRun 객체 수와 bot-record trace 수, Proposal 수와 bot-approval `proposed` 사건 수가 같아야 한다

### 용량

- 첫해 추정: Commit 수십만, PullRequest 수만, BotRun 약 2천만(하루 6만 실행 가정), `_history` 수천만 행. 모두 단일 Postgres 클러스터 범위이고 큰 표는 월 파티션으로 오래된 것을 떼어 낸다
- 질의 API는 상태가 없어 수평으로 늘린다. 병목은 DB 읽기이므로 읽기 복제본에 질의를 보내고, 제안·액션 기록 쓰기만 주 노드로 보낸다. 읽기 복제본 지연은 응답의 `observed_at`에 드러난다
- 이 추정은 실제 회사 저장소 수와 봇 실행 수로 다시 잰다(측정 이슈, bot-deploy `docs/design/infra-sizing.md`)

## 개인 맥 로컬

- 같은 정의, 같은 마이그레이션, 같은 API 계약, 같은 이미지로 띄운다. 다른 것은 bot-deploy ADR-0006의 값 차이(인스턴스 수, 자원, 인증서 발급자, 비밀값 출처, IdP)뿐이다
- IdP 동기화는 로컬에서 같은 형식의 정적 그룹 파일을 쓴다. 형식은 `docs/design/collector-idp.md`에 있다
