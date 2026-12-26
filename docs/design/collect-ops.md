# 알림·장애·배포 수집기와 재대조

- 이슈: #20. 공통 규칙은 `collector.md`, 신선도 목표는 `architecture.md` 「신선도 목표」
- 코드: `collect/ops`, `cmd/collector/ops.go`

| 유형 | 수집기 | 지금 있는 어댑터 |
|---|---|---|
| `Alert` | `alert` | `Alertmanager`: Prometheus Alertmanager API v2 |
| `Incident` | `incident` | `File[Incident]`: JSON 파일을 읽는 로컬용 가짜 출처 |
| `Deploy` | `deploy` | `File[Deploy]`: 위와 같음 |
| `IpBlock` | 없음. 액션이 쓰고 재대조가 표시함 | `Blocklist`: bot-guard의 차단 목록 파일 |

- 장애 도구와 배포 도구는 정해지지 않음. 정해지면 `ops.Tool`의 메서드 셋(`Changed`, `Get`, `List`)을 구현해 `cmd/collector/ops.go`에서 `File` 자리에 넣음
- 어댑터는 `ops.Incident`나 `ops.Deploy`를 채우고 `Snapshot()`을 돌려줌. 속성과 링크를 빠뜨리지 않았는지는 `TestSnapshot_MatchesDefinitions`가 정의와 대조함

## 이벤트

| inbox의 `source` | 본문 | 객체 ID |
|---|---|---|
| `alertmanager` | Alertmanager 웹훅(`version` 4) 그대로 | `alert:<지문>/<울린 시각, 유닉스 밀리초>` |
| `incident` | `{"id": "<장애 ID>"}` | `incident:<장애 ID>` |
| `deploy` | `{"id": "<배포 ID>"}` | `deploy:<배포 ID>` |

- bot-runtime의 `event.v1`은 아직 `slack`, `github`, `jira`만 받음. 관문에 위 출처가 생기기 전에는 아래 재대조만 객체를 채움
- 울린 시각을 밀리초로 자르는 이유: 웹훅은 나노초, 조회 API는 밀리초까지 줌. 그대로 비교하면 같은 알림이 다른 객체가 됨

## 알림

- Alertmanager는 해소된 알림을 조회 목록에서 뺌. 목록에 없는 알림은 지워진 것으로 보지 않고 `resolved_at`을 적음
- `resolved_at`은 사라진 것을 처음 본 시각. 실제 해소보다 이벤트 반영 지연만큼, 웹훅을 놓쳤으면 재대조 주기만큼 늦음
- Alertmanager를 다시 띄우면 Prometheus가 다시 보낼 때까지 목록이 빔. 그 사이 해소로 적힌 알림은 돌아온 뒤의 재대조에서 다시 울리는 알림이 됨
- 울리는 동안 한 번도 읽지 못한 알림은 만들지 않고 삭제 표시 행만 남김(`collector.md` 「쓰기 규칙」). 규칙과 심각도를 출처에서 읽을 수 없음
- `source_version`은 늘 울린 시각. `updatedAt`은 Prometheus가 다시 보낼 때마다 바뀌어, 쓰면 재대조마다 이력이 쌓임
- 라벨에서 읽는 값: `alertname`은 `rule`, `severity`는 `severity`, `service`는 `alert_on`의 `service:<이름>`. `method`와 `route`가 함께 있으면 `alert_on`은 `endpoint:<서비스>/<메서드> <라우트>`
- `reactions`와 `noise_votes`는 Alertmanager에 없는 값이라 비워 둠
- `security` 표지는 `ALERTMANAGER_SECURITY_MATCHER`에 맞는 알림에 붙음. 매처가 비어 있으면 수집기가 시작하지 않음

## 재대조

```sh
go run ./cmd/collector reconcile-ops
```

- 설정된 출처를 한 번씩 맞추고 끝남. 주기 실행과 `ontology_reconcile_drift_total`은 `collector reconcile`이 맡음(`reconcile.md`)
- 겹쳐 실행해도 결과가 같음. 쓰기 규칙이 수집기와 같고 차단은 행을 잠그고 비교함
- 출처마다 `{"msg":"재대조","source":...,"drift":<고친 객체 수>,"complete":<끝까지 했는지>}` 한 줄을 표준 오류에 남김
- 종료 코드: 모두 끝나면 0, 읽지 못한 출처나 쓰지 못한 객체가 있으면 1, 모르는 인자는 2. 하나가 실패해도 나머지를 계속함

순서

1. 도구의 목록을 읽음. 실패하면 그 출처는 아무것도 바꾸지 않음
2. 목록의 객체를 씀
3. 저장돼 있는데 목록에 없는 객체를 하나씩 다시 읽음. 지우는 것은 그 응답이 「없음」일 때뿐임

- 3에서 다시 읽는 객체는 끝나지 않은 것(`resolved_at`이나 `finished_at`이 빔)과, 장애와 배포는 최근 7일 안에 바뀐 것까지

## 게이트웨이의 차단 목록

- `block_ip`가 만든 `IpBlock`을 게이트웨이의 목록과 비교해 다르면 `readback_ok`를 `false`로 적음. 다시 같아지면 `true`로 돌림
- 항목과 객체는 ID로 짝지음. 액션이 만든 객체의 ID가 `ip_block:<proposal_id>`이고(`types/ip_block.yaml`의 `description`) 목록의 항목에 `proposal_id`가 있음

