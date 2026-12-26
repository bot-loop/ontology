# 수집기 골격

- 이슈: #14. 근거: ADR-0003, `architecture.md` 「객체 동기화」
- 알림·장애·배포 수집기: `collect-ops.md`
- 코드: `collect/core`(골격), `cmd/collector`(프로세스). 출처별 수집기는 `collect/<이름>`에 둠
- 봇의 실행은 inbox가 아니라 OTLP로 받음. 쓰기 규칙만 이 문서를 따르고 나머지는 `collect-botrun.md`에 있음
- inbox를 읽는 순서와 잠금은 bot-runtime `docs/design/tasks/rt-inbox.md` 「Go를 쓰지 않는 소비자」, 커서는 같은 저장소 `rt-dedupe.md`의 계약임

## 흐름

1. 활동 `Next`가 inbox를 읽고 이벤트마다 `Source.Refs`로 객체 ID를 얻음
2. 활동 `Sync`가 객체마다 `Source.Fetch`로 출처 API를 다시 읽고 `Store.Write`로 씀
3. 활동 `Advance`가 모든 수집기가 처리한 곳까지 `ontology` 커서를 옮김

- `Refs`가 돌려주는 값은 유형과 ID뿐이라 이벤트 본문의 값은 객체에 쓰일 수 없음
- Temporal 기록에도 객체 ID와 이벤트 번호만 남음. 본문과 출처의 응답은 활동 안에서만 씀

## 쓰기 규칙

`source_version`은 출처가 마지막으로 바꾼 시각을 `2026-12-23T00:00:00.000000000Z` 모양으로 적은 글. 자릿수가 고정돼 글로 비교한 순서가 시각 순서와 같음. `observed_at`은 출처를 부르기 전에 잰 DB 시각.

| 저장된 것과 비교 | 동작 |
|---|---|
| 버전이 작음 | 쓰지 않음(`skipped`) |
| 버전이 큼 | 씀. `observed_at`은 둘 중 늦은 값 |
| 버전이 같고 나중에 읽음 | 씀. 값이 같으면 `observed_at`만 바뀌고 이력이 남지 않음(`same`) |
| 버전이 같고 먼저 읽음 | 쓰지 않음 |
| 지운 객체이고 없음을 마지막으로 확인한 시각(`observed_at`)보다 먼저 읽음 | 버전이 커도 쓰지 않음 |
| 출처에 없음(`ErrGone`) | 저장된 것보다 나중에 읽었으면 `deleted_at`을 적음. 링크는 마지막 상태로 둠 |
| 출처에 없고 저장된 적도 없음 | 삭제 표시 행을 넣음. 결과는 `skipped` |

- 같은 버전도 쓰는 이유: 버전이 클 때만 쓰면 아래 셋이 반영되지 않음
  - 새로 더한 속성의 백필과, 수집기 버그를 고친 뒤의 재처리(`resync.md`). 출처의 버전은 그대로임
  - 표지처럼 출처가 버전을 올리지 않고 바꾸는 값
  - 버전이 초 단위인 출처에서 같은 초에 일어난 두 번째 변경
- 삭제 표시 행: 한 활동이 객체를 읽고 응답을 기다리는 사이 다른 활동이 `ErrGone`을 먼저 처리하면 늦은 응답이 지워진 객체를 새로 넣음. 이를 막으려고 읽은 시각을 비교할 행을 남김
  - `source_version`은 `0001-01-01T00:00:00.000000000Z`, `observed_at`과 `deleted_at`은 읽은 시각, `source_system`은 수집기 이름, 속성은 모두 빈 값
  - `markings`는 `{tombstone}`. 어느 주체도 통과하지 못하는 표지라 API와 방 게시 확인에서 저장되지 않은 객체와 같게 답함. 빈 목록으로 두면 저장소에 속하지 않는 유형의 행이 누구에게나 보임
  - 표시보다 나중에 읽은 상태가 오면 보통 객체가 되고 표시는 이력에 남음. 오지 않으면 다른 지운 객체처럼 90일 뒤에 지워짐(`object-store.md` 「월 파티션과 보관 기간」)
