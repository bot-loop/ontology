# 정기 재대조

- 이슈: #21. 앞 계약: `collector.md`(쓰기 규칙), `architecture.md` 「객체 동기화」
- 코드: `collect/reconcile`, `cmd/collector/reconcile.go`
- 놓친 웹훅과 출처에서 지워진 객체를 주기마다 찾아 고치고, 고친 객체 수를 `ontology_reconcile_drift_total`로 셈

```sh
go run ./cmd/collector reconcile   # 예약을 만들고 계속 실행
```

- 이벤트 수집기와 다른 프로세스로 띄움. `IpBlock`의 재대조가 이벤트 수집기에 주지 않는 `ontology_api`의 접속을 씀
- 여러 대를 띄워도 재대조 하나는 한 곳에서만 돎

## 재대조의 목록

| 출처(`source`) | 유형 | 주기 | 하는 일 |
|---|---|---|---|
| `github` | `Repo`, `Commit` | 6시간 | 아래 「GitHub」 |
| `github` | `PullRequest`, `CheckRun` | 1시간 | 아래 「GitHub」 |
| `issue` | `Issue` | 1시간 | `collect-issue.md` 「재대조」 |
| `alert` | `Alert` | 15분 | `collect-ops.md` 「재대조」 |
| `incident`, `deploy` | `Incident`, `Deploy` | 1시간 | 같음 |
| `gateway:<이름>` | `IpBlock` | 15분 | `collect-ops.md` 「게이트웨이의 차단 목록」 |

- 주기는 정의의 `freshness.reconcile`과 같음. 다르면 `TestIntervals_MatchDefinitions`가 실패함
- GitHub과 이슈의 설정은 필수. 나머지는 설정한 출처만 돎
- `Person`, `Team`, `Unit`, `Endpoint`는 이벤트가 없어 넣지 않음. `collector idp`와 `collector endpoint`가 매번 전체를 읽음

## GitHub

1. 유형의 목록(`collect-github.md` 「재대조」)을 끝까지 읽음. `Commit`은 최근 7일
2. 목록의 객체를 하나씩 다시 읽어 씀
3. 저장돼 있는데 목록에 없는 객체를 하나씩 다시 읽음

| 유형 | 3에서 다시 읽는 객체 |
|---|---|
| `Repo` | 지워지지 않은 것 전부 |
| `PullRequest` | 열린 것 |
| `CheckRun` | 끝나지 않은 것 |
| `PullRequest`, `Commit`, `CheckRun` | 저장소와 표지가 다른 것, 저장소가 지워진 것, 저장소가 돌아왔는데 지워진 채인 것 |

- 1이 실패하면 2와 3을 하지 않음. 일부만 읽은 목록으로는 없는 객체를 가릴 수 없음
- 목록에 없다는 것만으로 지우지 않음. 하나씩 다시 읽어 GitHub이 없다고 답한 객체에만 `deleted_at`을 적음
- 비공개로 바뀐 저장소의 표지는 접근 목록 동기화(`markings.md`)도 붙임. 공개로 바뀐 저장소의 표지를 떼는 것은 재대조뿐
- 표의 마지막 줄은 닫힌 PR과 옛 커밋까지 봄. 한 번에 1,000개까지 읽고 나머지는 `left`로 남겨 다음 주기에 이어 감. 이벤트 수집과 같은 API 한도를 나눠 쓰기 때문
- 저장소가 돌아왔는데 다시 읽어도 없는 객체는 저장소가 다음에 바뀔 때까지 또 읽지 않음

## 예약

| 항목 | 값 |
|---|---|
| 예약의 ID | `reconcile-<source>-<유형>`. 예: `reconcile-github-PullRequest` |
| 첫 실행 | 예약을 처음 만들 때 바로 한 번 |
| 겹침 | 앞 실행이 끝나지 않았으면 건너뜀 |
| Temporal이 멈췄던 동안의 실행 | 한 주기 안의 것만 뒤늦게 시작 |
| 재시도 | 1, 2, 4, 8분 뒤. 그래도 실패하면 다음 주기에 맡김 |
| 한 번의 기한 | 12시간. 워커가 1분 동안 소식이 없으면 다른 워커가 처음부터 다시 함 |

- 다시 배포하면 주기와 실행할 것이 코드와 다를 때만 맞춤(`collect/schedule`). 같은 값으로 고쳐도 Temporal은 고친 시각보다 앞선 실행을 따라잡지 않아, 놓친 실행이 사라짐
- 사람이 멈춘 예약은 멈춘 채로 두고 메모도 남김. 맞추는 사이에 멈춰도 같음. 읽은 뒤에 바뀐 예약은 덮어쓰지 않고 다시 읽음
- 1분 안에 맞추지 못하면 프로세스가 오류로 끝남
- 예약을 만든 뒤 코드의 주기를 바꿔도 「한 주기 안의 것만」의 주기는 처음 만들 때의 값으로 남음
- 지금 바로 맞추려면 `temporal schedule trigger --schedule-id <ID>`
- 출처의 설정을 뺐으면 `temporal schedule delete --schedule-id <ID>`. 남겨 두면 주기마다 `이 프로세스의 설정에 없는 재대조` 오류가 남음

## 실패

