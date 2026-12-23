# 표지와 저장소 접근 목록

- 이슈: #23. 근거: ADR-0003 「권한」, `architecture.md` 「객체 단위 권한: 표지」. 정한 이유와 한계는 `tasks/on-markings.md`
- 코드: `authz`(표지), `collect/access`(동기화와 예약), `collect/github/access.go`(GitHub 읽기), `cmd/collector/access.go`(명령), `migrations/0009_repo_access.sql`(표와 DB 함수)
- `BotRun`, `Deploy`, `Endpoint`, `Alert`, `Incident`, `Doc`의 표지는 각 수집기가 정한 값을 그대로 씀

## 표지의 계산

`authz.RepoMarkings`

| 저장소의 공개 범위 | 표지 |
|---|---|
| `public`(대소문자 무시) | 빈 목록 |
| `private`, `internal`, 빈 값, 모르는 값 | `repo:<저장소 node_id>` |

객체가 속한 저장소

| 객체 | 저장소를 아는 방법 |
|---|---|
| `Repo`, `PullRequest`, `Commit` | ID에 든 `node_id` |
| `CheckRun` | `check_for`의 커밋 ID |
| `Finding` | `finding_on`의 PR ID |
| `Issue` | `issue_in`의 저장소 |

- 링크가 없거나 둘 이상이면 알 수 없는 것으로 봄

### 표지가 빠진 비공개 객체의 거부

`markings_complete(object, markings)`가 참일 때만 다른 표지를 봄. 위에서부터 처음 맞는 줄을 따름

| 순서 | 상황 | 결과 |
|---|---|---|
| 1 | `markings`가 NULL | 거짓 |
| 2 | 위 표에 없는 유형 | 참 |
| 3 | `repo:` 표지가 하나라도 있음 | 참 |
| 4 | Jira 이슈(`obj_issue.tracker`가 `jira`) | 참 |
| 5 | 24시간 안에 읽은 `repo_access`와 `obj_repo`가 모두 공개이고 저장소가 지워지지 않음 | 참 |
| 6 | 그 밖(비공개, 저장소를 모름, 24시간 안에 확인하지 못함) | 거짓 |

- 거짓인 객체는 구성원에게도 보이지 않음. 다음 실행이 표지를 붙이면 다시 보임
- 새 공개 저장소의 객체는 첫 동기화가 끝날 때까지 많아야 1시간 동안 보이지 않음
- 비공개 저장소의 옛 객체에는 동기화할 때마다 `mark_private_objects()`가 표지를 붙임. 떼지는 않음

## 접근 목록

- `repo_access`에 저장소마다 한 행. 읽을 수 있는 사람을 `person:<id>`의 배열로 둠. GitHub 로그인은 저장하지 않음
- GitHub의 협력자 목록에서 `permissions.pull`이 `true`인 계정을 `Person.github_login`으로 이음(대소문자 무시). 같은 로그인이 둘이면 둘 다 뺌
- 24시간 안에 읽은 목록만 통함(`fresh_repo_access`)
- 목록은 끝까지 읽은 응답 하나로만 바뀌고, 더 늦게 읽은 목록이 이미 있으면 바뀌지 않음. 비교하는 시각은 GitHub을 부르기 전에 잰 DB 시각

| 함수 | 부르는 역할 | 돌려주는 값 |
|---|---|---|
| `save_repo_access(repo, visibility, logins, read_at)` | `ontology_sync_github` | 이어진 사람의 수. 더 늦게 읽은 목록이 이미 있으면 NULL |
| `mark_private_objects()` | `ontology_sync_github` | 표지를 붙인 객체의 수 |
| `markings_complete(object, markings)` | `ontology_api` | 참, 거짓 |
| `person_markings(person)` | `ontology_api` | 통과하는 `repo:`·`team:` 표지. 하위 팀의 구성원은 상위 팀도 통과. 모르는 사람, 비활성, 가명 처리한 사람은 NULL |

