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
