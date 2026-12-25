-- 봇의 주체. 예약 실행은 소유 팀, 사람 요청은 그 사람의 권한으로 읽음. 규칙은 docs/design/authz.md 「봇이 읽을 때」

-- 팀이 통과하는 repo:와 team: 표지. 모르거나 지워진 팀이면 NULL
-- 저장소는 그 팀이나 상위 팀이 소유하고, 재직 중인 구성원이 한 명이라도 GitHub에서 읽을 수 있는 것만 넣음.
-- CODEOWNERS에 적힌 이름만으로는 GitHub의 읽기 권한을 알 수 없음
CREATE FUNCTION team_markings(team text) RETURNS text[]
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    WITH RECURSIVE up AS (
        SELECT t.id, t.parent FROM public.obj_team t WHERE t.id = $1 AND t.deleted_at IS NULL
        UNION
        SELECT t.id, t.parent FROM up JOIN public.obj_team t ON t.id = up.parent WHERE t.deleted_at IS NULL
    ), down AS (
        SELECT t.id FROM public.obj_team t WHERE t.id = $1 AND t.deleted_at IS NULL
        UNION
        SELECT t.id FROM down JOIN public.obj_team t ON t.parent = down.id WHERE t.deleted_at IS NULL
    )
    SELECT ARRAY(
        SELECT a.repo FROM public.fresh_repo_access a
         WHERE a.repo IN (SELECT o.from_id FROM up JOIN public.link_repo_owned_by o ON o.to_id = up.id)
           AND a.readers && (SELECT array_agg(p.id) FROM down JOIN public.link_member_of m ON m.to_id = down.id
                               JOIN public.obj_person p ON p.id = m.from_id WHERE p.active AND p.deleted_at IS NULL)
        UNION ALL SELECT id FROM up ORDER BY 1)
     WHERE EXISTS (SELECT FROM up);
$$;

-- 0015의 함수에 팀을 더함
CREATE OR REPLACE FUNCTION subject_markings(subject text) RETURNS text[]
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    SELECT CASE
        WHEN starts_with($1, 'person:') THEN public.person_markings($1)
        WHEN starts_with($1, 'team:') THEN public.team_markings($1)
        WHEN $1 = 'svc:reconcile-ops' THEN ARRAY['security']
    END;
$$;

-- 0010의 함수에 slack을 더함. 요청자의 계정으로 Person의 ID를 찾음
CREATE OR REPLACE FUNCTION people_by_account(tracker text, accounts text[]) RETURNS TABLE (account text, person text)
    LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, public
BEGIN ATOMIC
    SELECT p.account, min(p.id)
      FROM (SELECT id, CASE tracker WHEN 'github' THEN lower(github_login) WHEN 'jira' THEN jira_account_id
                                    WHEN 'slack' THEN slack_user_id END AS account
              FROM public.obj_person WHERE deleted_at IS NULL) p
     WHERE p.account = ANY (accounts)
     GROUP BY p.account HAVING count(*) = 1;
END;

REVOKE ALL ON FUNCTION team_markings(text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION people_by_account(text, text[]) TO ontology_api;