- `repo_access.readers`는 어느 서비스 역할도 읽지 못함

## 예약과 시간

| 항목 | 값 |
|---|---|
| 예약 `sync-access`의 간격 | 30분. 처음 만들 때 바로 한 번 실행 |
| 앞 실행이 끝나지 않았을 때 | 건너뜀 |
| 멈췄던 동안 놓친 실행 | 30분 안의 것만 실행 |
| GitHub을 읽는 기한 | 20분. 넘기면 남은 저장소를 다음 실행이 먼저 읽음 |
| 한 번의 시도 | 25분 |
| 재시도까지 모두 | 28분 |
| 워커가 죽은 것으로 보는 시간 | heartbeat가 1분 동안 없음 |

- 거둔 권한은 많아야 58분(30분 + 28분) 안에 반영됨. 그 저장소를 읽는 데 성공한 경우이고, 한 번 실패할 때마다 30분씩 늘어남
- 프로세스가 뜰 때 간격과 실행할 것을 지금 코드에 맞춤. 사람이 멈춘 예약은 멈춘 채로 둠
- 급한 회수는 `go run ./cmd/collector access`로 바로 반영함

| `collector access`의 종료 코드 | 때 |
|---|---|
| 0 | 모두 맞춤 |
| 1 | 맞추지 못한 저장소나 1시간 넘게 밀린 저장소가 있음 |
| 2 | 잘못된 인자 |
| 3 | 설정이 틀림, 저장소의 목록이나 DB를 읽고 쓰지 못함 |

| 로그 | 함께 적는 것 |
|---|---|
| `접근 목록을 맞춤` | 저장소(`repos`), 실패(`failed`), 이어지지 않은 계정(`unlinked`), 표지를 붙인 객체(`marked`), 밀린 저장소(`stale`)의 수 |
| `저장소의 접근 목록을 바꾸지 못함` | 저장소 ID, 오류 |
| `경보 access: 1시간 넘게 맞추지 못한 저장소가 있음` | 밀린 저장소의 수 |

- 로그인, 저장소 이름, 사람의 ID는 로그, 오류, Temporal 기록에 남기지 않음

## 오류와 실패 때 동작

| 상황 | 저장된 목록 | 결과 |
|---|---|---|
| 저장소 하나의 403, 404, 5xx, 시간 초과, 깨진 응답 | 그대로 | 나머지를 끝낸 뒤 한 번 더 읽고, 그래도 실패하면 실패로 셈 |
| 협력자 목록의 둘째 쪽부터 실패 | 그대로. 읽은 데까지도 쓰지 않음 | 위와 같음 |
| 속도 제한 | 그대로 | GitHub이 정한 시간 뒤에 다시 읽음. 기한을 넘으면 읽기를 멈추고 남은 저장소를 실패로 셈 |
| 저장소의 목록을 끝까지 읽지 못함, 토큰 발급 실패, 읽기가 아닌 권한이 있는 설치 | 모두 그대로 | 오류. 활동이 재시도함 |
| DB에 쓰지 못함 | 그대로 | 저장소의 실패로 셈. 표지 보충이나 밀린 저장소의 수까지 실패하면 오류 |
| 협력자가 비어 있는 성공 응답 | 빈 목록으로 바뀜 | 좁아지는 쪽이라 받아들임. 다음 실행이 고침 |
| 로그인과 이어진 `Person`이 없거나 둘 이상 | 그 사람만 빠짐 | `unlinked`에 셈 |
| 저장소가 목록에서 없어짐(삭제, 설치에서 뺌) | 그대로. 24시간 뒤 통하지 않음 | `obj_repo`가 지워진 것으로 적힐 때까지 밀린 저장소로 셈 |
| 24시간 넘게 갱신하지 못함 | 행은 남지만 통하지 않음 | 그 저장소의 객체를 아무도 못 봄. 공개 저장소의 표지 없는 객체도 같음 |
| 더 늦게 읽은 목록이 이미 있음 | 그대로 | 성공 |

