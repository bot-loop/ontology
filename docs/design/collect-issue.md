# 이슈 수집기

- 이슈: #16. 근거: ADR-0003, `architecture.md` 「객체 동기화」
- 앞 계약: `collector.md`(골격과 쓰기 규칙), bot-runtime `docs/design/tasks/rt-github.md`, `rt-jira.md`(이벤트의 본문)
- 코드: `collect/issue`, `cmd/collector/issue.go`

## 출처를 읽는 방법

| | GitHub | Jira |
|---|---|---|
| 이벤트 | `issues.*`, `issue_comment.*`(PR의 댓글은 뺌) | `issue.id`가 있는 이벤트 전부 |
| 객체 ID | `issue:<node_id>` | `issue:<숫자 id>` |
| 이슈 하나 | GraphQL `node(id)` | `GET /rest/api/2/issue/<id>` |
| 목록 | GraphQL `repository.issues` | Cloud `search/jql`, Data Center `search` |
| `source_version` | `updatedAt`. 초 단위 | `updated`. 밀리초 단위 |

- GitHub을 GraphQL로 읽는 이유: 이벤트에서 얻는 불변 ID는 `node_id`이고, REST에는 `node_id`로 이슈를 찾는 경로가 없음
- 다른 저장소로 옮긴 GitHub 이슈는 새 `node_id`를 받음. `issues.transferred`는 옛 객체와 새 객체를 모두 다시 읽음
- 댓글 이벤트도 읽는 이유: 댓글이 `updated_at`을 바꿈

## 속성

| 속성 | GitHub | Jira |
|---|---|---|
| `key` | `acme/api#12` | `PROJ-12` |
| `status` | `open`, `closed` | 상태 이름 그대로 |
| `status_category` | `open`은 `todo`, `closed`는 `done` | 상태 범주 `new`는 `todo`, `indeterminate`는 `in_progress`, `done`은 `done`. 그 밖은 빈 값 |
| `assignee`, `reporter` | `Person`의 ID | 같음 |
| `due` | 빈 값 | `duedate` |
| `body_hash` | 본문의 SHA-256. 본문이 없으면 빈 값 | 같음 |
| `url` | 이슈의 주소 | `<Jira 주소>/browse/<키>` |

- GitHub에는 진행 중 상태가 없어 `in_progress`가 되지 않음
- GitHub 담당자가 여럿이면 첫 사람만 씀. `assigned_to`는 이슈 하나에 한 사람임

### 본문

- 본문을 저장하지 않음. 응답에서 본문을 읽는 형식(`digest`)이 해시만 남김
- 실패한 응답에서 오류로 옮기는 것은 HTTP 상태와 GraphQL 오류의 `type`, `path`뿐. 응답의 본문과 GraphQL `message`는 옮기지 않음
- 성공한 응답의 형식이 틀리면 JSON 해석 오류를 적음. 날짜 같은 필드의 틀린 값은 들어갈 수 있고, 이슈 본문의 값은 들어가지 않음

### 사람

- DB 함수 `people_by_account()`가 계정을 `Person`의 `github_login`, `jira_account_id`와 비교해 ID만 돌려줌. 수집기는 `Person` 표를 읽지 못함
- 같은 계정이 두 사람에게 있으면 찾지 못한 것으로 봄
- 찾지 못한 계정은 저장하지 않고 빈 값으로 둠. 도구 계정은 `Person`에서 `pii`로 가리고 퇴사하면 지우는 값이라, 이슈에 남기면 그 처리를 비켜 감
- 나중에 `Person`에 계정이 생기면 다음 재대조가 채움
- Jira Data Center의 계정은 `key`. `jira_account_id`에 같은 값이 있어야 이어짐

### 표지

| 이슈 | 표지 |
|---|---|
| 공개 저장소 | 없음 |
| `PRIVATE`, `INTERNAL` 저장소 | `repo:<저장소 node_id>` |
| Jira 프로젝트 | `ISSUE_JIRA_PROJECTS`에 적은 값 |

- 저장소의 공개 범위만 바뀌면 이슈의 버전은 그대로임. 다음 재대조가 표지를 고침

## 지운 이슈와 권한 없음

| 출처의 답 | 동작 |
|---|---|
| GitHub `NOT_FOUND`, 다른 ID의 이슈 | `deleted_at` |
| Jira 404이고 `GET /rest/api/2/myself`가 성공 | `deleted_at` |
| Jira 404이고 `myself`가 실패 | 재시도 |
| 401, 403, GraphQL `FORBIDDEN` | 재시도 |
| 403이나 429에 대기 시간이 있음, GraphQL `RATE_LIMITED` | 그 시간 뒤 재시도 |
| 수집 목록에 없는 저장소·프로젝트로 옮겨짐 | `deleted_at` |
| Jira 보안 등급이 걸림 | `deleted_at`. 프로젝트 안의 일부만 보는 제한이라 팀 표지로 나타낼 수 없음 |

