-- 객체·링크 표의 이력. 표마다 <표>_history가 있고 바뀌거나 지워진 행의 이전 상태를 트리거가 더함
-- 새 표에는 sql/grants.sql이 attach_history()를 불러 붙임. 규칙은 docs/design/object-store.md

-- 소유자 권한으로 돌아 쓰는 역할에는 이력 표의 권한이 필요 없음
CREATE FUNCTION keep_history() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    -- 행을 잠근 뒤의 시각. 서버 시계가 뒤로 가도 구간이 뒤집히지 않음
    changed_at timestamptz := greatest(clock_timestamp(), OLD.valid_from);
    ignored text[] := '{observed_at,valid_from}';
BEGIN
    IF TG_OP = 'UPDATE' THEN
        -- 출처와 다시 맞춰 보기만 한 쓰기는 새 상태로 치지 않음
        IF to_jsonb(NEW) - ignored = to_jsonb(OLD) - ignored THEN
            NEW.valid_from := OLD.valid_from;
            RETURN NEW;
        END IF;
        NEW.valid_from := changed_at;
    END IF;
    EXECUTE format('INSERT INTO %I.%I (valid_from, valid_to, state) VALUES ($1, $2, $3)', TG_TABLE_SCHEMA, TG_TABLE_NAME || '_history')
        USING OLD.valid_from, changed_at, to_jsonb(OLD);
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END $$;

-- 이력이 없는 객체·링크 표 모두에 valid_from 열, 이력 표, 트리거를 붙임
CREATE FUNCTION attach_history() RETURNS void
LANGUAGE plpgsql AS $$
DECLARE
    base name;
    history name;
    key text;
BEGIN
    FOR base IN
        SELECT tablename FROM pg_tables
         WHERE schemaname = 'public' AND tablename ~ '^(obj|link)_' AND tablename !~ '_history$'
         ORDER BY tablename
    LOOP
        history := base || '_history';
        CONTINUE WHEN to_regclass(format('public.%I', history)) IS NOT NULL;
        key := CASE WHEN base LIKE 'obj\_%' THEN '(state->>''id'')' ELSE '(state->>''from_id''), (state->>''to_id'')' END;
        EXECUTE format('ALTER TABLE public.%I ADD COLUMN valid_from timestamptz NOT NULL DEFAULT clock_timestamp()', base);
        EXECUTE format('CREATE TABLE public.%I (valid_from timestamptz NOT NULL, valid_to timestamptz NOT NULL, state jsonb NOT NULL)', history);
        EXECUTE format('CREATE INDEX ON public.%I (%s, valid_to)', history, key);
        EXECUTE format('CREATE TRIGGER keep_history BEFORE UPDATE OR DELETE ON public.%I FOR EACH ROW EXECUTE FUNCTION public.keep_history()', base);
    END LOOP;
END $$;

REVOKE ALL ON FUNCTION keep_history(), attach_history() FROM PUBLIC;
