-- 정의 차이에서 만든 초안(cmd/migrate-gen). 문장을 더할 수 있고 있는 문장은 고치지 않음

ALTER TABLE obj_issue ADD COLUMN "body_hash" text;

ALTER TABLE obj_issue ADD COLUMN "url" text;

-- 이슈 담당자의 계정으로 Person의 ID를 찾음. 수집기에 도구 ID를 읽을 권한을 주지 않으려고 표 소유자 권한으로 돎
-- github의 계정은 소문자로 받음. 같은 계정이 두 사람에게 있으면 누구인지 정하지 않고 뺌
CREATE FUNCTION people_by_account(tracker text, accounts text[]) RETURNS TABLE (account text, person text)
    LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, public
BEGIN ATOMIC
    SELECT p.account, min(p.id)
      FROM (SELECT id, CASE tracker WHEN 'github' THEN lower(github_login) WHEN 'jira' THEN jira_account_id END AS account
              FROM public.obj_person WHERE deleted_at IS NULL) p
     WHERE p.account = ANY (accounts)
     GROUP BY p.account HAVING count(*) = 1;
END;

REVOKE ALL ON FUNCTION people_by_account(text, text[]) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION people_by_account(text, text[]) TO ontology_sync_issue;