| 온톨로지 | 목록 | 동작 |
|---|---|---|
| 차단 중 | 없음 | 표시(`missing`) |
| 차단 중 | 대역이 다름 | 표시(`cidr`) |
| 차단 중 | 만료가 더 늦거나 35분 넘게 이름 | 표시(`expires_at`) |
| 차단 중 | 만료가 35분 안에서 이름 | `expires_at`을 목록의 값으로 맞춤 |
| 해제했거나 만료됨 | 남아 있음 | 표시(`not_removed`) |
| 만료됨 | 없음 | `removed_at`에 대조한 시각을 적음 |
| 없음 | 있음 | 객체를 만들지 않고 `온톨로지에 없는 차단` 로그를 남김 |

- 이유는 `게이트웨이와 다른 차단` 로그의 `reason`에 있음. 지난 표시는 `obj_ip_block_history`에 남음
- 만료를 맞추는 이유: 액션은 되읽기를 마친 시각부터, 실행기는 승인 시각부터 `ttl`을 셈. 승인이 30분까지 유효해 온톨로지의 만료가 그만큼 늦을 수 있음
- 첫 대조 전에 게이트웨이에서 끝난 짧은 차단은 온톨로지의 만료가 지날 때까지 `missing`으로 표시됨
- 목록을 읽기 시작한 뒤에 바뀐 `IpBlock`은 다음 대조로 미룸. 방금 넣은 차단을 옛 목록으로 판정하지 않음
- 목록 파일에 있는지만 봄. 게이트웨이가 그 파일을 적용했는지는 게이트웨이의 상태를 읽는 `ops.Gateway` 구현이 있어야 알 수 있음
- `IpBlock`은 쓰는 쪽이 `action`이라 `ontology_api`로 접속함. 이 접속은 `reconcile-ops`와 `reconcile`만 쓰고 이벤트 수집기에는 주지 않음
- 대조하는 트랜잭션의 주체를 `svc:reconcile-ops`로 정해 `security` 표지가 붙은 `IpBlock`을 읽음. 주체가 없으면 행 보안이 모두 가림(`authz.md`)

## 설정

값이 있는 출처만 켜짐. 켰던 수집기를 끌 때는 `collector.md` 「종료가 필요한 때」의 절차를 따름.

| 환경 변수 | 값 |
|---|---|
| `ALERTMANAGER_URL` | `/api/v2` 앞까지의 주소 |
| `ALERTMANAGER_TOKEN_FILE` | Bearer 토큰 파일. 비면 인증 없이 부름. 토큰은 `https`나 loopback 주소로만 보냄 |
| `ALERTMANAGER_SECURITY_MATCHER` | `security` 표지를 붙일 알림의 `<라벨>=<값>`. 필수 |
| `INCIDENT_FILE`, `DEPLOY_FILE` | 가짜 출처의 JSON 배열 파일. 필드는 `ops.Incident`, `ops.Deploy`의 json 이름. `markings`가 없는 객체는 거부됨 |
| `GATEWAY_BLOCKLISTS` | `<게이트웨이 이름>=<파일>`을 쉼표로 이음. `reconcile-ops`와 `reconcile`만 읽음 |
| `ONTOLOGY_API_DATABASE_URL` | `ontology_api`로 접속하는 주소. `GATEWAY_BLOCKLISTS`가 있을 때만 |

`ONTOLOGY_DATABASE_URL`과 나머지는 `collector.md`와 같음.

## 반영 지연

2026-12-24 개발 장비(Apple Silicon)에서 `TestPostgres/반영_지연`을 한 번 실행한 값. inbox에 넣은 시각부터 객체가 저장된 시각까지.

| 유형 | 건수 | p50 | p95 | 최대 |
|---|---|---|---|---|
| `Alert` | 200 | 604ms | 1.118s | 1.214s |
| `Incident` | 200 | 595ms | 1.086s | 1.167s |
| `Deploy` | 200 | 599ms | 1.090s | 1.193s |

- 조건: 이벤트를 100ms마다 유형별 하나씩 넣음. 출처는 응답에 100ms가 걸리는 가짜 도구. Postgres 18.7, Temporal 개발 서버 1.33.0, 수집기 프로세스 하나, race 검사 켬
- 관문이 이벤트를 받기까지의 시간과 실제 도구의 응답 시간은 들어 있지 않음. 운영의 p95는 #37의 지표가 생긴 뒤에 잼

## 확인

| 안전장치 | 테스트 |
|---|---|
| 게이트웨이와 다르면 표시 | `TestJudge`, `게이트웨이` |
| 읽지 못한 차단 목록으로 표시하지 않음 | `TestBlocklist`, `게이트웨이` |
| 승인 유효 시간이 만료 허용 차이보다 짧음 | `TestLateBy_CoversApprovalValidity` |
| 읽지 못한 알림 목록을 해소로 보지 않음 | `TestAlertmanager_FailureIsNotEmpty` |
| 해소를 삭제로 적지 않고 해소 시각을 유지 | `알림_해소` |
| 일부만 온 목록으로 지우지 않음 | `재대조` |

한글 이름만 적은 것은 `collect/ops/postgres_test.go`의 `TestPostgres` 아래에 있음. `testdata/`의 Alertmanager 응답은 0.35.1에서 받아 주소만 바꿈.

## 남은 것

| 항목 | 자리 |
|---|---|
| `Mute`와 Alertmanager의 음소거 대조 | 정의에 표시할 속성이 없음. `IpBlock.readback_ok` 같은 속성을 먼저 더해야 함 |
| 관문의 알림·장애·배포 웹훅 수신 | bot-runtime |
| 장애 도구와 배포 도구의 어댑터 | 도구가 정해진 뒤 |
| `block_for`의 근거가 된 알림의 `security` 표지 | #23 |
