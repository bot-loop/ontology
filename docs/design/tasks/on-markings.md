# 표지 계산과 저장소 접근 목록 동기화 계약

이슈 #23의 구현 계약임. 구현 작업은 이 문서의 SQL, 이름, 시간, 오류의 처리를 그대로 따름.
배경은 ADR-0003 「권한」, `docs/design/architecture.md` 「객체 단위 권한: 표지」, `docs/design/collect-github.md`에 있음.
기준 코드는 main 42a1707.

## 목표

- 비공개 저장소에 딸린 객체에 `repo:<저장소 node_id>` 표지가 붙음. 공개라고 확인되지 않으면 비공개로 봄
- 저장소마다 읽을 수 있는 사람을 GitHub에서 읽어 저장함. 권한을 거두면 1시간 안에 표지를 통과하지 못함
- 목록을 읽지 못하면 저장된 목록을 그대로 두고, 24시간이 지나면 아무도 통과하지 못함
- 표지가 빠진 비공개 객체를 거부하는 DB 함수와, 사람이 통과하는 `repo:`·`team:` 표지를 돌려주는 DB 함수를 #24에 줌

## 범위 밖

| 항목 | 맡는 이슈 |
|---|---|
| 질의 결과의 거름, 행 보안(RLS), 역할, 속성 단위 가림. `security`, `data:customer`, `pii` 표지의 통과 조건 | #24 |
| 봇의 `data_scope`와 요청자 권한의 교집합 | #25 |
| 방 구성원 모두가 볼 수 있는지의 판정 | #26 |
| 공개로 바뀐 저장소의 옛 객체에서 표지를 떼는 일. 객체를 다시 읽을 때 떨어짐 | #21 |
| 지표와 경보 규칙. 이 작업은 경보에 쓸 로그 한 줄과 수까지 만듦 | #37 |
| `BotRun`, `Deploy`, `Endpoint`, `Alert`, `Incident`, `Doc`의 표지. 각 수집기가 정한 값을 그대로 씀 | 없음 |

## 정한 것

| 항목 | 정한 것 | 이유 |
|---|---|---|
| 접근 목록을 두는 곳 | 새 표 `repo_access`. 저장소마다 한 행이고 사람은 `person:<id>`의 배열 | 한 행을 바꾸는 것이 곧 목록 전체의 교체라 일부만 바뀐 상태가 생기지 않음. 링크 유형으로 두면 누가 어느 저장소를 보는지가 질의와 이력에 드러남 |
| 저장하는 식별자 | `Person`의 ID. GitHub 로그인은 저장하지 않음 | 로그인은 `pii`이고 퇴사하면 지우는 값임 |
| 쓰는 방법 | DB 함수 `save_repo_access()`만. 수집기 역할에 표의 쓰기 권한이 없음 | 늦게 읽은 목록만 받는 규칙을 DB가 지킴 |
| 출처 | REST `GET /repos/{owner}/{repo}/collaborators` | App에 필요한 권한이 문서에 있음(Metadata 읽기). GraphQL의 `collaborators`는 필요한 App 권한을 문서에서 찾지 못함 |
| 대상 | 설치가 볼 수 있는 저장소 전부. 공개 저장소도 읽음 | 비공개로 바뀐 직후에도 목록이 있고, 공개로 바뀐 저장소의 아직 표지가 남은 객체를 구성원이 계속 봄 |
| 주기 | 30분마다. 한 번은 28분 안에 끝남 | 회수부터 반영까지 많아야 30분 + 28분. 이슈의 1시간 주기로는 실행 시간만큼 1시간을 넘김 |
| 목록의 수명 | 24시간 | 동기화가 계속 실패해도 거둔 권한이 끝없이 남지 않음. 티켓 경보를 그날 처리한다는 전제임 |
| 실행하는 곳 | `collector` 프로세스 안의 워커와 Temporal 예약 `sync-access` | 배포할 프로세스와 외부 예약이 늘지 않음 |
| 공개의 확인 | `repo_access`와 `obj_repo`가 모두 공개라고 할 때만 공개 | 웹훅은 2분 안에, 웹훅을 놓쳐도 1시간 안에 비공개가 됨 |
| 빠진 표지의 보충 | 실행마다 DB 함수가 비공개 저장소의 옛 객체에 표지를 붙임. 떼지는 않음 | 닫힌 PR과 옛 커밋은 다시 읽히지 않아 권한이 있는 사람도 못 보게 됨 |
| 상위 팀 | 하위 팀의 구성원은 상위 팀의 표지도 통과 | `collector-idp.md`가 상위 그룹의 `members`에 하위 그룹의 사람을 적지 않아도 된다고 정함 |

## 표지의 계산

### 붙는 표지

| 저장소의 공개 범위 | 표지 |
|---|---|
| `public`(대소문자 무시) | 빈 목록 |
| `private`, `internal`, 빈 값, 모르는 값 | `repo:<저장소 node_id>` |