- 두 출처 모두 지운 이슈와 그 이슈를 읽을 권한이 거둬진 것을 같은 답으로 알림. 둘 다 `deleted_at`을 적음(`domain-ontology.md` 「표기 규칙」)
- 수집기의 자격이 틀린 것은 지운 것으로 보지 않음. Jira는 만료된 토큰을 익명 요청으로 보고 404를 돌려줄 수 있어 `myself`로 확인함
- 권한이 돌아오면 다음 재대조가 되살림

## 재대조

`collector reconcile-issue`가 한 번 실행하고 끝남

1. 저장소와 프로젝트마다 목록을 끝까지 읽어 씀
2. 1에서 다시 보지 못한 이슈를 하나씩 읽음. 출처에 없으면 `deleted_at`을 적음

- 목록을 읽다가 실패하면 2를 하지 않고 종료 코드 1로 끝남. 이미 쓴 것은 그대로 두고 다시 실행하면 됨
- 목록에서 빠진 것만으로 지우지 않음. Jira의 검색 색인은 늦을 수 있음
- 저장소나 프로젝트를 통째로 읽지 못하면 오류 로그를 남기고 2에서 이슈마다 확인함
- 저장소 이름이 바뀌면 `ISSUE_GITHUB_REPOS`를 고칠 때까지 그 이슈가 지운 것으로 적힘. 관문의 허용 목록도 이름으로 비교함
- 끝나면 `재대조` 로그에 `listed`(목록에서 읽은 수), `drift`(고친 수. 지운 것 포함), `invalid`(DB가 거부한 수)를 남김
- 처음 실행하면 모든 이슈가 `drift`로 세어짐

## 설정

| 환경 변수 | 값 |
|---|---|
| `ISSUE_GITHUB_TOKEN_FILE` | GitHub 토큰 파일. 이슈와 메타데이터의 읽기 권한만 필요 |
| `ISSUE_GITHUB_REPOS` | `소유자/저장소`. 쉼표로 구분 |
| `ISSUE_JIRA_URL` | `https://example.atlassian.net`. Data Center는 `/jira` 같은 경로까지 |
| `ISSUE_JIRA_USER` | Jira Cloud 계정의 이메일. Data Center는 비움 |
| `ISSUE_JIRA_TOKEN_FILE` | Cloud의 API 토큰이나 Data Center의 개인용 액세스 토큰 파일 |
| `ISSUE_JIRA_PROJECTS` | `<프로젝트 키>=team:<slug>`나 `<프로젝트 키>=public`. 쉼표로 구분 |

- 한 출처의 값이 모두 비면 그 출처를 쓰지 않음. 하나라도 있으면 나머지도 있어야 시작함(`ISSUE_JIRA_USER` 제외)
- `public`은 표지 없이 저장한다는 뜻. 빠뜨린 프로젝트가 모두에게 보이지 않도록 프로젝트마다 적음
- 목록은 관문의 `GATEWAY_GITHUB_REPOS`, `GATEWAY_JIRA_PROJECTS`와 맞춤. 관문에 없는 곳은 재대조로만 들어옴
- 토큰 파일은 부를 때마다 읽음. GitHub App 설치 토큰은 1시간이면 끝나므로 배포가 파일을 갱신해야 함

## 확인

| 안전장치 | 테스트 |
|---|---|
| 본문을 저장하지 않음 | `TestFetch_KeepsNoBody`, `TestPostgres/본문_없음` |
| 지운 이슈와 자격 실패를 구분 | `TestFetch_GitHubFailures`, `TestFetch_JiraFailures`, `TestPostgres/자격_실패` |
| 권한 회수 | `TestPostgres/권한_회수` |
| 일부만 읽은 목록으로 지우지 않음 | `TestPostgres/목록을_읽다가_실패`, `목록에서만_빠진_이슈` |
| 표지 | `TestFetch`, `TestNew_RejectsBadConfig` |
| 같은 계정이 둘일 때 | `TestPostgres/사람_대응의_변경` |

`TestPostgres`는 배포 순서대로 만든 DB와 가짜 GitHub·Jira 서버에서 실행함.

## 뒤 이슈에서 정할 것

| 항목 | 이슈 |
|---|---|
| 재대조를 1시간마다 실행하는 일정과 `ontology_reconcile_drift_total` | #21 |
| 반영 지연 p95 2분의 측정 | #37 |
| 표지 `team:<slug>`의 통과 판정 | #23 |

## 확인하지 못한 것

- 실제 GitHub과 Jira의 응답. GraphQL 질의의 문법과 필드는 GitHub의 공개 스키마로 확인함
- 옮긴 이슈의 옛 `node_id`에 GitHub이 새 이슈를 돌려주는지, `NOT_FOUND`를 돌려주는지. 둘 다 `deleted_at`이 됨
