# BotRun 수집기

- 이슈: #18. 근거: ADR-0003, `domain-ontology.md`의 `BotRun`, bot-record `docs/design/otel-span.md`
- 코드: `collect/botrun`(수신과 합치기), `cmd/collector/botrun.go`(프로세스)
- 쓰기 규칙은 `collector.md`와 같음. inbox와 Temporal은 쓰지 않음

## 흐름

```text
봇 ─OTLP─▶ OTel Collector(가림, 디스크 큐) ─OTLP/HTTP─▶ collector botrun ─▶ bot_run_span ─▶ obj_bot_run, link_run_of
```

1. `POST /v1/traces`로 받은 요청에서 봇의 실행과 모델 단계만 골라 `bot_run_span`에 저장하고 커밋
2. 요청에 든 trace마다 저장된 span을 모두 읽어 `BotRun` 하나로 합치고 `Store.Sync`로 씀
3. 둘 다 끝난 뒤에 200으로 답함. 다시 보내면 되는 실패는 503이고 Collector가 다시 보냄

- 다시 받은 span은 저장하지 않으므로 몇 번을 받아도 결과가 같음
- 저장을 먼저 커밋하는 이유: 같은 trace의 span이 여러 요청에 나뉘어 동시에 와도 나중에 읽은 쪽이 모두 보고, 읽은 시각이 늦은 쪽의 쓰기가 남음

## 받는 span

| span | 구분 | 처리 |
|---|---|---|
| 봇의 실행 | `bot.id`가 있음 | bot-record의 `Span.Validate`와 `bot.id`의 길이(128바이트까지)를 검사하고 저장 |
| 모델 단계 | `bot.id`와 `bot.tool.name`이 없고 모델 이름이 있음 | 모델 이름만 저장 |
| 그 밖 | 도구 단계, 봇의 기록이 아닌 span | 저장하지 않음. 거부로 세지 않음 |

- `bot.id`의 상한을 두는 이유: `run_of` 링크의 인덱스에 들어가 길면 DB가 거부함(SQLSTATE 54000). 저장하기 전에 거부해야 같은 trace의 다른 실행이 반영됨. 128바이트는 bot-record가 `bot.proposal.id`에 두는 상한과 같음
- 저장하는 값은 `BotRun`의 속성을 만드는 것뿐임. `bot.on_behalf_of`, `bot.proposed_action`, 채널과 스레드 ID는 저장하지 않음. 개인정보를 지울 때 찾아야 할 복사본을 늘리지 않기 위해서임

### 스키마 버전

- 읽는 스키마는 `go.mod`에 고정한 `github.com/bot-loop/bot-record`의 판. 속성 이름, 형식, 열거값을 그 모듈의 `record` 패키지로 검사함
- 고정한 스키마에는 버전을 적는 속성이 없음. 그래서 `bot.schema_version`이 적힌 span은 모르는 버전으로 보고 거부함
- bot-record가 버전을 적기 시작하면 `TestPinnedSchemaHasNoVersion`이 판을 올리는 PR에서 실패함. 그때 속성 이름과 아는 버전을 맞춤
- OTLP의 `schema_url`은 쓰지 않음. bot-deploy의 Collector가 가림 단계에서 지움

## 합치기

| 항목 | 규칙 |
|---|---|
| ID | `bot_run:<trace ID>`. trace 하나에 객체 하나 |
| 봇 | 가장 먼저 시작한 실행의 `bot.id` |
| 재시도 | 같은 trace에 있는 같은 봇의 다른 실행 |
| `cost_usd` | 모든 시도의 합. 모델을 부르고 비용을 적지 않은 시도가 있으면 합을 모르므로 비움 |
| `latency_ms` | 모든 시도의 합. 시도 사이에 기다린 시간은 들어가지 않음. `bot.latency_ms`가 없으면 span의 길이. 합이 int64를 넘으면 비움 |
| `model` | 마지막 시도의 응답 모델, 없으면 요청 모델. 실행에 없으면 그 시도가 처음 부른 모델 단계의 값 |
| 나머지 속성 | 마지막 시도의 값 |
| 표지 | 한 시도라도 `bot.data_scope`가 `customer`면 `data:customer` |
| `source_version` | trace에 있는 실행의 끝 시각 중 가장 늦은 것 |
| `run_of` | `bot:<bot.id>` |

