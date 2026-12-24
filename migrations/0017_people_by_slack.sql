-- Slack 사용자 ID로 Person의 ID만 찾음. API에 도구 ID를 읽을 권한을 주지 않으려고 표 소유자 권한으로 돎. 규칙은 docs/design/authz.md 「방 게시 확인 API」
-- 같은 ID가 두 사람에게 있으면 누구인지 정하지 않고 뺌. 받은 수보다 행이 적으면 모르는 사람이 있는 것
CREATE FUNCTION people_by_slack(users text[]) RETURNS SETOF text
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    SELECT min(id) FROM public.obj_person
     WHERE slack_user_id = ANY ($1) AND deleted_at IS NULL
     GROUP BY slack_user_id HAVING count(*) = 1;
$$;

REVOKE ALL ON FUNCTION people_by_slack(text[]) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION people_by_slack(text[]) TO ontology_api;