| 상황 | 동작 |
|---|---|
| 목록을 끝까지 읽지 못함 | 아무것도 지우지 않고 재시도 |
| 속도 제한 | 출처가 정한 시간을 기다려 이어 감 |
| GitHub 객체 하나를 읽거나 쓰지 못함 | `failed`에 세고 넘어감. 다음 주기에 다시 읽음 |
| GitHub 객체 10개를 연달아 못 함 | 출처나 DB의 장애로 보고 멈춘 뒤 재시도 |
| DB가 값을 거부함 | `invalid`에 세고 넘어감 |

- 이슈와 운영 출처의 실패는 각 문서의 규칙을 따름
- 실행마다 `재대조`(끝남)나 `재대조를 끝내지 못함` 로그 한 줄에 `source`, `type`, `listed`, `drift`, `invalid`, `failed`, `left`를 남김. 운영 출처는 `listed`를 세지 않아 0임

## 지표

| 이름 | 종류 | 속성 |
|---|---|---|
| `ontology_reconcile_drift_total` | 카운터 | `source`, `type` |

- 지운 객체와, 실패한 실행이 실패하기 전에 고친 객체도 셈
- 예약을 만들 때 0을 먼저 보냄. 첫 drift가 증가로 잡힘
- 놓친 이벤트가 없어도 느는 때

| 때 | 이유 |
|---|---|
| 처음 실행 | 저장된 것이 없어 모두 새로 씀 |
| 출처가 바뀐 직후 | 이벤트보다 재대조가 먼저 읽음 |
| `Person`에 계정이 생김, 공개 범위가 바뀜 | 이벤트가 오지 않는 변경 |
| `ontology resync`를 실행함 | 잘못 쓴 값을 고침(`resync.md`) |

- 재대조가 돌지 않아도 drift는 0임. 도는지는 `재대조` 로그나 Temporal의 예약에서 봄
- 한 번 실행하는 `reconcile-issue`와 `reconcile-ops`는 지표를 보내지 않고 로그만 남김

## 설정

| 환경 변수 | 값 |
|---|---|
| `ONTOLOGY_DATABASE_URL`, `TEMPORAL_*`, `GITHUB_APP_*` | `collector.md` 「설정」과 같음. `INBOX_DATABASE_URL`은 쓰지 않음 |
| `ISSUE_*` | `collect-issue.md` 「설정」 |
| `ALERTMANAGER_*`, `INCIDENT_FILE`, `DEPLOY_FILE`, `GATEWAY_BLOCKLISTS`, `ONTOLOGY_API_DATABASE_URL` | `collect-ops.md` 「설정」 |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | 지표를 받을 OTLP/HTTP 주소. 비면 경고 로그를 남기고 지표를 보내지 않음. `OTEL_EXPORTER_OTLP_*`의 나머지는 [OTel 명세](https://opentelemetry.io/docs/specs/otel/protocol/exporter/)와 같음 |
| `OTEL_SERVICE_NAME` | 비면 `ontology-reconcile` |

- 지표는 1분마다, 멈출 때 한 번 더 보냄

## 확인

| 안전장치 | 테스트 |
|---|---|
| 놓친 웹훅을 고치고 그 수를 지표로 냄 | `놓친_웹훅`(가짜 GitHub, 실제 수집기와 Temporal 서버) |
| 일부만 읽은 목록으로 지우지 않음 | `일부만_읽은_목록` |
| 목록에 없다는 것만으로 지우지 않음 | `목록에_없는_객체` |
| 닫힌 PR과 옛 커밋의 표지 | `저장소의_표지` |
| 사라졌다 돌아온 저장소 | `저장소와_함께_지우기` |
| API 한도 | `다시_읽는_상한`, `속도_제한` |
| 출처 장애 | `객체의_실패` |
| 사람이 멈춘 예약 | `예약` |
| 설정한 출처마다 재대조가 생김 | `TestReconcileJobs` |

한글 이름만 적은 것은 `collect/reconcile/postgres_test.go`의 `TestPostgres` 아래에 있음

## 알려진 한계

- 한 주기 안에 열렸다 닫힌 PR의 웹훅을 모두 놓치면 그 PR은 생기지 않음. 정의가 `PullRequest`의 재대조를 열린 것으로 정함
- 7일 넘게 놓친 커밋은 들어오지 않음. 지난 구간의 재처리는 `resync.md`
- 지운 지 90일이 지나 정리된 객체(`object-store.md` 「월 파티션과 보관 기간」)는 저장소가 돌아와도 되살리지 못함. 목록에 나오는 것만 새로 씀
- 부르는 수는 대략 다시 읽는 객체의 수와 같음. 열린 PR 500개에 체크가 10개씩이면 `CheckRun`만 1시간에 GraphQL 5,000번이라, 한 시간 5,000점인 설치의 기본 한도를 이벤트 수집과 나눠 쓰기에 모자람

## 남은 것

| 항목 | 맡는 곳 |
|---|---|
| Collector가 지표를 받는 파이프라인과 이 프로세스의 배포. 지금 Collector는 trace만 받음 | bot-deploy |
| drift 급증 경보, 재대조가 멈춘 것을 알리는 경보 | #37 |
| 빠진 `BotRun`을 Langfuse에서 찾는 재대조 | 없음. 이 문서의 표에 줄을 더하면 됨 |
