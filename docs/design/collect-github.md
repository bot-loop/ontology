# GitHub 수집기

- 이슈: #15. 골격과 쓰기 규칙은 `collector.md`
- 코드: `collect/github`, `cmd/collector/github.go`, `migrations/0006_person_lookup.sql`

## 객체

| 객체 | ID | 이벤트 | `source_version` |
|---|---|---|---|
| `Repo` | `repo:<저장소 node_id>` | `repository.*`, 기본 브랜치의 `push` | `updatedAt`과 `pushedAt` 중 늦은 시각 |
| `PullRequest` | `pr:<저장소 node_id>#<번호>` | `pull_request.*` | `updatedAt` |
| `Commit` | `commit:<저장소 node_id>@<SHA>` | `push`의 새 커밋(`distinct`) | `committedDate` |
| `CheckRun` | `check_run:<체크 node_id>` | `check_run.*` | 체크 스위트의 `createdAt` |

- 저장소 이름은 바뀔 수 있고 Temporal 기록에도 남으므로 ID에 넣지 않음. 이름만 아는 쪽은 `obj_repo.full_name`으로 `id`를 찾아 PR과 커밋의 ID를 만듦
- `CheckRun`의 버전을 고정한 이유: 체크에는 바뀐 시각이 없고, 다시 시작하면 `completedAt`이 비어 시각이 뒤로 감. 버전이 같으면 나중에 읽은 쪽이 남음(`collector.md` 「쓰기 규칙」)
- `workflow_run` 이벤트는 쓰지 않음. 체크의 ID가 없고, Actions의 작업마다 `check_run` 이벤트가 따로 옴

### 값

| 속성 | 값 |
|---|---|
| `PullRequest.state` | `open`, `closed`, `merged` |
| `PullRequest.author`, `Commit.author_login` | 웹훅과 같은 로그인. 봇은 `dependabot[bot]`처럼 끝에 `[bot]`. `pii` 표지가 붙어 수집기만 읽음 |
| `Commit.message_title` | 커밋 메시지의 첫 줄. 나머지는 저장하지 않음 |
| `changed_paths_ref`, `paths_ref` | 경로 목록을 주는 REST 주소 |
| `CheckRun.attempt` | 그 체크가 돈 시도. GraphQL은 워크플로의 마지막 시도만 주므로 재실행한 워크플로는 REST의 작업에서 읽음 |
| `CheckRun.workflow_ref` | 워크플로 파일의 경로. Actions가 아닌 체크는 `attempt`와 함께 비어 있음 |
| `markings` | 공개 저장소는 빈 목록, 비공개와 사내 저장소는 `repo:<저장소 node_id>` |

### 링크

| 링크 | 값 |
|---|---|
| `repo_owned_by` | CODEOWNERS의 마지막 `*` 줄에서 첫 팀 |
| `path_owned_by` | 나머지 줄의 팀. `pattern`은 파일의 순서대로 |
| `pr_in`, `pr_contains`, `check_for` | GitHub의 값 |
| `pr_fixes` | GitHub이 PR과 이어 둔 이슈. `issue:<이슈 node_id>` |
| `authored` | 로그인이 같은 `Person`. 없으면 링크를 그대로 둠 |

- CODEOWNERS는 GitHub처럼 `.github/`, 루트, `docs/` 순서로 처음 있는 것을 씀
- CODEOWNERS의 팀은 저장소와 같은 조직의 것만 `team:<slug>`로 이음. 사람과 이메일은 뺌
- 경로 하나에 줄이 여럿 맞으면 GitHub은 마지막 줄을 씀. 팀이 다른 줄 사이의 순서는 `path_owned_by`에 남지 않음
- `authored`는 사람을 찾지 못해도 지우지 않음. 퇴사해 로그인을 지운 사람의 링크가 남아야 함. 사람이 나중에 들어오면 다음에 그 객체를 읽을 때 생김
- `Person` 표를 읽을 권한 대신 로그인 하나로 ID만 돌려주는 함수 `person_by_github_login`의 실행 권한을 줌. 표를 열면 모든 사람의 도구 ID가 보임

## GitHub App

bot-guard의 변경용 App과 따로 만든 App의 설치 하나를 씀.

| 권한 | 읽는 것 |
|---|---|
| Metadata, Contents | 저장소, 커밋, CODEOWNERS, 저장소의 협력자(`markings.md`) |
| Pull requests, Issues | PR, PR이 닫는 이슈 |
| Checks, Actions | 체크, 재실행한 작업의 시도 |

- 모두 읽기. 토큰을 발급할 때마다 응답의 `permissions`를 보고, 쓰기나 관리 권한이 하나라도 있거나 위 권한이 빠지면 그 토큰으로 API를 부르지 않음
- 토큰 요청에 권한을 줄여 적지 않음. 줄이면 App에 쓰기 권한이 있어도 응답에 드러나지 않음
- 토큰은 한 시간짜리이고 만료 5분 전에 새로 발급함

