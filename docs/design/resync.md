# 구간 재처리

- 이슈: #22. 앞 계약: `collector.md`(쓰기 규칙), `reconcile.md`(재대조), bot-runtime `docs/design/tasks/rt-dedupe.md`(이벤트의 보관)
- 코드: `cmd_resync.go`(명령), `collect/resync`(워크플로와 워커)
- 버그를 고친 수집기로 지난 객체를 다시 읽어, 출처의 버전이 그대로여도 값을 고침

```sh
TEMPORAL_ADDRESS=<주소> TEMPORAL_NAMESPACE=ontology go run . resync PullRequest --since 2026-12-20T09:00
```

- 명령은 Temporal에만 접속함. 출처와 DB의 자격은 수집기 프로세스에만 있음
- 끝날 때까지 기다렸다가 결과를 찍음. 명령을 끊어도 수집기는 계속 실행하고, 결과는 `temporal workflow show --workflow-id resync-<유형>`에서 봄
- 멈추려면 `temporal workflow cancel --workflow-id resync-<유형>`

## 실행하는 순서

1. 고친 버전을 `collector`와 `collector reconcile`에 모두 배포하고 이전 버전이 내려갈 때까지 기다림. 이전 버전이 남아 있으면 그쪽이 다시 틀린 값을 쓸 수 있음
2. 이력 표에서 잘못 쓴 구간을 찾음. 예: `SELECT min(valid_from) FROM obj_pull_request_history WHERE <틀린 값의 조건>`
3. `--since`를 그 구간보다 넉넉히 앞으로 잡아 실행함. `--since`는 관문이 이벤트를 받은 시각과 비교하고, 수집기는 밀린 이벤트를 늦게 처리했을 수 있음

`--since`의 값은 `2026-12-01`, `2026-12-01T09:00`, `2026-12-01T09:00:00+09:00`, `7d` 등. 시간대를 적지 않으면 명령을 실행한 기계의 시간대

## 동작

| `--since` | 1 | 2 | 3 |
|---|---|---|---|
| 30일 안 | 그 뒤에 받은 이벤트가 가리키는 객체를 다시 읽음 | 재대조를 한 번 실행 | 없음 |
| 30일 밖 | 없음 | 재대조를 한 번 실행 | 저장된 객체 전부를 다시 읽음 |

- 30일은 bot-runtime이 이벤트의 보관을 보장하는 기간. inbox DB의 시계로 판단함
- 1을 하는 사이 보관 기간이 지나 읽지 않은 이벤트가 지워지면 30일 밖으로 바꿔 2와 3을 함
- 재대조는 `reconcile.md`의 것과 같음. 예약과 따로 실행하고 고친 수는 `ontology_reconcile_drift_total`에도 더해짐
- 3은 지운 객체도 다시 읽음. 수집기가 잘못 지운 객체가 되살아남
- 1과 3은 시작한 뒤에 이미 읽힌 객체를 건너뜀. 이벤트가 여럿인 객체와 재대조가 읽은 객체를 다시 읽지 않아 API 한도를 아낌

### 커서

- 수집기의 `inbox_cursor`를 읽지도 옮기지도 않음. 다시 처리하는 자리는 워크플로의 상태에 있어 프로세스가 다시 떠도 이어 감
- 시작할 때 inbox에 있던 마지막 이벤트까지만 읽음. 뒤의 이벤트는 수집기가 처리함
- 자리마다 그 앞에서 읽은 이벤트가 inbox에 남아 있는지 확인함. bot-runtime이 파티션을 오래된 것부터 지우므로 그 이벤트가 남아 있으면 뒤의 것도 남아 있음

### 유형

- `Alert`, `CheckRun`, `Commit`, `Deploy`, `Incident`, `Issue`, `PullRequest`, `Repo`
- `Person`, `Team`, `Unit`, `Endpoint`는 `collector idp`와 `collector endpoint`가 매번 전체를 읽음
- `IpBlock`은 액션이, `BotRun`은 OTLP가 씀. 다시 읽을 출처가 없음

## 실패

| 상황 | 동작 |
|---|---|
| 출처나 DB의 오류 | 객체마다 30번, 25분쯤 재시도한 뒤 `실패`로 세고 넘어감 |
| 속도 제한 | 출처가 정한 시간 뒤에 재시도 |
| DB가 값을 거부함 | `거부`로 세고 넘어감 |
| 성공 없이 10개가 실패 | 출처나 DB의 장애로 보고 멈춤. 다시 실행하면 처음부터 읽음 |
| 재대조가 실패 | 오류로 끝남. 30일 밖이면 3을 하지 않음 |
| 같은 유형을 이미 실행 중 | 새로 시작하지 않고 오류 |
| 설정하지 않은 수집기의 유형, 지금보다 뒤인 시각 | 오류 |
| `collector`나 `collector reconcile`이 떠 있지 않음 | 뜰 때까지 기다림 |

- 종료 코드: 끝까지 했으면 0, 오류이거나 `실패`인 객체가 있으면 1
- `쓰지 않음`은 저장된 버전이 출처보다 큰 객체와 출처에도 저장소에도 없는 객체. 버그가 버전을 실제보다 크게 적었으면 여기에 세어지고 고쳐지지 않음
- 거부와 실패의 객체 ID는 수집기의 로그에 있음

## 확인

| 안전장치 | 테스트 |
|---|---|
| 보관 밖이면 전체로 바꿈 | `범위`, `명령`, `TestWorkflow_FullRereadsStored` |
| 처리하는 사이 지워진 이벤트 | `지워진_이벤트`, `TestWorkflow_LostEventsSwitchToFull` |
| 수집기의 커서를 옮기지 않음 | `명령` |
| 구간과 유형 밖의 객체를 읽지 않음 | `명령`, `읽을_객체` |
| 겹친 실행 거부 | `명령` |
| 장애 때 멈춤 | `TestWorkflow_StopsOnOutage` |
| 유형의 목록이 정의, 재대조와 같음 | `TestSources_MatchDefinitions`, `TestReconcileJobs` |

한글 이름은 `collect/resync/postgres_test.go`의 `TestPostgres` 아래에 있음. bot-runtime의 마이그레이션을 적용한 DB와 Temporal 개발 서버에서 `ontology` 명령을 실행함

## 알려진 한계

- 30일 안이면 구간에 이벤트가 없는 객체를 고치지 못함. 재대조가 잘못 쓴 닫힌 PR 등은 30일보다 앞의 `--since`로 전부 다시 읽음
- 한 번도 저장되지 않은 객체는 구간의 이벤트나 재대조의 목록에 있어야 들어옴. 30일 넘게 전에 닫힌 PR과 7일 넘은 커밋은 목록에 없음
- 해소된 알림은 Alertmanager에 남아 있지 않아 규칙, 심각도 등을 다시 읽지 못함
- 프로세스마다 객체 4개를 함께 읽음. 이벤트 수집과 같은 API 한도를 씀. 저장된 커밋이 5만 개이고 한도가 한 시간 5,000번이면 10시간 넘게 걸림
