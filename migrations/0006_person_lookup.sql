-- GitHub 로그인으로 Person의 ID만 찾음. 수집기에 Person 표의 도구 ID를 읽을 권한을 주지 않으려는 함수
-- 같은 로그인이 둘이면 누구인지 알 수 없어 빈 값을 돌려줌
CREATE FUNCTION person_by_github_login(login text) RETURNS text
    LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, public
    RETURN (SELECT CASE WHEN count(*) = 1 THEN min(id) END
              FROM public.obj_person WHERE lower(github_login) = lower(login) AND deleted_at IS NULL);

REVOKE ALL ON FUNCTION person_by_github_login(text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION person_by_github_login(text) TO ontology_sync_github;
