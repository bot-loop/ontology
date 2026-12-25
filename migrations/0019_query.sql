-- 질의 API와 이슈 조회 API가 쓰는 함수와 인덱스. 규칙은 docs/design/query.md

-- 이슈의 소유 팀을 찾는 값 넷. bot-approval이 close_issue의 승인을 판단할 때 씀. 표지로 거르지 않으므로 이 값만 돌려줌
CREATE FUNCTION issue_owner(issue text) RETURNS TABLE (tracker text, key text, repo text, observed_at timestamptz)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    SELECT coalesce(i.tracker, ''), coalesce(i.key, ''), coalesce(r.full_name, ''), i.observed_at
      FROM public.obj_issue i
      LEFT JOIN public.link_issue_in l ON l.from_id = i.id
      LEFT JOIN public.obj_repo r ON r.id = l.to_id AND r.deleted_at IS NULL
     WHERE i.id = $1 AND i.deleted_at IS NULL;
$$;

REVOKE ALL ON FUNCTION issue_owner(text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION issue_owner(text) TO ontology_api;

-- 최근 커밋을 찾는 질의가 표지를 견주기 전에 시각으로 먼저 거르게 함
CREATE INDEX obj_commit_committed_at_idx ON obj_commit (committed_at);
