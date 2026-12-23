-- 퇴사자의 가명 처리. 규칙은 docs/design/collector-idp.md

-- 이름과 도구 ID를 지금 행과 이력에서 지우고 키만 남김. 팀 소속도 끊음
-- 이력 표에는 어느 역할도 쓰지 못하므로 소유자 권한으로 실행함
CREATE FUNCTION pseudonymize_person(target text, observed timestamptz) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    -- 이 UPDATE의 트리거가 지우기 전의 행을 이력에 더하므로 이력을 뒤에 지움
    UPDATE public.obj_person
       SET display_name = NULL, github_login = NULL, slack_user_id = NULL, jira_account_id = NULL,
           active = false, observed_at = greatest(observed_at, observed)
     WHERE id = target;
    IF NOT FOUND THEN
        RAISE no_data_found USING MESSAGE = '가명 처리할 사람이 없음';
    END IF;
    -- 남길 것을 적음. 정의에서 지운 속성의 옛 값도 이력에 있음
    UPDATE public.obj_person_history
       SET state = (SELECT jsonb_object_agg(key, CASE WHEN key IN ('id', 'source_system', 'source_version', 'observed_at',
                        'deleted_at', 'markings', 'valid_from', 'active') THEN value ELSE 'null' END)
                      FROM jsonb_each(state))
     WHERE state->>'id' = target;
    DELETE FROM public.link_member_of WHERE from_id = target;
END $$;

REVOKE ALL ON FUNCTION pseudonymize_person(text, timestamptz) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION pseudonymize_person(text, timestamptz) TO ontology_sync_idp;