- 저장된 행을 잠근 뒤에 비교하고 쓰므로 여러 워커가 같은 객체를 함께 써도 순서가 지켜짐. 행이 없어 넣는 사이 다른 워커가 먼저 넣었으면 처음부터 다시 함(`object-store.md` 「`BotRun`과 `Commit`에 쓰기」)
- 링크는 객체를 쓴 트랜잭션에서만 맞춤. `LinkSet`에 없는 링크는 지우고, `Snapshot.Links`에 적지 않은 링크 유형은 건드리지 않음
- 속성이 그대로인 링크는 `source_version`도 그대로 둠. 객체가 바뀔 때마다 모든 링크의 이력이 쌓이는 것을 막음

## 실패

| 상황 | 동작 |
|---|---|
| 출처나 DB의 오류 | 끝없이 재시도. 간격은 1초에서 두 배씩 늘어 1분까지 |
| `RetryAfterError` | 출처가 정한 시간 뒤에 재시도 |
| `ErrInvalid`, DB의 값 오류(SQLSTATE 22, 23, 인덱스에 넣기에 긴 값 같은 54000) | 오류 로그를 남기고 그 객체를 건너뜀. 재대조(#21)가 다시 읽음 |
| 권한이나 열이 없음(SQLSTATE 42) | 재시도. 배포가 끝나면 풀림 |
| `Refs`의 오류 | 오류 로그를 남기고 그 이벤트를 건너뜀 |

- 실패하는 객체가 있어도 같은 수집기의 뒤 이벤트를 계속 처리하고, 커서만 그 이벤트 앞에 머묾
- 재시도하는 객체가 수집기 하나에 100개가 되면 inbox를 더 읽지 않음. 출처가 멈추면 이벤트는 inbox에 쌓임
- 수집기마다 읽는 자리와 task queue(`collect-<이름>`)가 달라 한 출처의 장애가 다른 수집기를 늦추지 않음
- 막힌 객체가 30일 넘게 남으면 inbox 정리가 멈추고 bot-runtime의 `경보 inbox:` 로그가 남

## 워크플로 `collect-inbox`

- 네임스페이스에 하나. 프로세스가 뜰 때 없으면 시작하고 있으면 그대로 씀
- 10분이 지나거나 Temporal이 권하면 새 실행으로 넘어감. 수집기마다 읽은 자리와 쓰지 못한 객체를 넘김
- 새로 배포한 수집기는 다음 실행부터 지금 커서에서 읽기 시작함. 그 앞의 객체는 전체 재대조로 채움
- 워크플로를 종료(terminate)해도 커서부터 다시 읽으므로 이벤트를 잃지 않음. 종료한 뒤에는 프로세스를 다시 띄워야 시작됨

종료가 필요한 때

| 때 | 이유 |
|---|---|
| 수집기를 뺀 배포 | 배포 중에 이전 버전이 목록을 돌려줄 수 있어 없어진 수집기의 자리를 스스로 지우지 않음. 남은 자리가 커서를 붙잡음 |
| `collectInbox`의 활동 순서를 바꾼 배포 | 돌던 실행의 기록과 맞지 않아 멈춤. `workflow.GetVersion`으로 나누면 종료하지 않아도 됨 |

## 수집기 더하기

1. `collect/<이름>`에 `core.Source`를 구현. `Name`은 정의의 `source:` 뒤와 같음
2. `cmd/collector/<이름>.go`의 `init`에서 `sources["<이름>"]`에 만드는 함수를 더함

- `Fetch`는 그 수집기가 쓰는 속성을 모두 채움. 빠뜨린 속성은 옛 값이 남음
- 출처의 인증이 실패하면 `ErrGone`이 아닌 오류를 돌려줌. 모든 객체가 지워진 것으로 적힘
- `Markings`가 nil이면 쓰기가 거부됨. 표지가 없는 객체는 빈 목록을 줌
- 이벤트가 없는 출처와 재대조는 `Store.Sync`나 `Store.Write`를 직접 부름. 한 번 실행하고 끝나는 명령은 `cmd/collector/<이름>.go`의 `init`에서 `commands`에 더함. 예: `collector-endpoint.md`, `collector-idp.md`
- 한 번 실행하는 재대조 명령의 이름은 `reconcile-<수집기>`. 예: `collect-issue.md`의 `reconcile-issue`
- 주기마다 실행하는 재대조는 `cmd/collector/reconcile.go`의 `reconcileJobs`에 더함. 규칙은 `reconcile.md`
- 여러 객체를 함께 커밋하려면 `NewStore`에 트랜잭션을 줌
- 객체를 쓰지 않고 링크만 쓰는 수집기(`doc_extract`)는 이 골격으로 쓰지 못함. 순서를 비교할 자기 객체가 없음

## 예약 `sync-access`

- 수집기 가운데 `access.Source`를 구현한 것(GitHub)이 있으면 같은 프로세스가 워커와 예약 `sync-access`를 함께 띄움. 저장소의 접근 목록을 30분마다 맞춤. 규칙은 `markings.md`
- inbox를 읽는 쪽과 이 워커 가운데 하나가 멈추면 다른 쪽도 멈추고 프로세스가 오류로 끝남
- `collector access`는 한 번 맞추고 끝남. `INBOX_DATABASE_URL`과 Temporal 설정이 필요 없음

## 구간 재처리

- 같은 프로세스가 `ontology resync`를 처리하는 워커(task queue `resync`)도 띄움. 커서와 task queue가 따로라 이벤트 수집의 자리를 옮기지 않음. 규칙은 `resync.md`

## 설정

| 환경 변수 | 값 |
|---|---|
| `ONTOLOGY_DATABASE_URL` | `ontology_sync`로 접속하는 주소 |
| `INBOX_DATABASE_URL` | bot-runtime DB의 주소. 복제본이 아닌 주 서버 |
| `TEMPORAL_ADDRESS`, `TEMPORAL_NAMESPACE`, `TEMPORAL_TLS_*` | Temporal SDK의 환경 설정. 네임스페이스는 `ontology` |
| `GITHUB_APP_*` | `collect-github.md` 「GitHub App」 |

- 출처별 값은 수집기의 문서에 있음. 이슈는 `collect-issue.md`
- 비밀번호는 주소에 적지 않고 `passfile=<파일>`로 줌
- inbox DB의 역할에는 `inbox`와 `inbox_cursor`의 `SELECT`, `inbox_cursor`의 `UPDATE (last_id)`만 필요함

## 확인

| 안전장치 | 테스트 |
|---|---|
| 버전 역전 거부 | `버전_역전`, `동시_쓰기`, `쓰기_순서_<유형>`, `겹친_쓰기_<유형>` |
| 멱등 쓰기 | `다시_쓰기`, `삭제`, `워크플로` |
| 늦게 온 응답과 지운 객체의 부활 거부 | `늦게_온_응답`, `삭제`, `다시_확인한_삭제` |
| 저장 전에 지워진 객체의 늦은 응답 거부 | `저장_전_삭제_<유형>`, `겹친_삭제_<유형>` |
| 삭제 표시 행이 보이지 않음 | `삭제_표시의_접근` |
| 본문 대신 출처의 값을 씀 | `워크플로` |
| 늦게 커밋된 이벤트를 건너뛰지 않음 | `늦게_커밋된_이벤트` |
| 막힌 이벤트를 커서가 지나가지 않음 | `TestWorkflow_StuckObjectHoldsOnlyCursor`, `워크플로` |
| 출처 장애 때 읽기를 멈춤 | `TestWorkflow_StopsReadingDuringOutage` |

이름만 적은 것은 `collect/core/postgres_test.go`의 `TestPostgres` 아래에 있음. bot-runtime의 마이그레이션을 적용한 DB와 Temporal 개발 서버에서 실행함.

## 뒤 이슈에서 정할 것

| 항목 | 이슈 |
|---|---|
| 반영 지연과 inbox에 밀린 수의 지표, 경보 | #37 |
| bot-runtime DB에 접속할 ontology 역할 | 없음. bot-deploy `docs/design/roles.md`의 `runtime` 클러스터에 아직 없음 |