- 승인 게이트와 실행기의 기록은 제안한 봇의 trace에 다른 `bot.id`로 붙음. 재시도가 아니므로 합치지 않음
- 승인 기록이 봇의 실행보다 먼저 오면 잠시 `bot-approval`의 `BotRun`으로 보이다가 봇의 실행이 오면 바뀜
- `source_version`에는 다른 봇의 실행도 셈. 빼면 위에서 봇의 실행이 더 일찍 끝났을 때 버전이 작아져 바뀌지 못함

## 응답

Collector의 `otlp_http`는 429, 502, 503, 504만 다시 보내고 나머지 오류의 요청은 버림

| 상황 | 응답 |
|---|---|
| 모두 저장함 | 200 |
| 일부 span이 스키마에 맞지 않음 | 200과 `partial_success`. 나머지는 저장함. 이유는 수집기의 오류 로그에 trace ID, span ID와 함께 남음 |
| span은 저장했지만 값 때문에 `BotRun`을 쓰지 못한 trace가 있음(`ErrInvalid`) | 200과 거부한 수가 0인 `partial_success`. 요청의 다른 trace는 반영함. 이유는 수집기의 오류 로그에 `BotRun`의 ID와 함께 남음 |
| 그 밖의 이유로 DB에 쓰지 못함 | 503 |
| protobuf가 아님, 모르는 압축 | 415 |
| 해석하지 못함 | 400 |
| 압축을 푼 본문이 64MiB를 넘음 | 413 |

- 거부한 span과 값 오류를 503으로 답하지 않는 이유: 다시 받아도 결과가 같아 Collector의 큐에 끝없이 남음. 원본은 Langfuse에 있음

## 설정

```sh
go run ./cmd/collector botrun
```

| 환경 변수 | 값 |
|---|---|
| `ONTOLOGY_DATABASE_URL` | `ontology_sync`로 접속하는 주소. 비밀번호는 `passfile=<파일>` |
| `OTLP_LISTEN_ADDRESS` | 받을 주소와 포트. 예: `0.0.0.0:4318` |

- TLS와 인증이 없음. 네트워크 정책으로 Collector만 닿게 함
- 상태가 DB에만 있어 여러 대를 띄워도 됨. 종료 신호를 받으면 받던 요청을 20초까지 마침

## 확인

| 안전장치 | 테스트 |
|---|---|
| 재시도 span 합침 | `TestMerge_Retries`, `TestHandler_ReceivesBotRecord`(bot-record의 송신기로 보냄), `재시도` |
| 모르는 스키마 버전 거부 | `TestHandler_RejectsSpan`, `TestPinnedSchemaHasNoVersion` |
| 다른 봇의 실행을 합치지 않음 | `TestMerge_OtherBotInTrace`, `먼저_온_다른_봇` |
| 여러 요청에 나뉜 span | `나뉘어_온_단계`, `동시_수신`, `겹친_수신` |
| 긴 `bot.id` 거부 | `TestHandler_RejectsSpan`, `TestHandler_BotIDLimit`, `긴_봇_ID` |
| 값 오류를 다시 보내게 하지 않음 | `TestHandler_InvalidValueIsNotRetried`, `저장된_긴_봇_ID`, `collect/core`의 `TestPostgres` |
| 걸린 시간의 합이 넘치면 비움 | `TestMerge_LatencyOverflow`, `넘친_시간` |
| 저장하지 못하면 다시 보내게 함 | `TestHandler_Status`, `DB_장애` |

한글 이름만 적은 것은 `collect/botrun/postgres_test.go`의 `TestPostgres` 아래에 있음

## 남은 것

| 항목 | 맡는 곳 |
|---|---|
| Collector에 이 수집기로 보내는 exporter와 큐, 네트워크 경로 | bot-deploy |
| `bot_run_span`의 보관 기간. `started_at`을 키로 월 파티션을 두면 `BotRun`과 같은 기간에 지워짐 | #12 |
| 빠진 trace를 Langfuse에서 찾아 다시 받는 재대조 | 없음. 예약과 지표는 `reconcile.md`의 것을 씀 |
| `run_on`(실행이 맡은 PR, 이슈, 스레드). 대상 객체의 ID 형식을 그 수집기들이 정한 뒤에 더함. `bot.pr_number`, `bot.thread_id`는 아직 저장하지 않음 | #15, #16, #20 뒤 |
| 이벤트 하나를 여러 봇이 맡은 trace. bot-runtime의 디스패처는 같은 이벤트의 봇들에 같은 trace를 줌. 지금은 먼저 시작한 봇의 실행만 `BotRun`이 되고 나머지는 `bot_run_span`에만 있음 | 봇마다 trace를 나눌지 bot-runtime에서 정함 |
