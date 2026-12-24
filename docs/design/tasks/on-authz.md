# 주체·역할 판단과 행 보안 계약

이슈 #24의 구현 계약임. 구현 작업은 이 문서의 SQL, 이름, 오류의 처리를 그대로 따름.
배경은 ADR-0003 「권한」, `docs/design/architecture.md` 「권한」, `docs/design/markings.md` 「뒤 작업이 지킬 것」에 있음.
기준 코드는 main ce92c6f.

## 목표

- 요청마다 주체 하나를 정하고, 주체가 통과하는 표지와 역할을 `authz` 한 곳에서 계산함
- 객체는 모든 표지를 통과할 때만 보임. 모르는 주체에게는 표지 없는 객체도 보이지 않음
- API의 거름을 빠뜨리거나 `ontology_api`로 직접 질의해도 Postgres 행 보안(RLS)이 같은 규칙으로 거름
- 가림 표지가 붙은 속성(`Person`의 도구 ID)은 그 표지를 통과할 때만 읽힘
- bot-approval#14가 부를 역할 확인 API의 형식을 정함

## 범위 밖

| 항목 | 맡는 이슈 |
|---|---|
| 봇 토큰의 검증, 요청자와 봇 범위의 교집합, 예약 실행의 `team:` 주체 | #25 |
| 방 구성원 모두가 볼 수 있는지의 판정 | #26 |
| 질의 API, API 서버의 실행 파일과 설정 읽기 | #27 |
| 제안 API. 제안과 승인의 쓰기 | #31 |
| 지표 `ontology_authz_denied_total` | #37 |
| 실제 IdP 그룹과 역할의 대응표 | #3 |
| 클릭할 때 이 API를 부르고 `role_at_decision`을 적는 일 | bot-approval#14 |
| 사람의 SSO(OIDC) 토큰 검증. 이 작업은 이미 확인된 `person:<id>`를 받음 | 없음. IdP가 정해진 뒤 이슈가 필요함 |

## 정한 것

