-- 액션 기록의 해시 연쇄. 규칙은 docs/design/object-store.md 「액션 기록의 연쇄」

DO $$ BEGIN
    IF EXISTS (SELECT FROM obj_proposal) OR EXISTS (SELECT FROM obj_approval)
        OR EXISTS (SELECT FROM obj_execution) OR EXISTS (SELECT FROM obj_outcome) THEN
        RAISE EXCEPTION '연쇄가 없는 액션 기록이 이미 있음';
    END IF;
END $$;

-- 제안의 상태 바뀜. 지금 상태는 트리거가 obj_proposal.status에 옮김
CREATE TABLE proposal_event (
    id text PRIMARY KEY CONSTRAINT proposal_event_id_check CHECK (id LIKE 'proposal\_event:_%'),
    proposal text NOT NULL,
    status text NOT NULL CONSTRAINT proposal_event_status_check
        CHECK (status IN ('pending', 'approved', 'refused', 'rejected', 'expired', 'executed', 'failed')),
    refusal text CONSTRAINT proposal_event_refusal_check CHECK (refusal ~ '^[a-z][a-z0-9_]*(:[a-z][a-z0-9_]*)?$'),
    actor text NOT NULL,
    occurred_at timestamptz NOT NULL,
    recorded_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX proposal_event_proposal_idx ON proposal_event (proposal);

-- 연쇄의 행과 본문을 잇는 표. 이 행을 지우면 연쇄의 해시에서 본문을 짐작할 수 없음
CREATE TABLE action_ref (
    ref uuid PRIMARY KEY,
    record text NOT NULL,
    record_id text NOT NULL UNIQUE,
    proposal text,
    salt bytea NOT NULL
);
CREATE INDEX action_ref_proposal_idx ON action_ref (proposal);

CREATE TABLE action_log (
    seq bigint PRIMARY KEY,
    ref uuid NOT NULL,
    kind text NOT NULL CONSTRAINT action_log_kind_check
        CHECK (kind ~ '^((proposal|proposal_event|approval|execution|outcome):[a-z][a-z0-9_]{0,63}|outcome|erase)$'),
    digest bytea NOT NULL,
    prev_hash bytea NOT NULL,
    hash bytea NOT NULL
);

CREATE TABLE action_log_head (
    only_row boolean PRIMARY KEY DEFAULT true CHECK (only_row),
    seq bigint NOT NULL,
    hash bytea NOT NULL
);
INSERT INTO action_log_head (seq, hash) VALUES (0, decode(repeat('00', 32), 'hex'));

CREATE FUNCTION action_log_hash(seq bigint, prev_hash bytea, ref uuid, digest bytea, kind text) RETURNS bytea
LANGUAGE sql IMMUTABLE
RETURN sha256('bot-loop/action-log/v1\000'::bytea || int8send(seq) || prev_hash || uuid_send(ref) || digest || convert_to(kind, 'UTF8'));

-- 해시할 본문. 나중에 더한 빈 열과 트리거가 바꾸는 열은 뺌
CREATE FUNCTION action_body(record text, body jsonb) RETURNS text
LANGUAGE sql IMMUTABLE
RETURN (SELECT jsonb_object_agg(key, value)::text FROM jsonb_each(body)
         WHERE value <> 'null' AND key <> 'valid_from' AND NOT (record = 'proposal' AND key = 'status'));

-- 머리 행을 잠그고 한 행을 더함. 잠금은 커밋까지 이어짐
CREATE FUNCTION extend_action_log(ref uuid, kind text, digest bytea) RETURNS void
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
#variable_conflict use_column
DECLARE
    link record;
BEGIN
    UPDATE public.action_log_head h
       SET seq = h.seq + 1, hash = public.action_log_hash(h.seq + 1, h.hash, $1, $3, $2)
    RETURNING new.seq, old.hash AS prev_hash, new.hash INTO STRICT link;
    INSERT INTO public.action_log (seq, ref, kind, digest, prev_hash, hash)
    VALUES (link.seq, $1, $2, $3, link.prev_hash, link.hash);
END $$;

-- 커밋 직전에 실행됨. 본문만 남고 연쇄에 없는 기록이 생기지 않음
CREATE FUNCTION append_action() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET timezone = 'UTC' AS $$
DECLARE
    record_name text := regexp_replace(TG_TABLE_NAME, '^obj_', '');
    body jsonb := to_jsonb(NEW);
    proposal_id text := CASE record_name WHEN 'proposal' THEN NEW.id WHEN 'outcome' THEN body->>'subject' ELSE body->>'proposal' END;
    type_id text;
    new_ref uuid := gen_random_uuid();
    new_salt bytea := uuid_send(gen_random_uuid()) || uuid_send(gen_random_uuid());
BEGIN
    IF record_name = 'outcome' AND proposal_id NOT LIKE 'proposal:%' THEN
        proposal_id := NULL; -- Finding의 판정
    ELSE
        SELECT action_type INTO type_id FROM public.obj_proposal WHERE id = proposal_id FOR KEY SHARE;
        IF NOT FOUND THEN
            RAISE foreign_key_violation USING MESSAGE = format('%s의 제안이 없음', record_name);
        END IF;
    END IF;
    INSERT INTO public.action_ref (ref, record, record_id, proposal, salt)
    VALUES (new_ref, record_name, NEW.id, proposal_id, new_salt);
    PERFORM public.extend_action_log(new_ref, concat_ws(':', record_name, type_id),
        sha256(new_salt || convert_to(public.action_body(record_name, body), 'UTF8')));
    RETURN NULL;
END $$;

CREATE FUNCTION project_proposal_status() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    UPDATE public.obj_proposal SET status = NEW.status
     WHERE id = NEW.proposal AND (status = 'pending' OR status = 'approved' AND NEW.status <> 'pending');
    RETURN NULL;
END $$;

ALTER TABLE obj_proposal ALTER COLUMN "status" SET DEFAULT 'pending';
CREATE TRIGGER project_proposal_status AFTER INSERT ON proposal_event FOR EACH ROW EXECUTE FUNCTION project_proposal_status();

CREATE CONSTRAINT TRIGGER append_action AFTER INSERT ON obj_proposal DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION append_action();
CREATE CONSTRAINT TRIGGER append_action AFTER INSERT ON obj_approval DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION append_action();
CREATE CONSTRAINT TRIGGER append_action AFTER INSERT ON obj_execution DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION append_action();
CREATE CONSTRAINT TRIGGER append_action AFTER INSERT ON obj_outcome DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION append_action();
CREATE CONSTRAINT TRIGGER append_action AFTER INSERT ON proposal_event DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION append_action();

-- 기록 하나와 거기 딸린 기록의 본문을 지우고 지웠다는 행을 연쇄에 더함. 지운 기록의 수를 돌려줌. DB 소유자만 실행함
CREATE FUNCTION erase_action(target text) RETURNS bigint
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    found_refs uuid[];
    item record;
    link name;
BEGIN
    -- 이 제안에 기록을 더하던 트랜잭션이 끝난 뒤에 딸린 기록을 셈
    PERFORM FROM public.obj_proposal WHERE id = target FOR UPDATE;
    FOR item IN SELECT * FROM public.action_ref WHERE record_id = target OR proposal = target ORDER BY record_id LOOP
        IF item.record = 'proposal_event' THEN
            DELETE FROM public.proposal_event WHERE id = item.record_id;
        ELSE
            EXECUTE format('DELETE FROM public.%I WHERE id = $1', 'obj_' || item.record) USING item.record_id;
            EXECUTE format('DELETE FROM public.%I WHERE state->>''id'' = $1', 'obj_' || item.record || '_history') USING item.record_id;
            FOR link IN SELECT tablename FROM pg_tables
                WHERE schemaname = 'public' AND tablename LIKE 'link\_%' AND tablename !~ '_history$' LOOP
                EXECUTE format('DELETE FROM public.%I WHERE from_id = $1', link) USING item.record_id;
                EXECUTE format('DELETE FROM public.%I WHERE state->>''from_id'' = $1', link || '_history') USING item.record_id;
            END LOOP;
        END IF;
        DELETE FROM public.action_ref WHERE ref = item.ref;
        found_refs := found_refs || item.ref;
    END LOOP;
    IF found_refs IS NULL THEN
        RAISE no_data_found USING MESSAGE = '지울 액션 기록이 없음';
    END IF;
    PERFORM public.extend_action_log(r, 'erase', decode(repeat('00', 32), 'hex')) FROM unnest(found_refs) AS r;
    RETURN cardinality(found_refs);
END $$;

REVOKE ALL ON FUNCTION action_log_hash(bigint, bytea, uuid, bytea, text), action_body(text, jsonb),
    extend_action_log(uuid, text, bytea), append_action(), project_proposal_status(), erase_action(text) FROM PUBLIC;
