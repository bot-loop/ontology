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