## 뒤 작업이 지킬 것

#24가 객체 하나를 읽는 조건. `$1`은 사람의 ID이고 표지 목록 `$2`는 #24가 역할에서 더하는 표지(`security` 등)

```sql
WHERE (SELECT person_markings($1)) IS NOT NULL
  AND markings_complete(o.id, o.markings)
  AND o.markings <@ (SELECT person_markings($1) || $2::text[])
```

- 첫 조건을 빼면 안 됨. `NULL || 배열`은 그 배열이라 모르는 사람이 표지 없는 객체를 보게 됨
- 이력을 읽을 때도 지금 행의 표지로 판단함. 옛 이력에는 비공개로 바뀌기 전의 빈 표지가 남아 있음. 지금 행이 없으면 거부
- 함수들은 표 소유자 권한으로 `obj_repo`, `obj_issue`, `obj_person`, `obj_team`과 링크를 읽음. 정책 안에서 이 함수를 부르면서 `FORCE ROW LEVEL SECURITY`를 켜면 정책이 자기 자신을 부르게 되므로 #24가 둘 가운데 하나를 고름
- 봇, 서비스, 팀에는 `person_markings`를 쓰지 않음. 봇은 #25가 정함
- 저장소에 딸린 새 객체 유형을 만들면 `object_repo`, `markings_complete`, `mark_private_objects`의 유형 목록에 더함
- #26은 방 구성원마다 위 조건을 봄

## 확인

| 안전장치 | 빼는 방법 | 실패하는 테스트 |
|---|---|---|
| 동기화 실패 때 넓히지 않음 | `Readers`의 오류를 무시하고 저장 | `TestSync_FailureKeepsList`, `실패하면_그대로` |
| 동기화 실패 때 넓히지 않음 | 읽은 데까지의 협력자를 돌려줌 | `TestReaders_BrokenPage` |
| 동기화 실패 때 넓히지 않음 | `save_repo_access`의 `read_at` 비교를 지움 | `늦게_온_목록` |
| 동기화 실패 때 넓히지 않음 | 읽은 뒤의 시각을 `read_at`으로 씀 | `TestSync_ReadBeforeFetch` |
| 끝없이 남는 목록 금지 | `fresh_repo_access`의 조건을 지움 | `만료`, `모르면_비공개` |
| 표지 없는 비공개 객체 거부 | `markings_complete`가 늘 참 | `표지_없는_비공개_객체`, `모르면_비공개` |
| 표지 없는 비공개 객체 거부 | 한 출처만 보고 공개로 정함 | `모르면_비공개` |
| 표지 없는 비공개 객체 거부 | `mark_private_objects`를 부르지 않음 | `공개에서_비공개로` |
| 모르면 비공개 | `RepoMarkings`가 `PRIVATE`과 `INTERNAL`만 비공개로 봄 | `TestRepoMarkings` |
| 모르면 비공개 | `Repos`가 `visibility`가 없는 저장소를 공개로 봄 | `TestRepos` |
| 회수 1시간 | 간격을 1시간으로 바꿈 | `TestLimits_FitHour` |
| 모르는 사람 거부 | `person_markings`의 `active` 조건을 지움 | `모르는_사람` |
| 목록의 비공개 | `repo_access`에 `ontology_api`의 `SELECT`를 줌 | `권한`, `store`의 `역할별_권한` |

- 권한 회수가 1시간 안에 반영되는 것은 `권한_회수`(다음 실행이 반영함), `TestLimits_FitHour`(다음 실행이 1시간 안에 끝남), `예약`(그 간격이 실제 예약에 들어감)이 나눠 확인함
- 한글 이름의 테스트는 `authz/postgres_test.go`와 `collect/access/postgres_test.go`의 `TestPostgres` 아래에 있음