| 환경 변수 | 값 |
|---|---|
| `GITHUB_APP_ID` | App의 ID나 client ID |
| `GITHUB_APP_INSTALLATION_ID` | 설치의 ID |
| `GITHUB_APP_PRIVATE_KEY_FILE` | PEM 개인 키 파일의 경로 |

- 조직마다 설치가 다름. 설치가 볼 수 없는 저장소의 이벤트는 저장된 객체가 없으면 아무것도 쓰지 않음
- 설치 ID를 다른 조직의 것으로 잘못 적으면 이벤트가 온 객체에 `deleted_at`이 적힘. 고친 뒤 다시 읽으면 되살아남

## 속도 제한

| 응답 | 기다리는 시간 |
|---|---|
| 실패 응답의 `Retry-After` | 그 시간. 모든 호출을 멈춤 |
| `X-RateLimit-Remaining: 0` | `X-RateLimit-Reset`까지. 그 자원(REST, GraphQL)만 멈춤. 응답이 성공이면 값은 씀 |
| 헤더 없는 429나 `rate limit` 문구 | 1분. 모든 호출을 멈춤 |

- 기다리는 동안 온 객체는 GitHub을 부르지 않고 남은 시간 뒤에 재시도함. 제한 중에 계속 부르면 App이 막힐 수 있음
- 남은 시간은 응답의 `Date`를 기준으로 셈. 이 서버의 시계가 틀려도 됨
- 멈춘 시각은 프로세스마다 가짐. 다른 워커는 자기가 한 번 거절된 뒤 멈춤
- 객체 하나에 GraphQL 1번. 커밋이 100개가 넘는 PR은 100개마다 1번 더, 재실행한 워크플로의 체크는 REST 1번 더

## 재대조

`Source.List`가 유형마다 다시 읽을 객체를 돌려주고, `Store.Sync`가 하나씩 다시 읽어 씀. 주기, 지표, 목록에 없는 객체의 처리는 `reconcile.md`.

| 유형 | 목록 |
|---|---|
| `Repo` | 설치가 보는 저장소 전부 |
| `PullRequest` | 열린 PR |
| `Commit` | 기본 브랜치에서 `since` 뒤에 커밋된 것 |
| `CheckRun` | 열린 PR의 head에서 돈 체크. 이름마다 마지막 것 |

- 저장된 객체가 목록에 없다고 지우지 않음. `Store.Sync`로 다시 읽어 없을 때만 `deleted_at`을 적음. 닫힌 PR도 열린 PR의 목록에서 빠짐
- 저장소를 비공개로 바꾸면 `Repo`의 표지는 이벤트로 바뀌지만 이미 저장한 PR, 커밋, 체크의 표지는 30분마다 도는 접근 목록 동기화가 붙임(`markings.md`). 공개로 바꾼 저장소의 표지는 객체를 다시 읽을 때 떨어짐. 목록에 나오지 않는 닫힌 PR과 옛 커밋은 재대조가 저장소와 표지를 비교해 찾아 다시 읽음(`reconcile.md`)

## 알려진 한계

- 웹훅 직후 GitHub API가 아직 옛 상태나 404를 주면 그 상태로 처리함. 다음 이벤트나 재대조가 고침
- fork에서 온 PR의 커밋은 이 저장소에 푸시될 때 `Commit`이 생김. 그 전에는 `pr_contains`의 링크만 있음
- `pr_fixes`에 Jira 이슈가 없음. `Issue`의 ID는 Jira의 숫자 `id`인데 PR 본문에는 키만 있음
- GitHub이 옛 형식의 `node_id`(`MDEw...`)를 새 형식으로 바꾸면 그 저장소의 객체가 새 ID로 다시 생김. 2021년 무렵까지 만든 저장소가 해당함

## 확인

| 안전장치 | 테스트 |
|---|---|
| 읽기 전용 권한 | `TestToken_RefusesWritePermission` |
| 속도 제한 | `TestRateLimit`, `TestRateLimit_LastCall`, `TestRateLimit_NotPermission` |
| 빠뜨린 속성과 링크 | `TestFetch_FillsDefinition` |
| 없는 객체와 권한 오류의 구분 | `TestFetch_Errors` |
| 끝까지 읽지 못한 목록 | `TestList` |
| 도구 ID를 읽지 못함 | `사람_찾기` |
| 반영 지연 p95 2분 | `반영_지연` |

- 한글 이름의 테스트는 `collect/github/postgres_test.go`의 `TestPostgres` 아래에 있음
- `testdata/*.http`는 공개 저장소에서 녹화한 응답. 로그인을 바꾸고 REST 응답은 읽는 필드만 남김. `token.http`, `list-repos.http`는 App이 있어야 받을 수 있어 GitHub 문서의 예시로 만듦
- `testdata/events.json`은 [octokit/webhooks](https://github.com/octokit/webhooks/tree/main/payload-examples/api.github.com)의 예시 웹훅에서 읽는 필드만 남기고 ID를 녹화한 저장소의 것으로 바꾼 것