- `internal`은 회사의 엔터프라이즈 구성원에게 열려 있지만([문서](https://docs.github.com/en/enterprise-cloud@latest/repositories/creating-and-managing-repositories/about-repositories#about-internal-repositories)) 접근 목록에 있는 사람만 통과함. 목록에 다른 조직의 구성원이 들어오는지는 [미확인]

### 객체가 속한 저장소

| 객체 | 저장소를 아는 방법 |
|---|---|
| `Repo`, `PullRequest`, `Commit` | ID에 든 `node_id` |
| `CheckRun` | `check_for`의 커밋 ID |
| `Finding` | `finding_on`의 PR ID |
| `Issue` | `issue_in`의 저장소 |

- 링크가 없거나 둘 이상이면 알 수 없는 것으로 봄

### 표지가 빠진 비공개 객체의 거부

`markings_complete(object, markings)`가 참일 때만 다른 표지를 봄

| 순서 | 상황 | 결과 |
|---|---|---|
| 1 | `markings`가 NULL | 거짓 |
| 2 | 위 표에 없는 유형 | 참 |
| 3 | `repo:` 표지가 하나라도 있음 | 참 |
| 4 | Jira 이슈(`obj_issue.tracker`가 `jira`) | 참. 프로젝트마다 `public`이나 팀을 사람이 적음 |
| 5 | 저장소가 `fresh_repo_access`에서 공개이고, `obj_repo`에서도 공개이고 지워지지 않음 | 참 |
| 6 | 그 밖(비공개, 저장소를 모름, 24시간 안에 확인하지 못함) | 거짓 |

- 거짓인 객체는 구성원에게도 보이지 않음. 다음 실행이 표지를 붙이면 다시 보임
- 새 공개 저장소의 객체는 첫 실행까지 많아야 1시간 동안 보이지 않음

## `migrations/NNNN_repo_access.sql`

아래 그대로임. 번호는 구현할 때 main의 마지막 번호 다음으로 맞춤(지금은 0008). #12, #16, #18, #19의 열린 PR도 0006부터 번호를 쓰고 있음.

```sql
-- 저장소별 접근 목록과 사람의 표지. 규칙은 docs/design/markings.md
-- 함수의 본문은 글로 둠. BEGIN ATOMIC은 표의 OID에 묶여 obj_commit을 파티션 표로 바꾸면 옛 표를 읽음

CREATE TABLE repo_access (
    repo text PRIMARY KEY CONSTRAINT repo_access_repo_check CHECK (repo LIKE 'repo:_%'),
    visibility text NOT NULL CONSTRAINT repo_access_visibility_check CHECK (visibility IN ('public', 'internal', 'private')),
    readers text[] NOT NULL,
    read_at timestamptz NOT NULL
);
CREATE INDEX repo_access_readers_idx ON repo_access USING gin (readers);

-- 하루 안에 읽은 목록만 믿음. 더 오래된 것은 없는 것과 같음
CREATE VIEW fresh_repo_access AS
    SELECT repo, visibility, readers FROM repo_access WHERE read_at > now() - interval '24 hours';

-- 저장소 하나의 목록을 통째로 바꾸고 Person과 이어진 수를 돌려줌. 더 늦게 읽은 목록이 있으면 바꾸지 않고 NULL
-- 같은 로그인이 두 사람에게 있으면 누구인지 알 수 없어 뺌
CREATE FUNCTION save_repo_access(repo text, visibility text, logins text[], read_at timestamptz) RETURNS integer
LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    INSERT INTO public.repo_access AS a (repo, visibility, readers, read_at)
    SELECT $1, $2, coalesce(array_agg(p.id ORDER BY p.id), '{}'), least($4, clock_timestamp())
      FROM (SELECT min(id) AS id FROM public.obj_person
             WHERE deleted_at IS NULL AND lower(github_login) IN (SELECT lower(login) FROM unnest($3) AS login)
             GROUP BY lower(github_login) HAVING count(*) = 1) p
    ON CONFLICT (repo) DO UPDATE SET visibility = excluded.visibility, readers = excluded.readers, read_at = excluded.read_at
     WHERE a.read_at < excluded.read_at
    RETURNING cardinality(a.readers);
$$;

-- ID에 저장소가 든 객체의 저장소. 다른 객체면 NULL. 행마다 부르므로 질의에 펼쳐지게 SET과 하위 질의를 두지 않음
CREATE FUNCTION id_repo(object text) RETURNS text
LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE split_part($1, ':', 1)
        WHEN 'repo' THEN $1
        WHEN 'pr' THEN 'repo:' || split_part(substr($1, 4), '#', 1)
        WHEN 'commit' THEN 'repo:' || split_part(substr($1, 8), '@', 1)
    END;
$$;

-- 객체가 속한 저장소. 저장소에 속하지 않거나 알 수 없으면 NULL. 아래 함수들 안에서만 부름
CREATE FUNCTION object_repo(object text) RETURNS text
LANGUAGE sql STABLE AS $$
    SELECT CASE split_part($1, ':', 1)
        WHEN 'check_run' THEN (SELECT public.id_repo(min(to_id)) FROM public.link_check_for WHERE from_id = $1 HAVING count(*) = 1)
        WHEN 'finding' THEN (SELECT public.id_repo(min(to_id)) FROM public.link_finding_on WHERE from_id = $1 HAVING count(*) = 1)
        WHEN 'issue' THEN (SELECT min(to_id) FROM public.link_issue_in WHERE from_id = $1 HAVING count(*) = 1)
        ELSE public.id_repo($1)
    END;
$$;

-- 표지가 빠진 비공개 객체면 거짓. 공개라고 확인되지 않은 저장소는 비공개로 봄
CREATE FUNCTION markings_complete(object text, markings text[]) RETURNS boolean
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    SELECT CASE
        WHEN $2 IS NULL THEN false
        WHEN split_part($1, ':', 1) NOT IN ('repo', 'pr', 'commit', 'check_run', 'finding', 'issue') THEN true
        WHEN EXISTS (SELECT FROM unnest($2) AS marking WHERE starts_with(marking, 'repo:')) THEN true
        WHEN EXISTS (SELECT FROM public.obj_issue WHERE id = $1 AND tracker = 'jira') THEN true
        ELSE EXISTS (SELECT FROM public.fresh_repo_access a JOIN public.obj_repo r ON r.id = a.repo
                      WHERE a.repo = public.object_repo($1) AND a.visibility = 'public'
                        AND r.visibility = 'public' AND r.deleted_at IS NULL)
    END;
$$;

-- 사람이 통과하는 repo:와 team: 표지. 모르는 사람이나 퇴사자면 NULL
CREATE FUNCTION person_markings(person text) RETURNS text[]
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    WITH RECURSIVE team AS (
        SELECT t.id, t.parent FROM public.link_member_of m JOIN public.obj_team t ON t.id = m.to_id
         WHERE m.from_id = $1 AND t.deleted_at IS NULL
        UNION
        SELECT t.id, t.parent FROM team JOIN public.obj_team t ON t.id = team.parent WHERE t.deleted_at IS NULL
    )
    SELECT ARRAY(SELECT repo FROM public.fresh_repo_access WHERE readers @> ARRAY[$1] UNION ALL SELECT id FROM team ORDER BY 1)
      FROM public.obj_person WHERE id = $1 AND active AND deleted_at IS NULL;
$$;

-- 비공개인 저장소의 객체에 빠진 표지를 붙이고 붙인 수를 돌려줌. 표지를 떼지는 않음
CREATE FUNCTION mark_private_objects() RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    target name;
    marked bigint;
    total bigint := 0;
BEGIN
    FOREACH target IN ARRAY '{obj_repo,obj_pull_request,obj_commit,obj_check_run,obj_finding,obj_issue}'::name[] LOOP
        EXECUTE format($sql$
            WITH private AS MATERIALIZED (
                SELECT repo FROM public.repo_access WHERE visibility <> 'public'
                UNION SELECT id FROM public.obj_repo WHERE visibility IN ('private', 'internal')
            ), bare AS MATERIALIZED (
                SELECT id FROM public.%1$I WHERE NOT EXISTS (SELECT FROM unnest(markings) AS marking WHERE starts_with(marking, 'repo:'))
            ), missing AS MATERIALIZED (
                SELECT id, coalesce(public.id_repo(id), public.object_repo(id)) AS repo FROM bare WHERE EXISTS (SELECT FROM private)
            )
            UPDATE public.%1$I o SET markings = o.markings || m.repo
              FROM missing m JOIN private p ON p.repo = m.repo
             WHERE o.id = m.id AND NOT EXISTS (SELECT FROM unnest(o.markings) AS marking WHERE starts_with(marking, 'repo:'))$sql$, target);
        GET DIAGNOSTICS marked = ROW_COUNT;
        total := total + marked;
    END LOOP;
    RETURN total;
END $$;

REVOKE ALL ON FUNCTION save_repo_access(text, text, text[], timestamptz), id_repo(text), object_repo(text),
    markings_complete(text, text[]), person_markings(text), mark_private_objects() FROM PUBLIC;
GRANT SELECT (repo, read_at) ON repo_access TO ontology_sync_github;
GRANT EXECUTE ON FUNCTION save_repo_access(text, text, text[], timestamptz), mark_private_objects() TO ontology_sync_github;
GRANT EXECUTE ON FUNCTION markings_complete(text, text[]), person_markings(text) TO ontology_api;
```

- `sql/grants.sql`은 바뀌지 않음. 권한은 위 파일에만 있고, 정의에서 만드는 권한 SQL은 이 표를 건드리지 않음
- 함수의 본문을 글로 둔 이유: `BEGIN ATOMIC`은 정의할 때 해석되고 표와의 의존성을 기록함([문서](https://www.postgresql.org/docs/18/sql-createfunction.html)). #12가 `obj_commit`의 이름을 바꿔 파티션 표로 만들면 옛 표를 계속 가리킴
- `person_markings`의 `UNION`은 이미 나온 행을 버리므로 상위 팀이 서로를 가리켜도 끝남
- `mark_private_objects`는 이력 트리거를 지나므로 표지가 붙은 것이 객체의 이력에 남음. 쓰는 쪽이 다른 `Issue`와 `Finding`도 고치므로 표 소유자 권한으로 실행함
- 표지를 붙인 직후에 옛 응답이 빈 표지로 덮어도 `markings_complete`가 거부하고 다음 실행이 다시 붙임

| 함수 | 부르는 역할 | 돌려주는 값 |
|---|---|---|
| `save_repo_access(repo, visibility, logins, read_at)` | `ontology_sync_github` | 이어진 사람의 수. 더 늦게 읽은 목록이 이미 있으면 NULL |
| `mark_private_objects()` | `ontology_sync_github` | 표지를 붙인 객체의 수 |
| `markings_complete(object, markings)` | `ontology_api` | 참, 거짓. NULL은 없음 |
| `person_markings(person)` | `ontology_api` | 통과하는 `repo:`·`team:` 표지. 모르는 사람, 비활성, 가명 처리한 사람은 NULL |
| `id_repo(object)`, `object_repo(object)` | 없음 | 위 함수들이 안에서 부름 |

- `repo_access`의 `readers`는 어느 서비스 역할도 읽지 못함. `ontology_sync_github`는 `repo`와 `read_at`만 읽음

## Go 공개 인터페이스

`authz/markings.go`. 다른 패키지를 부르지 않음

```go
// Package authz는 객체의 표지를 정함. 통과 판정은 DB 함수가 함. 규칙은 docs/design/markings.md에 있음.
package authz

// RepoMarkings는 저장소에 딸린 객체의 표지. visibility가 public일 때만 빈 목록이고 빈 값과 모르는 값은 비공개로 봄.
// repo가 repo:<node_id> 모양이 아니면 nil. core.Store.Write는 nil을 거부함.
func RepoMarkings(repo, visibility string) []string
```

- `collect/github/github.go`의 `repository.snapshot`이 이 함수를 부름. 만들어지는 표지는 지금과 같음

`collect/github/access.go`

```go
// Repo는 설치가 볼 수 있는 저장소 하나.
type Repo struct {
	ID         string // repo:<node_id>
	FullName   string // API 주소에만 씀. 로그, 오류, Temporal 기록에 남기지 않음
	Visibility string // public, internal, private
}

// Repos는 설치가 볼 수 있는 저장소 전부. 끝까지 읽지 못하면 nil과 오류.
func (s *Source) Repos(ctx context.Context) ([]Repo, error)

// Readers는 저장소를 읽을 수 있는 계정의 로그인 전부. 끝까지 읽지 못하면 nil과 오류.
func (s *Source) Readers(ctx context.Context, repo Repo) ([]string, error)
```

- `Repos`는 `/installation/repositories?per_page=100`. `Visibility`는 응답의 `visibility`가 `public`이고 `private`이 `false`일 때만 `public`, `visibility`가 `internal`이면 `internal`, 나머지는 필드가 없을 때도 `private`
- `Readers`는 `/repos/<FullName>/collaborators?affiliation=all&per_page=100`. `permissions.pull`이 `true`인 계정만 돌려줌. `permissions`가 없으면 뺌
- 쪽 나눔, 토큰, 속도 제한은 지금 있는 `pages`와 `client`를 씀

`collect/access/access.go`

```go
// Package access는 저장소마다 읽을 수 있는 사람의 목록을 GitHub과 맞춤. 규칙은 docs/design/markings.md에 있음.
package access

// Source는 접근 목록의 출처. *github.Source가 구현함.
type Source interface {
	Repos(context.Context) ([]github.Repo, error)
	Readers(context.Context, github.Repo) ([]string, error)
}

// Report는 실행 한 번의 결과. Temporal 기록에 남으므로 수만 둠.
type Report struct {
	Repos    int   // 설치가 볼 수 있는 저장소
	Failed   int   // 목록을 바꾸지 못한 저장소. 저장된 목록이 그대로 남음
	Unlinked int   // Person과 이어지지 않은 계정. 저장소마다 셈
	Marked   int64 // 빠진 표지를 붙인 객체
	Stale    int64 // 1시간 넘게 맞추지 못한 저장소
}

// Sync는 모든 저장소의 목록을 한 번 맞춤. 저장소 하나의 실패는 Report에 세고, 저장소의 목록이나 DB를 쓰지 못하면 오류.
// 오류여도 Report의 Stale은 채움. DB에 닿지 못하면 0.
func Sync(ctx context.Context, db core.DB, source Source, log *slog.Logger) (Report, error)
```

`collect/access/schedule.go`

```go
// ID는 예약, 워크플로, task queue의 이름.
const ID = "sync-access"

// Run은 예약을 만들고 워커를 띄움. ctx가 끝나면 nil, 워커가 멈추면 오류.
func Run(ctx context.Context, c client.Client, db core.DB, source Source, log *slog.Logger) error
```

- `Sync`는 DB를 부르는 부분을 내부 인터페이스 `store`로 나눠 단위 테스트를 DB 없이 실행함

```go
type store interface {
	readAt(ctx context.Context) (map[string]time.Time, error)  // repo_access의 repo와 read_at
	now(ctx context.Context) (time.Time, error)                // DB의 시각
	save(ctx context.Context, repo github.Repo, logins []string, at time.Time) (linked int, err error)
	mark(ctx context.Context) (int64, error)
	stale(ctx context.Context) (int64, error)
}
```

- DB의 문장은 모두 트랜잭션 안에서 `SET LOCAL ROLE ontology_sync_github` 뒤에 실행함
- `save_repo_access`가 NULL을 돌려주면 이미 더 새 목록이 있는 것이라 성공으로 세고 `Unlinked`에는 더하지 않음

## `Sync`의 순서

1. `Repos`로 저장소를 모두 읽음. 실패하면 5로 감
2. `read_at`이 없는 저장소, 오래된 저장소 순서로 놓음. 중간에 끊겨도 다음 실행이 밀린 저장소부터 읽음
3. 저장소마다 `now`를 읽고, `Readers`를 부르고, 성공했을 때만 `save`. 한 번에 하나씩
4. 실패한 저장소는 나머지를 끝낸 뒤 한 번 더 읽음. 그래도 실패하면 `Failed`
5. `mark`와 `stale`. 앞에서 실패한 것이 있어도 실행함

- `core.RetryAfterError`면 그 시간만큼 기다린 뒤 같은 요청을 다시 함. 실패로 세지 않음
- 1~4에는 20분의 기한을 둠. 기한이 지나거나 기다릴 시간이 기한을 넘으면 읽기를 멈추고 남은 저장소를 `Failed`에 셈
- 부모 `ctx`가 취소되면 5를 하지 않고 그 오류를 돌려줌

`stale`의 질의

```sql
SELECT count(*) FROM obj_repo r LEFT JOIN repo_access a ON a.repo = r.id
 WHERE r.deleted_at IS NULL AND coalesce(a.read_at, r.valid_from) < now() - interval '1 hour';
```

- 목록이 한 번도 없는 저장소는 `obj_repo`의 행이 마지막으로 바뀐 때부터 셈. 새 저장소가 곧바로 경보가 되지 않음

## 예약과 시간

| 항목 | 값 |
|---|---|
| 예약의 간격 | 30분. 처음 만들 때 바로 한 번 실행(`TriggerImmediately`) |
| 겹침 | `SCHEDULE_OVERLAP_POLICY_SKIP` |
| `CatchupWindow` | 30분. 기본값은 1년이라([`ScheduleOptions`](https://pkg.go.dev/go.temporal.io/sdk/client#ScheduleOptions)) Temporal이 멈췄던 동안의 실행까지 뒤늦게 시작함 |
| 읽기의 기한 | 20분 |
| 활동 `StartToCloseTimeout` | 25분 |
| 활동 `ScheduleToCloseTimeout` | 28분. 오류면 1분까지 늘어나는 간격으로 이 안에서 재시도 |
| 활동 `HeartbeatTimeout` | 1분. 실행하는 동안 15초마다 보냄. 배포로 워커가 죽으면 1분 뒤 다른 워커가 이어 받음 |

- 예약이 이미 있으면 간격과 실행할 것을 지금 코드에 맞추고, 사람이 멈춘 상태는 그대로 둠. #12의 `retention.EnsureSchedule`과 같은 동작임
- 워크플로 `sync-access`는 활동 `Sync` 하나를 실행하고 `Report`를 돌려줌
- 회수가 반영되는 시간: 앞 실행이 읽은 직후에 거둔 권한은 30분 안에 시작하고 28분 안에 끝나는 다음 실행이 반영함. 그 저장소를 읽는 데 성공한 경우이고, 한 번 실패할 때마다 30분씩 늘어남
- 호출 수: 저장소마다 협력자 100명에 1번. 저장소 1,000개에 300명씩이면 한 번에 3,000번, 1시간에 6,000번. 설치의 한도는 1시간 5,000번에서 시작해 저장소와 사용자가 늘면 12,500번까지, Enterprise Cloud 조직이면 15,000번([문서](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api#primary-rate-limit-for-github-app-installations))

## 명령

```sh
go run ./cmd/collector           # inbox 수집과 함께 예약과 워커를 띄움
go run ./cmd/collector access    # 한 번 맞추고 끝남. 첫 설치와 급한 회수에 씀
```

- 설정은 지금 있는 `ONTOLOGY_DATABASE_URL`과 `GITHUB_APP_*`. 새 환경 변수는 없음
- `collector`는 만든 수집기 가운데 `access.Source`인 것이 있을 때 `access.Run`을 `core.Run`과 함께 실행함. 한쪽이 끝나면 다른 쪽을 멈추고 둘 다 끝난 뒤 오류를 돌려줌(`together`)
- 예약 실행과 명령이 겹쳐도 늦게 읽은 목록이 남음

| `collector access`의 종료 코드 | 때 |
|---|---|
| 0 | 모두 맞춤 |
| 1 | `Failed`나 `Stale`이 0보다 큼 |
| 2 | 잘못된 인자 |
| 3 | 설정이 틀림, 저장소의 목록이나 DB를 읽고 쓰지 못함 |

로그

| 문구 | 등급 | 함께 적는 것 |
|---|---|---|
| `접근 목록을 맞춤` | 정보 | `Report`의 수 다섯 |
| `저장소의 접근 목록을 바꾸지 못함` | 오류 | 저장소 ID(`repo:<node_id>`), 오류 |
| `경보 access: 1시간 넘게 맞추지 못한 저장소가 있음` | 오류 | `Stale`. 0이면 찍지 않음 |

- 오류로 끝난 활동이 재시도하면 경보 줄도 다시 찍힘
- 1시간은 연속 두 번의 실패와 같음(`architecture.md` 「온콜 경보」의 「권한 표지 동기화 실패」)
- 로그인, 저장소 이름, 사람의 ID는 로그와 오류에 적지 않음

## 오류와 실패 때 동작

| 상황 | 저장된 목록 | 결과 |
|---|---|---|
| 저장소 하나의 403, 404, 5xx, 시간 초과, 깨진 응답 | 그대로 | 한 번 더 읽고 `Failed` |
| 협력자 목록의 둘째 쪽부터 실패 | 그대로. 읽은 데까지도 쓰지 않음 | 위와 같음 |
| 속도 제한 | 그대로 | 기다렸다가 다시 읽음. 기한을 넘으면 `Failed` |
| 저장소의 목록을 끝까지 읽지 못함, 토큰 발급 실패, 읽기가 아닌 권한이 있는 설치 | 모두 그대로 | 오류. 활동 재시도 |
| DB에 쓰지 못함 | 그대로 | 저장소의 실패로 셈. `mark`나 `stale`도 실패하면 오류 |
| 협력자가 비어 있는 성공 응답 | 빈 목록으로 바뀜 | 좁아지는 쪽이라 받아들임. 다음 실행이 고침 |
| 로그인과 이어진 `Person`이 없거나 둘 이상 | 그 사람만 빠짐 | `Unlinked` |
| 저장소가 목록에서 없어짐(삭제, 설치에서 뺌) | 그대로. 24시간 뒤 통하지 않음 | `obj_repo`가 지워진 것으로 적힐 때까지 `Stale` |
| 24시간 넘게 갱신하지 못함 | 행은 남지만 통하지 않음 | 그 저장소의 객체를 아무도 못 봄. 공개 저장소의 표지 없는 객체도 같음 |
| 더 늦게 읽은 목록이 이미 있음 | 그대로 | 성공 |

- 실패가 목록을 넓히는 경로가 없음. 목록은 끝까지 읽은 응답 하나로만 바뀜

## 뒤 작업이 지킬 것

#24가 객체 하나를 읽는 조건. `$1`은 사람의 ID이고 표지 목록 `$2`는 #24가 역할에서 더하는 표지(`security` 등)

```sql
WHERE (SELECT person_markings($1)) IS NOT NULL
  AND markings_complete(o.id, o.markings)
  AND o.markings <@ (SELECT person_markings($1) || $2::text[])
```

- 첫 조건을 빼면 안 됨. `NULL || 배열`은 그 배열이라 모르는 사람이 표지 없는 객체를 보게 됨
- 이력을 읽을 때도 지금 행의 표지로 판단함. 옛 이력에는 비공개로 바뀌기 전의 빈 표지가 남아 있음. 지금 행이 없으면 거부
- 함수들은 표 소유자 권한으로 `obj_repo`, `obj_issue`, `obj_person`, `obj_team`과 링크를 읽음. 표 소유자는 RLS를 받지 않지만 `FORCE ROW LEVEL SECURITY`를 켜면 받음([문서](https://www.postgresql.org/docs/18/ddl-rowsecurity.html)). 정책 안에서 이 함수를 부르면서 `FORCE`를 켜면 정책이 자기 자신을 부르게 되므로 #24가 둘 가운데 하나를 고름
- 봇, 서비스, 팀에는 `person_markings`를 쓰지 않음. 봇은 #25가 정함
- 저장소에 딸린 새 객체 유형을 만들면 `object_repo`, `markings_complete`, `mark_private_objects`의 유형 목록에 더함
- #26은 방 구성원마다 위 조건을 봄

## 고칠 파일

| 파일 | 바꾸는 것 |
|---|---|
| `migrations/NNNN_repo_access.sql` | 새 파일. 위 SQL 그대로 |
| `authz/markings.go`, `authz/markings_test.go` | 새 파일. `RepoMarkings`와 단위 테스트 |
| `authz/postgres_test.go` | 새 파일. `integration` 태그. DB 함수의 테스트 |
| `collect/github/access.go`, `collect/github/access_test.go` | 새 파일. `Repo`, `Repos`, `Readers`와 테스트 |
| `collect/github/testdata/list-collaborators.http` | 새 파일. GitHub 문서의 예시 응답에서 읽는 필드만 남김 |
| `collect/github/github.go` | `repository.snapshot`이 `authz.RepoMarkings`를 부름 |
| `collect/access/access.go`, `collect/access/schedule.go` | 새 파일. 위 인터페이스 |
| `collect/access/access_test.go`, `collect/access/postgres_test.go` | 새 파일. 뒤의 것은 `integration` 태그 |
| `cmd/collector/access.go`, `cmd/collector/access_test.go` | 새 파일. `commands["access"]`, `together`, 종료 코드 |
| `cmd/collector/main.go` | `collect`의 마지막이 `core.Run`과 `access.Run`을 `together`로 실행 |
| `store/postgres_test.go` | `역할별_권한`의 원하는 목록에 `ontology_sync_github`의 `SELECT` 둘(`repo_access`의 `repo`, `read_at`). 다른 단언은 그대로 |
| `.github/workflows/ci.yml` | `migrate` 작업의 `go test` 경로에 `./authz/...` |
| `docs/design/markings.md` | 새 파일. 「표지의 계산」, 「예약과 시간」, 「오류와 실패 때 동작」, 「뒤 작업이 지킬 것」, 테스트 표를 구현한 결과로 옮김 |
| `docs/design/architecture.md` | 표지 표의 `repo:<id>`(30분마다, 24시간의 수명)와 `team:<slug>`(하위 팀 포함) 줄, 「권한 표지 동기화 실패」 경보의 조건(1시간 넘게 맞추지 못한 저장소) |
| `docs/design/collect-github.md` | 「GitHub App」의 Metadata 줄에 협력자, 「재대조」의 비공개로 바꾼 저장소 줄(표지를 붙이는 일은 이 작업, 떼는 일은 #21) |
| `docs/design/collector.md` | 「설정」 앞에 `sync-access` 예약과 `collector access` |
| `docs/design/object-store.md` | 파일 표에 새 마이그레이션, 권한 표의 `ontology_api`와 `ontology_sync_<수집기>` 줄 |
| `README.md` | 「수집기」 절에 `collector access`, 「검사」 절의 `migrate` 작업에 `authz`와 `collect/access` |

- 새 의존성은 없음
- `sql/grants.sql`, `store/objects.go`, `types/`, `links/`, `internal/pgtest/`, `tools/compat/`는 고치지 않음

다른 작업과 겹치는 파일

| 파일 | 다른 작업 | 나누는 방법 |
|---|---|---|
| `cmd/collector/main.go` | #18, #19, #20, #16, #21 | 이 작업은 `collect`의 마지막 `return`과 그 위의 수집기 고르기만 바꿈. 하위 명령은 `commands`에 더함 |
| `store/postgres_test.go` | #12, #18, #19 | 원하는 목록에 자기 표의 줄만 더함 |
| `.github/workflows/ci.yml`, `README.md`의 같은 줄 | #12 | 먼저 병합된 경로를 모두 남기고 자기 경로를 더함 |
| `collect/issue/github.go` | #16 | 같은 규칙(`PUBLIC`이 아니면 `repo:`)을 스스로 가짐. 구현할 때 main에 있으면 그 줄을 `authz.RepoMarkings` 호출로 바꾸고, 없으면 고치지 않음 |
| `collect/github/list.go` | #21 | 이 작업은 고치지 않음 |

## 테스트

`authz/markings_test.go`

- `TestRepoMarkings`: `PUBLIC`과 `public`은 빈 목록이고 nil이 아님. `PRIVATE`, `INTERNAL`, 빈 값, `secret`은 `repo:` 표지. 저장소 ID가 비었거나 `pr:`로 시작하면 nil

`collect/github/access_test.go`. 가짜 전송은 지금 있는 `fakeGitHub`

- `TestRepos`: 공개, 비공개, 내부, `visibility`가 없는 저장소, `visibility`는 `public`인데 `private`이 `true`인 저장소의 공개 범위
- `TestReaders`: 두 쪽을 이어 읽고 `pull`이 `false`이거나 `permissions`가 없는 계정을 뺌
- `TestReaders_BrokenPage`: 둘째 쪽이 502거나 다른 서버를 가리키면 nil과 오류. 오류의 글에 저장소 이름과 로그인이 없음

`collect/access/access_test.go`. 가짜 `store`와 가짜 `Source`. 기다림은 `testing/synctest`로 잼

| 테스트 | 하는 일 |
|---|---|
| `TestSync_FailureKeepsList` | 저장소 셋 중 하나가 계속 실패함. 그 저장소의 `save`가 불리지 않고 나머지 둘은 저장됨. `Failed` 1 |
| `TestSync_SecondTry` | 처음만 실패한 저장소가 같은 실행에서 저장됨 |
| `TestSync_OldestFirst` | 읽은 적 없는 저장소, 오래된 저장소 순서로 부름 |
| `TestSync_RateLimit` | `RetryAfterError` 뒤에 정한 시간만큼 기다려 성공. 기한을 넘는 대기는 바로 멈추고 `mark`와 `stale`을 실행함 |
| `TestSync_ReposFailure` | 오류를 돌려주고 `save`는 0번, `mark`와 `stale`은 1번 |
| `TestSync_ReadBeforeFetch` | `save`가 받은 시각이 `Readers`를 부르기 전에 잰 값 |
| `TestSync_LogsNoNames` | 실패한 실행의 로그에 저장소 이름과 로그인이 없음 |
| `TestLimits_FitHour` | 간격 + `ScheduleToCloseTimeout`이 1시간 이하이고, 읽기의 기한 < `StartToCloseTimeout` < `ScheduleToCloseTimeout` < 간격 |

`collect/access/postgres_test.go`의 `TestPostgres` 아래. DB는 `pgtest.Deploy`가 만들고 쓰기는 `ontology_sync`, 판정은 `ontology_api`로 접속해서 함

| 하위 테스트 | 하는 일 |
|---|---|
| `권한_회수` | 두 사람이 비공개 저장소를 보다가 한 사람을 출처에서 뺌. 다음 `Sync` 뒤에 그 사람의 `person_markings`에만 표지가 없음 |
| `실패하면_그대로` | 출처에 사람을 더하고 뺀 뒤 실패하게 만듦. `Sync` 뒤에도 표지가 앞과 같음. 더한 사람도 통과하지 못함 |
| `늦게_온_목록` | 더 일찍 읽은 넓은 목록을 나중에 저장해도 바뀌지 않음 |
| `만료` | `read_at`을 25시간 전으로 바꾸면 구성원도 통과하지 못하고 `Stale`에 셈 |
| `공개에서_비공개로` | `obj_repo`는 공개로 남아 있고(놓친 웹훅) 출처만 비공개로 바뀜. `Sync` 뒤에 표지 없던 `Repo`, `PullRequest`, `Commit`, `CheckRun`, `Finding`, `Issue`에 표지가 있고, 공개 저장소의 객체는 그대로임. 한 번 더 부르면 `Marked` 0 |
| `로그인` | 대소문자가 달라도 이어짐. 같은 로그인이 둘이면 둘 다 빠지고 `Unlinked`에 셈 |
| `권한` | `ontology_api`의 `repo_access` 읽기와 `save_repo_access`, `ontology_sync_issue`의 두 함수, `ontology_sync_github`의 `readers` 읽기와 표의 직접 쓰기가 거부됨 |
| `예약` | Temporal 개발 서버에서 `Run`을 두 번 띄움. 예약 하나가 30분 간격이고 첫 실행이 바로 끝남. 사람이 멈춘 예약은 다시 띄워도 멈춰 있음 |

`authz/postgres_test.go`의 `TestPostgres` 아래

| 하위 테스트 | 하는 일 |
|---|---|
| `표지_없는_비공개_객체` | 여섯 유형마다 빈 표지의 객체를 비공개 저장소에 두면 거짓, 표지를 붙이면 참, 공개 저장소에 두면 참 |
| `모르면_비공개` | 접근 목록이 없는 저장소, `obj_repo`가 없는 저장소, 지운 저장소, 두 출처의 공개 범위가 다른 저장소, 링크가 없거나 둘인 `CheckRun`, 24시간이 지난 목록에서 모두 거짓 |
| `Jira_이슈` | 빈 표지의 Jira 이슈는 참, 링크가 없는 GitHub 이슈는 거짓 |
| `팀` | 하위 팀의 구성원이 상위 팀을 통과하고 반대는 아님. 서로 상위인 두 팀에서도 끝남. 지운 팀은 빠짐 |
| `모르는_사람` | 없는 사람, 비활성, `active`가 빈 사람, 가명 처리한 사람은 NULL. 가명 처리한 사람은 목록에 ID가 남아 있어도 같음 |

`cmd/collector/access_test.go`

- `TestRunAccess_RejectsBadSetup`: 모르는 인자는 2, 빈 설정과 닿지 않는 DB는 3. 출력에 비밀번호가 없음
- `TestAccessExitCode`: `Failed`나 `Stale`이 있으면 1, 없으면 0
- `TestTogether`: 한쪽이 오류로 끝나면 다른 쪽의 `ctx`가 취소되고 둘 다 끝난 뒤 그 오류가 돌아옴

안전장치를 빼면 실패해야 하는 테스트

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

이슈 완료 조건과 대응

| 조건 | 테스트 |
|---|---|
| 권한 회수가 1시간 안에 반영됨 | `권한_회수`(다음 실행이 반영함)와 `TestLimits_FitHour`(다음 실행이 1시간 안에 끝남), `예약`(간격이 실제 예약에 들어감) |

## 검증 명령

```sh
test -z "$(gofmt -l .)" && go vet ./... && golangci-lint run --build-tags=integration ./...
go test -race ./authz/... ./collect/access/...
go test -race ./...
go run ./cmd/migrate-gen -check -base origin/main
go run ./cmd/grants-gen | diff - sql/grants.sql
go test -p 1 -count=1 -tags integration ./store/... ./authz/... ./collect/...   # 버려도 되는 Postgres 18. PG* 환경 변수
tools/compat/run.sh                                                             # docker가 필요함
```

## 설계할 때 실행해 본 것

위 SQL을 main의 마이그레이션 다음에 적용한 PostgreSQL 18.7에서 확인함. Go 코드는 만들지 않음.

- 저장, 늦게 온 목록의 거부, 여섯 유형의 거부와 표지 보충, 24시간 만료, 서로 상위인 팀, 퇴사자, 권한 거부가 위에 적은 대로 나옴
- 이 저장소의 `store`, `actionlog`, `collect`의 DB 테스트가 통과함. `역할별_권한`만 위에 적은 두 줄 때문에 실패함
- 호환 CI의 이전 버전(a8bdadf)의 `store` 테스트가 `run.sh`와 같은 제외 목록으로 통과함
- #12의 열린 PR의 마이그레이션 다음에 적용해도 같은 결과가 나옴. `obj_commit`이 파티션 표여도 됨

| 잰 것(개발용 맥 한 대, 다른 작업과 함께 실행) | 시간 |
|---|---|
| `person_markings`: 저장소 2,000개, 목록마다 300명 | 2ms |
| `mark_private_objects`: 커밋 100만 개에 모두 표지가 있음 | 2.2초 |
| `mark_private_objects`: 커밋 100만 개에 모두 표지가 없고 500개에 붙임 | 6.1초 |
| `markings_complete`: 표지가 없는 커밋 1만 개 | 0.8초 |

- 마지막 줄은 질의 하나의 상한인 1만 객체에 해당함. 결과가 모두 공개 저장소의 것일 때의 값이고, #24가 저장소마다 한 번만 확인하도록 조인으로 바꿀 수 있음

## 한계

- 목록을 읽은 뒤 저장소의 이름이 바뀌고 그 이름을 다른 저장소가 쓰면, 읽는 순간의 이름으로 다른 저장소의 협력자가 저장될 수 있음. 다음 실행이 고침. REST에는 `node_id`로 협력자를 읽는 문서화된 경로가 없음
- `Person`의 `github_login`으로 잇기 때문에 IdP의 로그인이 틀리면 그 사람이 빠지거나 다른 사람과 이어짐
- 설치 하나만 봄. 다른 조직의 저장소, 이슈 수집기에만 적힌 저장소는 목록이 생기지 않아 표지 없는 객체가 거부되고 `Stale`에 셈
- 공개로 바뀐 저장소의 옛 객체는 다시 읽을 때까지 목록에 있는 사람만 봄
- 설치에서 없어진 저장소의 `repo_access` 행은 지우지 않음. 24시간 뒤에는 효력이 없고 `person:<id>` 키만 남음

## 확인하지 못한 것

- 실제 GitHub App으로 부른 결과. 권한 문서는 협력자 목록에 Metadata 읽기면 된다고 적었는데([GitHub Apps의 권한](https://docs.github.com/en/rest/authentication/permissions-required-for-github-apps#repository-permissions-for-metadata)) 엔드포인트 문서는 저장소의 쓰기 권한과 조직 구성원일 것을 요구함([문서](https://docs.github.com/en/rest/collaborators/collaborators#list-repository-collaborators)). 뒤의 조건이 App에도 걸리면 모든 저장소가 `Failed`가 되고 24시간 뒤 아무도 보지 못함
- `affiliation=all`은 「인증한 쪽이 볼 수 있는 협력자」임. 조직의 Members 읽기 권한이 없는 App에게 비공개 구성원이 빠지는지 [미확인]. 빠지면 좁아지는 쪽임. App에 Members 읽기를 더해도 지금 코드의 읽기 전용 검사를 통과함
- 실제 저장소 수에서 한 번 실행하는 시간. 20분을 넘으면 오래된 저장소부터 나눠 읽게 되고 `Stale`로 드러남(#39)