| 항목 | 정한 것 | 이유 |
|---|---|---|
| 판단의 겹 | API가 질의에 `Subject.Filter`를 넣고, 같은 조건의 정책이 한 번 더 거름 | 한쪽의 실수가 바로 노출이 되지 않음 |
| 정책이 믿는 값 | 주체의 ID와 역할 표지 셋만. `repo:`와 `team:`은 DB가 다시 계산함 | API가 틀린 표지 목록을 넘겨도 저장소와 팀의 경계는 지켜짐 |
| 주체를 넘기는 방법 | `set_config(이름, 값, true)`. 트랜잭션이 끝나면 사라짐([문서](https://www.postgresql.org/docs/18/functions-admin.html)) | 연결 풀이 연결을 다시 쓰고, PgBouncer의 transaction 모드는 세션의 `SET`을 지원하지 않음([문서](https://www.pgbouncer.org/features.html)) |
| `FORCE ROW LEVEL SECURITY` | 켜지 않음. 대신 `As`가 `row_security_active()`로 소유자와 superuser의 접속을 거부함 | 트리거, 표지 함수, 가명 처리가 표 소유자 권한으로 돌고 정책이 그 함수를 부름. 켜면 정책이 자기 자신을 부름 |
| `ontology_analyst` | 표지가 없는 객체만. 가림 열과 이력은 못 읽음 | 로그인 하나를 여럿이 씀. 스스로 적은 주체를 믿을 근거가 없음 |
| 속성 단위 가림 | 열의 `SELECT`를 거두고 함수 `person_accounts()`로만 돌려줌 | 행 보안은 열을 가리지 못함 |
| 이력 | 표의 `SELECT`를 거두고 함수 `object_history()`로만 돌려줌. 지금 행의 표지로 판단함 | 이력 표에 정책을 걸면 `state->>'id'`의 인덱스를 쓰지 못함(「설계할 때 실행해 본 것」) |
| 링크 | 양 끝 객체가 모두 보일 때만 보임 | 링크의 ID에 비공개 저장소의 ID가 들어 있음 |
| 역할의 대응 | JSON 파일. 역할과 표지마다 `team:<slug>` 목록. 모든 이름을 적어야 함 | 빠뜨린 역할이 조용히 비지 않음. 로컬은 고정 그룹을 적은 파일을 씀 |
| 정책을 만드는 곳 | `cmd/grants-gen`이 권한과 함께 만듦 | 새 객체 유형이 정책 없이 생기지 않음. 정책이 없는 표는 모두 거부됨([문서](https://www.postgresql.org/docs/18/ddl-rowsecurity.html)) |

## 주체와 역할

| 주체 | 통과하는 표지 | 받는 곳 |
|---|---|---|
| `person:<id>` | `person_markings()`의 `repo:`·`team:`, 설정에서 온 `security`·`data:customer`·`pii` | `Decider.As`, 정책 |
| `svc:reconcile-ops` | `security` | 정책만. `Decider.As`는 거부함 |
| 그 밖(`bot:`, `team:`, 빈 값, 모르는 사람, 퇴사자) | 없음. 아무 행도 보이지 않음 | #25가 봇과 팀을 `subject_markings()`에 더함 |

| 역할 | 가지는 조건 |
|---|---|
| `admin`, `analyst`, `oncall`, `ontology-editor`, `release-approver`, `security-approver`, `security-oncall` | 설정의 그룹 가운데 하나의 구성원. 하위 팀의 구성원도 포함 |
| `member` | 물어본 팀이나 그 하위 팀의 구성원. 설정에 적지 않음 |
| `viewer` | 아는 사람이면 모두. 물어볼 수 없음 |

- 팀을 함께 물으면 역할이 있고 그 팀의 구성원이기도 해야 참
- 역할은 객체를 보는 권한을 넓히지 않음. `admin`도 표지를 통과하지 못하면 보지 못함
- 화면과 응답은 「없음」과 「볼 수 없음」을 구분하지 않음

### 역할 설정 `authz_roles.v1`

```json
{
  "api_version": "authz_roles.v1",
  "roles": {
    "admin": ["team:platform-admins"],
    "analyst": [],
    "oncall": ["team:oncall"],
    "ontology-editor": ["team:platform"],
    "release-approver": ["team:release"],
    "security-approver": ["team:security"],
    "security-oncall": ["team:security"]
  },
  "markings": {
    "security": ["team:security"],
    "data:customer": [],
    "pii": ["team:platform-admins"]
  }
}
```

- 아무에게도 주지 않으면 `[]`를 적음. 이름이 빠지거나 `null`이면 오류
- 그룹의 이름은 예시임. 실제 대응은 #3이 정함
- DB에 없는 팀을 적으면 그 역할은 아무도 갖지 못함

## `migrations/NNNN_row_security.sql`

아래 그대로임. 번호는 구현할 때 main의 마지막 번호 다음으로 맞춤(지금은 0015).
권한 SQL이 이 파일의 함수를 부르므로 `NNNN_grants.sql`은 반드시 다음 번호임(지금은 0016).

```sql
-- 행 보안. 주체가 통과하는 표지로 행을 거름. 규칙은 docs/design/authz.md

-- 주체가 통과하는 표지. 역할에서 오는 표지는 뺌. 모르는 주체면 NULL
-- 서비스는 여기 적은 것만 앎. 역할 설정을 거치지 않으므로 표지도 여기서 정함
CREATE FUNCTION subject_markings(subject text) RETURNS text[]
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    SELECT CASE
        WHEN starts_with($1, 'person:') THEN public.person_markings($1)
        WHEN $1 = 'svc:reconcile-ops' THEN ARRAY['security']
    END;
$$;

-- 이 트랜잭션의 주체가 통과하는 표지. 주체가 없거나 모르는 주체면 NULL
-- repo:와 team:은 여기서 다시 계산하고, 설정으로 받는 것은 역할의 표지 셋뿐임
CREATE FUNCTION passed_markings() RETURNS text[]
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    SELECT s.markings || ARRAY(SELECT marking FROM unnest(string_to_array(current_setting('ontology.role_markings', true), ',')) AS marking
                                WHERE marking IN ('security', 'data:customer', 'pii') ORDER BY marking)
      FROM (SELECT public.subject_markings(current_setting('ontology.subject', true)) AS markings) s
     WHERE s.markings IS NOT NULL;
$$;

-- 공개라고 확인된 저장소. 조건은 markings_complete()와 같음. 정책이 행마다 함수를 부르지 않고 한 번에 견주는 데 씀
CREATE FUNCTION open_repos() RETURNS SETOF text
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    SELECT a.repo FROM public.fresh_repo_access a JOIN public.obj_repo r ON r.id = a.repo
     WHERE a.visibility = 'public' AND r.visibility = 'public' AND r.deleted_at IS NULL;
$$;

-- 가림 표지(pii)가 붙은 Person의 도구 ID. 표지를 통과하지 못하거나 사람이 보이지 않으면 행이 없음
CREATE FUNCTION person_accounts(person text) RETURNS TABLE (github_login text, slack_user_id text, jira_account_id text)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    SELECT p.github_login, p.slack_user_id, p.jira_account_id FROM public.obj_person p
     WHERE p.id = $1 AND p.markings || 'pii'::text <@ public.passed_markings();
$$;

-- 객체의 지난 상태. 지금 행이 보일 때만 돌려주고 ontology_api가 읽을 수 있는 열만 남김
-- 이력 표에 정책을 두지 않는 이유: 행 보안이 걸리면 (state->>'id') 인덱스를 쓰지 못함
CREATE FUNCTION object_history(kind name, object text) RETURNS TABLE (valid_from timestamptz, valid_to timestamptz, state jsonb)
LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    base regclass := to_regclass(format('public.%I', kind));
    current_markings text[];
    readable text[];
BEGIN
    IF base IS NULL OR kind !~ '^obj_' OR kind ~ '_history$' THEN
        RAISE undefined_table USING MESSAGE = '객체 표가 아님';
    END IF;
    EXECUTE format('SELECT markings FROM %s WHERE id = $1', base) INTO current_markings USING object;
    IF (current_markings <@ public.passed_markings() AND public.markings_complete(object, current_markings)) IS NOT TRUE THEN
        RETURN;
    END IF;
    readable := ARRAY(SELECT attname FROM pg_attribute WHERE attrelid = base AND attnum > 0 AND NOT attisdropped
                         AND has_column_privilege('ontology_api', attrelid, attnum, 'SELECT'));
    RETURN QUERY EXECUTE format('SELECT h.valid_from, h.valid_to, (SELECT jsonb_object_agg(key, value) FROM jsonb_each(h.state) WHERE key = ANY ($2))
        FROM public.%I h WHERE h.state->>''id'' = $1 ORDER BY h.valid_to', kind || '_history') USING object, readable;
END $$;

-- 정책의 지금 모양. 표나 열의 이름이 바뀌어도 달라짐
CREATE FUNCTION policy_shape(target regclass, policy name) RETURNS text
LANGUAGE sql STABLE SET search_path = public, pg_temp AS $$
    SELECT md5(row(polcmd, polpermissive, polroles, pg_get_expr(polqual, polrelid), pg_get_expr(polwithcheck, polrelid))::text)
      FROM pg_policy WHERE polrelid = $1 AND polname = $2;
$$;

-- 표에 정책을 둠. 그대로인 정책은 건드리지 않아 권한 SQL을 다시 적용해도 표를 잠그지 않음
CREATE FUNCTION keep_policy(target regclass, policy name, clause text) RETURNS void
LANGUAGE plpgsql SET search_path = public, pg_temp SET client_min_messages = warning AS $$
BEGIN
    IF EXISTS (SELECT FROM pg_policy WHERE polrelid = target AND polname = policy
                  AND obj_description(oid, 'pg_policy') = concat_ws(' ', policy_shape(target, policy), clause)) THEN
        RETURN;
    END IF;
    EXECUTE format('DROP POLICY IF EXISTS %I ON %s', policy, target);
    EXECUTE format('CREATE POLICY %I ON %s %s', policy, target, clause);
    EXECUTE format('COMMENT ON POLICY %I ON %s IS %L', policy, target, concat_ws(' ', policy_shape(target, policy), clause));
END $$;

-- 객체, 링크, 이력, 사건 표에 행 보안을 켜고 keep_policy가 만들지 않은 정책을 지움. 정책이 없는 표는 소유자만 읽고 씀
CREATE FUNCTION protect_rows() RETURNS void
LANGUAGE plpgsql SET search_path = public, pg_temp AS $$
DECLARE
    target regclass;
    policy name;
BEGIN
    FOR target IN SELECT oid FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p')
                     AND (relname ~ '^(obj|link)_' OR relname = 'proposal_event') AND NOT relrowsecurity LOOP
        EXECUTE format('ALTER TABLE %s ENABLE ROW LEVEL SECURITY', target);
    END LOOP;
    FOR target, policy IN SELECT polrelid, polname FROM pg_policy WHERE obj_description(oid, 'pg_policy') IS NULL LOOP
        EXECUTE format('DROP POLICY %I ON %s', policy, target);
    END LOOP;
END $$;

REVOKE ALL ON FUNCTION subject_markings(text), passed_markings(), open_repos(), person_accounts(text), object_history(name, text),
    policy_shape(regclass, name), keep_policy(regclass, name, text), protect_rows() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION passed_markings(), person_accounts(text), object_history(name, text) TO ontology_api;
GRANT EXECUTE ON FUNCTION id_repo(text), open_repos() TO ontology_analyst, ontology_api;
GRANT EXECUTE ON FUNCTION markings_complete(text, text[]) TO ontology_analyst;
```

| 함수 | 부르는 역할 | 돌려주는 값 |
|---|---|---|
| `passed_markings()` | `ontology_api` | 지금 트랜잭션의 주체가 통과하는 표지. 모르는 주체면 NULL |
| `open_repos()`, `id_repo(object)` | `ontology_api`, `ontology_analyst` | 공개라고 확인된 저장소, ID에 든 저장소. 정책의 식이 부름 |
| `person_accounts(person)` | `ontology_api` | 도구 ID 셋. `pii`를 통과하지 못하면 0행 |
| `object_history(kind, object)` | `ontology_api` | 지난 상태. 지금 행이 없거나 보이지 않으면 0행. 가림 열은 `state`에서 빠짐. `kind`가 객체 표가 아니면 `undefined_table` |
| `markings_complete(object, markings)` | `ontology_analyst`를 더함 | 그대로 |
| `subject_markings`, `policy_shape`, `keep_policy`, `protect_rows` | 없음 | 위 함수와 권한 SQL이 부름 |

- `NULL || 배열`은 그 배열이라 `passed_markings()`의 `WHERE s.markings IS NOT NULL`을 빼면 모르는 주체가 표지 없는 객체를 봄
- `ontology.role_markings`에 `repo:`나 `team:`을 넣어도 버려짐
- 월 파티션이 있는 `monthly` 스키마는 서비스 역할이 읽지 못해 부모 표의 정책을 돌아갈 길이 없음
- 표를 파티션으로 바꾸는 마이그레이션 뒤에는 권한 SQL을 다시 적용해야 함. 그 전에는 새 표에 권한과 정책이 없고 링크의 정책이 옛 표를 가리킴
- `keep_policy`는 정책의 모양과 원래 글을 주석에 적어 두고, 같으면 표를 잠그지 않음. 첫 적용과 정책이 바뀐 적용은 그 표에 `ACCESS EXCLUSIVE` 잠금을 짧게 잡음

## `sql/grants.sql`에 더하는 것

`store/objects.go`가 만들고 새 번호의 `migrations/NNNN_grants.sql`로 같은 내용을 더함.

- 머리에서 `attach_history()` 다음에 `SELECT protect_rows();`
- `ontology_analyst`, `ontology_api`, `ontology_derive`는 객체 표에서 가림 표지가 없는 열만, 링크 표는 전부 `SELECT`. 이력 표의 `SELECT`는 아무 서비스 역할에도 주지 않음
- 정책. `<완전>`은 `authz.Complete("")`의 글

| 표 | 정책 | 역할과 식 |
|---|---|---|
| `obj_*` | `analyst` | `FOR SELECT TO ontology_analyst USING (markings = '{}' AND <완전>)` |
| `obj_*` | `api` | `FOR ALL TO ontology_api USING (markings <@ (SELECT passed_markings()) AND <완전>) WITH CHECK (true)` |
| `obj_*`, `link_*` | `work` | `FOR ALL TO ontology_derive, <그 표를 쓰는 ontology_sync_*> USING (true) WITH CHECK (true)` |
| `link_*` | `read` | `FOR ALL TO ontology_analyst, ontology_api`. 양 끝마다 올 수 있는 유형의 `EXISTS (SELECT FROM obj_<유형> o WHERE o.id = <링크 표>.from_id)`를 `OR`로 묶고 두 끝을 `AND`로 이음. `WITH CHECK (true)` |
| `proposal_event` | `read` | `FOR ALL TO ontology_api`. 그 제안이 보일 때만. `WITH CHECK (true)` |
| `*_history` | 없음 | 소유자만 읽고 씀 |

- 하위 질의에도 객체 표의 정책이 걸려 링크가 객체의 판단을 그대로 따름
- `ontology_api`의 새 행은 표지와 상관없이 들어감. `RETURNING`, `ON CONFLICT DO UPDATE`, `WHERE`가 있는 `UPDATE`는 그 행이 보여야 함([문서](https://www.postgresql.org/docs/18/sql-createpolicy.html)). #31은 주체를 정한 트랜잭션에서 쓰거나 `RETURNING` 없이 더함

## Go 공개 인터페이스

`authz/decide.go`

```go
var (
	ErrUnknownSubject = errors.New("모르는 주체")
	ErrUnprotected    = errors.New("행 보안이 걸리지 않는 접속")
)

// Config는 역할과 표지를 IdP 그룹에 이음.
type Config struct {
	APIVersion string              `json:"api_version"`
	Roles      map[string][]string `json:"roles"`
	Markings   map[string][]string `json:"markings"`
}

// ReadConfig는 authz_roles.v1을 읽음. 모르는 필드와 이름, 겹친 이름, 빠진 이름, team:<slug>가 아닌 그룹은 오류.
func ReadConfig(r io.Reader) (Config, error)

func NewDecider(db *pgxpool.Pool, config Config) *Decider

// As는 주체를 정한 트랜잭션에서 f를 실행함. 사람만 받음.
// 모르는 주체면 f를 부르지 않고 ErrUnknownSubject, 정책이 걸리지 않는 접속이면 ErrUnprotected.
func (d *Decider) As(ctx context.Context, id string, f func(pgx.Tx, Subject) error) error

// Role은 주체가 가진 역할 가운데 roles에서 처음 나오는 것. 없거나 모르는 주체면 빈 글자.
func (d *Decider) Role(ctx context.Context, subject string, roles []string, team string) (string, error)

// Markings는 통과하는 표지. Filter의 매개변수로 넘김.
func (s Subject) Markings() []string

func (s Subject) Holds(role, team string) bool

// Filter는 표의 별명 alias에 거는 SQL 조건. arg는 Markings()를 넘긴 매개변수의 번호.
func (s Subject) Filter(alias string, arg int) string

// Complete는 표지가 빠진 비공개 객체를 거르는 SQL 조건. store가 정책을 만들 때도 씀.
func Complete(prefix string) string

// ValidRoles는 물어볼 수 있는 역할과 팀인지 봄. member는 팀이 있어야 함.
func ValidRoles(roles []string, team string) bool
```

`As`가 트랜잭션 안에서 하는 일

1. `ontology.subject`에 주체를, `ontology.role_markings`에 빈 글자를 넣고 `row_security_active('public.obj_person')`과 `passed_markings()`를 한 문장으로 읽음
2. 정책이 걸리지 않으면 `ErrUnprotected`, 표지가 NULL이면 `ErrUnknownSubject`
3. 받은 `team:` 표지로 역할과 역할 표지를 정함. 역할 표지가 있으면 `ontology.role_markings`에 넣고 `passed_markings()`를 다시 읽음
4. `f`를 부름. 오류면 되돌림

- `set_config`는 모두 셋째 인자가 `true`임
- `Complete`가 만드는 조건. 앞의 둘은 `markings_complete()`를 덜 부르려는 것이고 결과를 바꾸지 않음

```sql
(EXISTS (SELECT FROM unnest(markings) m WHERE starts_with(m, 'repo:'))
 OR id_repo(id) IN (SELECT open_repos()) OR markings_complete(id, markings))
```

`api/authz.go`

```go
// Roles는 역할을 판단하는 쪽. *authz.Decider가 구현함.
type Roles interface {
	Role(ctx context.Context, subject string, roles []string, team string) (string, error)
}

// RoleCheck는 POST /v1/authz/role-check.
func RoleCheck(roles Roles, keys map[string][]reqauth.Key, log *slog.Logger) http.Handler
```

## 역할 확인 API

`POST /v1/authz/role-check`. 서명은 bot-approval의 `reqauth`이고 호출자는 `bot-approval`만 받음. 본문은 4KiB까지, 판단의 기한은 1초.

```json
{"subject": "person:123", "roles": ["security-approver", "admin"], "team": "team:payments"}
```

- `roles`는 액션 유형의 승인 역할이고 앞에 적은 것을 먼저 봄. `team`은 제안 대상의 소유 팀이고 없으면 빈 글자. 둘 다 부르는 쪽이 정함

| 상태 | 본문 | 때 |
|---|---|---|
| 200 | `{"allowed":true,"role":"security-approver"}` | 가진 역할이 있음. `role`을 `role_at_decision`에 적음 |
| 200 | `{"allowed":false,"role":""}` | 가진 역할이 없음, 모르는 사람, 퇴사자 |
| 400 | `{"code":"bad_request"}` | JSON이 아님, 모르는 필드, 모르는 역할, 빈 `roles`나 `subject`, 팀 없는 `member` |
| 401 | `{"code":"unauthorized"}` | 서명이 없거나 틀림 |
| 403 | `{"code":"wrong_caller"}` | 서명은 맞지만 `bot-approval`이 아님 |
| 413 | `{"code":"too_large"}` | 본문이 4KiB를 넘음 |
| 503 | `{"code":"role_unavailable"}` | DB에 닿지 못함, 기한을 넘김, 정책이 걸리지 않는 접속 |

- 부르는 쪽은 200이고 `allowed`가 `true`일 때만 승인함. 나머지는 연결 실패를 포함해 모두 거부
- 503의 원인은 로그 `역할을 확인하지 못함`에만 있고 응답에는 없음

## 오류와 실패 때 동작

| 상황 | 결과 |
|---|---|
| 주체를 정하지 않은 질의, 모르는 주체 | 0행. 오류가 아님 |
| `ontology_api`가 가림 열이나 이력 표를 직접 읽음 | `permission denied` |
| API가 소유자나 superuser로 접속함 | `ErrUnprotected`. 요청마다 실패하고 아무것도 돌려주지 않음 |
| DB에 닿지 못함, 트랜잭션 도중의 오류 | 오류를 그대로 돌려줌. 저장해 둔 권한으로 대신 판단하지 않음 |
| 저장소 접근 목록이 24시간 넘게 갱신되지 않음 | 그 저장소의 객체를 아무도 못 봄(`markings.md`) |
| 역할 설정이 틀림 | `ReadConfig`의 오류. 부르는 프로그램이 시작하지 않음 |
| 새 객체 표에 정책이 없음 | 소유자 말고는 0행. 다음 권한 SQL이 만듦 |
| 손으로 만든 정책, 고친 정책, 꺼진 행 보안 | 다음 권한 SQL이 지우거나 되돌림 |
| 이전 버전의 `reconcile-ops`가 새 스키마에서 돎 | 보이는 `IpBlock`이 없어 아무것도 고치지 않고 게이트웨이의 차단을 모두 기록에 없는 것으로 보고함. 새 버전이 뜨면 끝남 |

## 고칠 파일

| 파일 | 바꾸는 것 |
|---|---|
| `migrations/NNNN_row_security.sql` | 새 파일. 위 SQL 그대로 |
| `migrations/NNNN_grants.sql` | 새 파일. 다시 만든 `sql/grants.sql`과 같은 내용. 위 파일의 다음 번호 |
| `sql/grants.sql` | `go run ./cmd/grants-gen > sql/grants.sql` |
| `store/objects.go` | 「`sql/grants.sql`에 더하는 것」. `authz.Complete`를 부름 |
| `store/objects_test.go` | `TestGrantsSplitsColumnsByWriter`, `TestGrantsHidesMarkedColumnsFromDerive`, `TestGrantsKeepsActionRecordsAppendOnly`, `TestGrantsLetsLinkWriterDelete`의 기대 글. 이력 표의 `GRANT`가 없어지고 역할 셋과 정책이 붙음 |
| `store/postgres_test.go` | `역할별_권한`: `ontology_api`의 이력 `SELECT`와 가림 열을 빼고 `ontology_analyst`를 더함. `수집기의_쓰기`: 저장소의 표지를 `{repo:2}`로 바꾸고, 접근 목록에 있는 사람을 주체로 정한 트랜잭션에서 `object_history()`로 읽음 |
| `authz/decide.go`, `authz/decide_test.go` | 새 파일. 위 인터페이스와 단위 테스트 |
| `authz/testdata/roles.json` | 새 파일. 위 예시. 테스트와 로컬 실행이 씀 |
| `authz/postgres_test.go` | 아래 DB 테스트를 더함. 지금 있는 테스트는 그대로 |
| `api/authz.go`, `api/authz_test.go` | 새 파일. 역할 확인 API |
| `api/openapi.yaml` | 새 파일. 「역할 확인 API」의 경로 하나. #26, #27, #31이 자기 경로를 더함 |
| `collect/ops/gateway.go` | `MarkBlocks`의 트랜잭션 첫 문장으로 `SELECT set_config('ontology.subject', 'svc:reconcile-ops', true)` |
| `collect/ops/postgres_test.go` | `게이트웨이`가 `WHERE`로 준비하는 `UPDATE`를 superuser 풀로 실행함. 기대값은 그대로 |
| `tools/compat/run.sh` | `skip`에 `수집기의_쓰기`를 더함 |
| `docs/design/compat-ci.md` | `skip` 표에 같은 테스트와 이유(이력 표를 직접 읽고 주체 없이 비공개 저장소를 읽음). 아직 뜬 API가 없어 깨져도 됨 |
| `go.mod`, `go.sum` | `github.com/bot-loop/bot-approval`. `reqauth`만 씀 |
| `docs/design/authz.md` | 새 파일. 「주체와 역할」, 함수 표, 정책 표, 「역할 확인 API」, 실패 표, 안전장치 표, 한계를 구현한 결과로 옮김. SQL의 주석이 이 파일을 가리킴 |
| `docs/design/architecture.md` | `ontology_analyst` 줄(표지 없는 객체만), `analyst` 역할 줄, 속성 가림의 방법 |
| `docs/design/object-store.md` | 파일 표에 새 마이그레이션, 역할별 읽기 표의 `ontology_api`·`ontology_analyst` 줄, 범위 밖 표의 #24 줄 삭제 |
| `docs/design/markings.md` | 「뒤 작업이 지킬 것」의 조건을 `authz.md`로 가리키고, 새 객체 유형 줄은 남김 |
| `docs/design/collect-ops.md` | `IpBlock`을 `svc:reconcile-ops` 주체로 읽는다는 줄 |
| `README.md` | 「검사」 절의 `authz` 줄에 행 보안과 주체 |

- `.github/workflows/ci.yml`은 고치지 않음. `migrate` 작업이 이미 `./authz/...`를 실행하고 `api`의 테스트는 DB가 필요 없음
- `types/`, `links/`, `internal/pgtest/`, `collect/access/`, 병합된 마이그레이션은 고치지 않음
- 환경 변수를 만들지 않음. #27이 설정 파일과 호출자 키의 경로를 정하고 `ReadConfig`와 `RoleCheck`에 넘김

다른 작업과 겹치는 파일

| 파일 | 다른 작업 | 나누는 방법 |
|---|---|---|
| `README.md`, `go.mod`, `go.sum` | #21(PR #91) | 각자 자기 줄만 고침 |
| `docs/design/collect-ops.md` | #21 | 이 작업은 「게이트웨이의 차단 목록」 절만 고침 |
| `subject_markings()` | #25 | 새 마이그레이션의 `CREATE OR REPLACE`로 `team:`을 더함 |

## 테스트

`authz/decide_test.go`

- `TestReadConfig`: `testdata/roles.json`은 받음. 다른 버전, 모르는 역할, 빠진 역할과 표지, `null`, `team:`이 없는 그룹, 빈 slug, 겹친 이름, 모르는 필드, 뒤에 남은 글은 오류
- `TestHolds`: 팀을 함께 물은 역할은 그 팀의 구성원일 때만 참. 팀 없는 `member`와 `repo:`를 팀으로 적은 `member`는 거짓

`api/authz_test.go`. 가짜 `Roles`

- `TestRoleCheck`: 상태 표의 모든 줄. 가짜는 `ctx`에 기한이 없으면 오류를 돌려줌
- `var _ Roles = (*authz.Decider)(nil)`로 구현을 컴파일할 때 확인

`authz/postgres_test.go`의 `TestPostgres` 아래. DB는 `pgtest.Deploy`가 만들고, `Decider`는 `ontology_api`로 접속한 연결 하나짜리 풀을 씀

| 하위 테스트 | 하는 일 |
|---|---|
| `표지별_보임` | 비공개 저장소의 구성원, 구성원이 아닌 사람, 보안 팀이 표지 없음·`repo:`·`repo:`와 `security`·`security`와 `data:customer`가 붙은 객체와 그 링크를 거름 없이 질의함. 각자 모든 표지를 통과한 것만 보임. 표지가 빠진 비공개 PR은 아무도 못 봄 |
| `거름과_정책이_같음` | superuser로 같은 표에 `Filter`를 걸어 읽은 것이 `표지별_보임`의 객체와 같음 |
| `주체가_남지_않음` | `As`가 끝날 때마다, 그리고 `f`가 오류를 돌려준 뒤에 같은 연결로 직접 질의하면 0행 |
| `모르는_주체` | 없는 사람, 퇴사자, `svc:`, `team:`, 빈 값은 `ErrUnknownSubject`이고 `f`가 불리지 않음. 같은 값과 `ontology.role_markings`를 직접 넣은 질의는 표지 없는 객체까지 0행 |
| `설정_위조` | `ontology.role_markings`에 `repo:`, `team:`, 모르는 표지를 넣어도 `passed_markings()`가 그대로 |
| `행_보안_없는_접속` | superuser와 표 소유자의 풀은 `ErrUnprotected` |
| `가림_속성` | `pii`를 통과하면 도구 ID 1행, 아니면 0행. `ontology_api`와 `ontology_analyst`가 열을 직접 읽으면 거부. `object_history('obj_person', …)`의 `state`에 도구 ID가 없음 |
| `이력` | 보이는 객체는 지난 상태가 나오고 보이지 않는 객체와 지운 행은 0행. 이력 표의 직접 읽기는 거부. 객체 표가 아닌 이름은 `undefined_table` |
| `분석가` | `ontology_analyst`로 직접 질의하면 표지 없는 객체와 그 링크만 보임. `ontology.subject`를 넣어도 같음 |
| `정책_재적용` | 권한 SQL을 다시 적용해도 정책의 OID가 같음. `USING (true)` 정책을 더하고, 있는 정책을 고치고, 행 보안을 끈 뒤 다시 적용하면 모두 되돌아옴. 모든 `obj_*`, `link_*`, `proposal_event`에 행 보안이 켜져 있음 |
| `보이지_않는_쓰기` | 주체 없는 `UPDATE obj_ip_block SET readback_ok = true`가 0행 |
| `역할` | 하위 팀의 구성원이 역할을 가짐. `Role`은 목록에서 앞에 있는 것을 돌려줌. IdP에서 팀 링크를 지우면 다음 호출부터 빈 글자 |

안전장치를 빼면 실패해야 하는 테스트

| 안전장치 | 빼는 방법 | 실패하는 테스트 |
|---|---|---|
| RLS 강제 | 권한 SQL에서 `protect_rows()`를 지움 | `행_보안_없는_접속`을 뺀 `As`의 테스트 전부, `주체가_남지_않음`, `정책_재적용` |
| RLS 강제 | `api` 정책을 `USING (true)`로 바꿈 | `표지별_보임`, `주체가_남지_않음` |
| RLS 강제 | `As`의 `row_security_active` 확인을 지움 | `행_보안_없는_접속` |
| RLS 강제 | 이력 표의 `SELECT`를 `ontology_api`에 줌 | `이력`, `store`의 `역할별_권한` |
| 모든 표지 통과 | 정책의 `<@`를 `&&`로 바꾸고 빈 표지를 허용함 | `표지별_보임` |
| 모든 표지 통과 | `Filter`의 `<@`를 같은 식으로 바꿈 | `거름과_정책이_같음` |
| 모든 표지 통과 | `Complete`를 늘 참으로 바꿈 | `표지별_보임` |
| 모르는 주체 거부 | `passed_markings()`의 `IS NOT NULL`을 지움 | `모르는_주체`, `주체가_남지_않음` |
| 모르는 주체 거부 | `As`가 NULL을 빈 표지로 바꿈 | `모르는_주체` |
| 요청 사이에 주체가 남지 않음 | `set_config`의 셋째 인자를 `false`로 바꿈 | `주체가_남지_않음` |
| 속성 단위 가림 | 가림 열의 `SELECT`를 `ontology_api`에 줌 | `가림_속성`, `store`의 `역할별_권한` |
| 역할 확인의 거부 | 오류를 `allowed: false`나 200으로 돌려줌, 호출자를 보지 않음 | `TestRoleCheck` |

이슈 완료 조건과 대응

| 조건 | 테스트 |
|---|---|
| API 우회 직접 질의도 RLS로 걸러짐 | `표지별_보임`, `모르는_주체`, `분석가`. 모두 `Filter` 없이 표를 직접 읽음 |

## 검증 명령

```sh
test -z "$(gofmt -l .)" && go vet ./... && golangci-lint run --build-tags=integration ./...
go test -race ./...
go run ./cmd/migrate-gen -check -base origin/main
go run ./cmd/grants-gen | diff - sql/grants.sql
go test -race -p 1 -count=1 -v -tags integration ./authz/... ./api/...                    # 버려도 되는 Postgres 18. PG* 환경 변수
go test -p 1 -count=1 -tags integration ./store/... ./actionlog/... ./collect/... ./retention/... ./worm/... # 같은 서버
tools/compat/run.sh                                                                      # docker가 필요함
```

- 표의 「빼는 방법」을 하나씩 적용해 적은 테스트가 실패하는 것까지 확인하고 되돌림

## 설계할 때 실행해 본 것

위 SQL과 Go 코드를 시제품으로 만들어 PostgreSQL 18.7에서 실행함. 시제품은 저장소에 넣지 않음.

- 표지별 보임, 연결 하나짜리 풀, 모르는 주체, superuser와 소유자의 접속, 가림 속성, 이력, 분석가, 설정 위조, 정책의 재적용이 위에 적은 대로 나옴
- 직접 빼 본 것: `IS NOT NULL`, `<@`, `api` 정책, `protect_rows()`, `set_config`의 셋째 인자. 다섯 모두 시제품의 테스트가 실패함. 표의 나머지는 빼 보지 않음
- `TestReadConfig`, `TestHolds`, `TestRoleCheck`에 적은 경우가 통과함
- `store`, `authz`, `retention`, `actionlog`, `collect`의 DB 테스트가 통과함. 「고칠 파일」의 `store/objects_test.go` 네 테스트만 기대 글이 달라 실패함
- `collect/access`의 `예약`이 붐비는 기계에서 한 번 실패함. 따로 다섯 번씩 돌리면 이 시제품과 main에서 모두 통과함. 원인은 찾지 못함
- 호환 CI의 이전 버전(a8bdadf)은 `수집기의_쓰기`를 더 빼면 통과함. `run.sh` 대신 같은 순서의 명령으로 확인함
- 이 SQL을 적용한 뒤 `obj_commit`을 파티션 표로 바꾸면 `ontology_api`가 커밋을 읽지 못함. 권한 SQL을 다시 적용하면 권한과 정책이 새 표로 돌아옴

서버의 CPU 시간. 저장소 2,000개(절반이 비공개), 커밋 100만 개, 주체가 통과하는 표지 2,001개. 개발용 맥 한 대에서 다른 작업과 함께 실행함. 마지막 열만 커밋이 파티션 표가 되기 전에 잼

| 질의 | 정책 없음 | 위 정책 | `markings_complete()`만 부르는 정책 |
|---|---|---|---|
| 비공개 커밋 1만 개 | 0.02초 | 0.26초 | 0.52초 |
| 공개 커밋 1만 개 | 0.02초 | 0.16초 | 0.94초 |
| 비공개 PR 1,000개에서 커밋 1만 개 | 0.03초 | 0.82초 | 1.5초 |
| 공개 PR 1,000개에서 커밋 1만 개 | 0.04초 | 0.52초 | 2.8초 |
| `calls` 4단계, 객체 1,503개 | 0.01초 미만 | 0.09초 | 0.13초 |

- 셋째 열은 처음에 만든 정책임. 기계가 붐빌 때 걸린 시간이 6초까지 늘어 질의 상한 10초에 가까웠고 `Complete`의 앞 두 조건을 더함
- 커밋은 모두 한 파티션에 있었음. 여러 달에 나뉜 표의 시간은 재지 않음
- 이력 100만 행에서 한 객체의 `object_history()`는 0.02~0.15초. 같은 표에 정책을 걸고 직접 읽으면 표 전체를 훑어 201초가 걸림(이것도 파티션 표가 되기 전). `->>`가 `LEAKPROOF`가 아니라 정책보다 먼저 실행되지 못함([문서](https://www.postgresql.org/docs/18/rules-privileges.html))

## 한계

- `ontology_api`의 비밀번호를 가진 쪽은 `ontology.subject`를 마음대로 정할 수 있음. 행 보안은 API의 실수를 막고, 비밀번호가 샌 것은 막지 못함
- 역할 설정은 프로그램이 시작할 때 읽음. 바꾸면 다시 띄워야 함
- 그룹에서 뺀 사람은 IdP 동기화(1시간) 뒤에 역할을 잃음. 급하면 `collector idp`를 실행함
- 하위 팀의 구성원이 상위 팀의 `member`이자 상위 팀에 준 역할도 가짐
- 끝 객체가 아직 저장되지 않은 링크는 누구에게도 보이지 않음
- `ontology_derive`와 `ontology_sync_*`는 표지와 상관없이 자기 표의 모든 행을 읽음

## 확인하지 못한 것

- PgBouncer를 거친 접속. 연결 하나짜리 `pgxpool`로만 확인함
- 읽기 복제본에서 `ontology_analyst`로 읽는 것
- 실제 데이터 크기와 운영 서버에서의 시간(#39)
- `worm`의 DB 테스트와 `golangci-lint`. 시제품으로는 실행하지 않음
