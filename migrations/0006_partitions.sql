-- 이력, BotRun, Commit의 월 파티션과 보관 기간이 지난 것의 정리. 규칙은 docs/design/object-store.md 「월 파티션과 보관 기간」

-- 정리 함수가 읽는 보관 기간. 함수를 부르는 역할은 바꾸지 못함
CREATE TABLE retention_policy (
    only_row boolean PRIMARY KEY DEFAULT true CHECK (only_row),
    keep_months integer NOT NULL DEFAULT 13 CHECK (keep_months > 0),
    deleted_days integer NOT NULL DEFAULT 90 CHECK (deleted_days > 0)
);
INSERT INTO retention_policy DEFAULT VALUES;

-- 파티션을 두는 스키마. 서비스 역할은 public의 부모 표로만 읽고 씀
CREATE SCHEMA monthly;

-- 파티션의 끝 시각. 기본 파티션이면 NULL
CREATE FUNCTION partition_end(partition regclass) RETURNS timestamptz
LANGUAGE sql STABLE SET search_path = pg_catalog, pg_temp SET timezone = 'UTC'
RETURN (SELECT substring(pg_get_expr(relpartbound, oid) FROM $$TO \('(.*)'\)$$)::timestamptz FROM pg_class WHERE oid = partition);

-- 파티션에서 가장 늦은 행까지 보관 기간이 지났는지 봄. 달은 UTC로 셈
CREATE FUNCTION month_expired(month_end timestamptz, keep_months integer, at timestamptz) RETURNS boolean
LANGUAGE sql IMMUTABLE
RETURN month_end AT TIME ZONE 'UTC' <= at AT TIME ZONE 'UTC' - make_interval(months => keep_months);

-- 이번 달부터 두 달 뒤까지의 파티션을 만들고 만든 수를 돌려줌
-- 정리 작업이 멈춘 동안 기본 파티션에 쌓인 행은 그 달의 파티션으로 옮김
CREATE FUNCTION add_month_partitions(parent regclass) RETURNS integer
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET timezone = 'UTC' AS $$
DECLARE
    this_month timestamptz := date_trunc('month', now());
    base name;
    key name;
    fallback text;
    months timestamptz[];
    month timestamptz;
    partition text;
    added integer := 0;
BEGIN
    SELECT relname, attname INTO base, key
      FROM pg_class c JOIN pg_partitioned_table ON partrelid = c.oid JOIN pg_attribute ON attrelid = c.oid AND attnum = partattrs[0]
     WHERE c.oid = parent AND relnamespace = 'public'::regnamespace;
    IF NOT FOUND THEN
        RAISE wrong_object_type USING MESSAGE = format('%s는 월 파티션 표가 아님', parent);
    END IF;
    fallback := format('monthly.%I', base || '_default');
    EXECUTE format('SELECT array_agg(DISTINCT date_trunc(''month'', %I)) FROM %s WHERE %1$I < $1', key, fallback) INTO months USING this_month;
    FOREACH month IN ARRAY months || ARRAY[this_month, this_month + interval '1 month', this_month + interval '2 months'] LOOP
        CONTINUE WHEN EXISTS (SELECT FROM pg_inherits WHERE inhparent = parent AND public.partition_end(inhrelid) = month + interval '1 month');
        partition := format('monthly.%I', base || to_char(month, '_YYYYMM'));
        EXECUTE format('CREATE TABLE %s (LIKE %s INCLUDING CONSTRAINTS)', partition, parent);
        -- 행의 자리만 바뀌므로 이력을 남기지 않음. 이 문장의 잠금은 커밋까지 기본 파티션의 쓰기를 막아 옮긴 뒤에 새 행이 들어오지 못함
        EXECUTE format('ALTER TABLE %s DISABLE TRIGGER USER', fallback);
        EXECUTE format('WITH moved AS (DELETE FROM %s WHERE %I >= $1 AND %2$I < $2 RETURNING *) INSERT INTO %s SELECT * FROM moved',
            fallback, key, partition) USING month, month + interval '1 month';
        EXECUTE format('ALTER TABLE %s ENABLE TRIGGER USER', fallback);
        EXECUTE format('ALTER TABLE %s ATTACH PARTITION %s FOR VALUES FROM (%L) TO (%L)', parent, partition, month, month + interval '1 month');
        added := added + 1;
    END LOOP;
    RETURN added;
END $$;

-- 있던 표를 기본 파티션으로 돌리고 같은 이름의 월 파티션 표를 만듦. 고유 제약에는 key가 들어 있어야 함
CREATE FUNCTION partition_by_month(base name, key name) RETURNS void
LANGUAGE plpgsql AS $$
BEGIN
    EXECUTE format('ALTER TABLE public.%I RENAME TO %I', base, base || '_default');
    EXECUTE format('ALTER TABLE public.%I SET SCHEMA monthly', base || '_default');
    EXECUTE format('CREATE TABLE public.%I (LIKE monthly.%I INCLUDING ALL) PARTITION BY RANGE (%I)', base, base || '_default', key);
    EXECUTE format('ALTER TABLE public.%I ATTACH PARTITION monthly.%I DEFAULT', base, base || '_default');
    PERFORM public.add_month_partitions(format('public.%I', base)::regclass);
END $$;

CREATE FUNCTION expired_partitions() RETURNS SETOF regclass
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    SELECT inhrelid::regclass FROM pg_inherits JOIN pg_class parent ON parent.oid = inhparent, public.retention_policy
     WHERE parent.relkind = 'p' AND parent.relnamespace = 'public'::regnamespace
       AND public.month_expired(public.partition_end(inhrelid), keep_months, now())
     ORDER BY public.partition_end(inhrelid), parent.relname;
$$;

-- 보관 기간이 지난 파티션 하나를 떼어 내고 지움. 기간 안의 파티션과 기본 파티션은 거부함
CREATE FUNCTION drop_expired_partition(partition regclass) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF NOT EXISTS (SELECT FROM public.expired_partitions() p WHERE p = partition) THEN
        RAISE object_not_in_prerequisite_state USING MESSAGE = format('%s는 보관 기간이 지난 파티션이 아님', partition);
    END IF;
    EXECUTE format('ALTER TABLE %s DETACH PARTITION %s', (SELECT inhparent::regclass FROM pg_inherits WHERE inhrelid = partition), partition);
    EXECUTE format('DROP TABLE %s', partition);
END $$;

-- deleted_at이 있는 객체 표. 액션 기록은 erase_action만 지우므로 뺌
CREATE FUNCTION purgeable_tables() RETURNS SETOF regclass
LANGUAGE sql STABLE SET search_path = pg_catalog, pg_temp AS $$
    SELECT c.oid::regclass FROM pg_class c JOIN pg_attribute ON attrelid = c.oid AND attname = 'deleted_at'
     WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p') AND relname LIKE 'obj\_%'
       AND NOT EXISTS (SELECT FROM pg_trigger WHERE tgrelid = c.oid AND tgname = 'append_action')
     ORDER BY relname;
$$;

-- 출처에서 지워진 지 오래된 객체를 최대 1000개 지우고 지운 수를 돌려줌. 마지막 상태는 이력 트리거가 남김
CREATE FUNCTION purge_deleted(target regclass) RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET timezone = 'UTC' AS $$
DECLARE
    deleted_before timestamptz;
    purged bigint;
BEGIN
    IF NOT EXISTS (SELECT FROM public.purgeable_tables() t WHERE t = target) THEN
        RAISE wrong_object_type USING MESSAGE = format('%s의 행은 정리하지 않음', target);
    END IF;
    SELECT now() - make_interval(days => deleted_days) INTO STRICT deleted_before FROM public.retention_policy;
    -- 바깥 조건은 찾은 뒤에 출처에서 되살아난 객체를 남김
    EXECUTE format('DELETE FROM %1$s WHERE deleted_at <= $1 AND id IN (SELECT id FROM %1$s WHERE deleted_at <= $1 LIMIT 1000)', target)
        USING deleted_before;
    GET DIAGNOSTICS purged = ROW_COUNT;
    RETURN purged;
END $$;

-- 파티션에서 실행되면 TG_TABLE_NAME이 파티션의 이름이라 부모의 이름을 인자로 받음
CREATE OR REPLACE FUNCTION keep_history() RETURNS trigger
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
    EXECUTE format('INSERT INTO public.%I (valid_from, valid_to, state) VALUES ($1, $2, $3)', coalesce(TG_ARGV[0], TG_TABLE_NAME) || '_history')
        USING OLD.valid_from, changed_at, to_jsonb(OLD);
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END $$;

-- 이력이 없는 객체·링크 표 모두에 valid_from 열, 월 파티션 이력 표, 트리거를 붙임
CREATE OR REPLACE FUNCTION attach_history() RETURNS void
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
        PERFORM public.partition_by_month(history, 'valid_to');
        EXECUTE format('CREATE TRIGGER keep_history BEFORE UPDATE OR DELETE ON public.%I FOR EACH ROW EXECUTE FUNCTION public.keep_history()', base);
    END LOOP;
END $$;

-- 파티션 표의 고유 제약은 파티션 키를 포함해야 해서 다른 달에 같은 ID가 들어오는 것을 막지 못함
CREATE FUNCTION reject_duplicate_id() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    taken boolean;
BEGIN
    -- 같은 ID를 동시에 더하는 트랜잭션은 앞의 것이 끝난 뒤에 봄
    PERFORM pg_advisory_xact_lock(hashtextextended(NEW.id, 0));
    EXECUTE format('SELECT EXISTS (SELECT FROM public.%I WHERE id = $1)', TG_ARGV[0]) INTO taken USING NEW.id;
    IF taken THEN
        RAISE unique_violation USING MESSAGE = format('%s에 같은 ID가 있음', TG_ARGV[0]);
    END IF;
    RETURN NEW;
END $$;

DO $$
DECLARE
    base name;
BEGIN
    FOR base IN SELECT tablename FROM pg_tables WHERE schemaname = 'public' AND tablename ~ '^(obj|link)_.*_history$' LOOP
        PERFORM partition_by_month(base, 'valid_to');
    END LOOP;
    FOREACH base IN ARRAY '{obj_bot_run,obj_commit}'::name[] LOOP
        EXECUTE format('DROP TRIGGER keep_history ON %I', base);
        EXECUTE format('ALTER TABLE %I ADD COLUMN recorded_at timestamptz NOT NULL DEFAULT clock_timestamp()', base);
        EXECUTE format('ALTER TABLE %I DROP CONSTRAINT %I, ADD PRIMARY KEY (id, recorded_at)', base, base || '_pkey');
        EXECUTE format('CREATE INDEX ON %I (deleted_at) WHERE deleted_at IS NOT NULL', base);
        PERFORM partition_by_month(base, 'recorded_at');
        EXECUTE format('CREATE TRIGGER keep_history BEFORE UPDATE OR DELETE ON %I FOR EACH ROW EXECUTE FUNCTION keep_history(%L)', base, base);
        EXECUTE format('CREATE TRIGGER reject_duplicate_id BEFORE INSERT ON %I FOR EACH ROW EXECUTE FUNCTION reject_duplicate_id(%L)', base, base);
    END LOOP;
END $$;

REVOKE ALL ON FUNCTION partition_end(regclass), month_expired(timestamptz, integer, timestamptz), add_month_partitions(regclass),
    partition_by_month(name, name), expired_partitions(), drop_expired_partition(regclass), purgeable_tables(), purge_deleted(regclass),
    reject_duplicate_id() FROM PUBLIC;
-- 정리 작업은 파생 작업과 같은 워커에서 이 역할로 실행됨. 보관 기간이 지난 것만 지울 수 있음
GRANT EXECUTE ON FUNCTION add_month_partitions(regclass), expired_partitions(), drop_expired_partition(regclass),
    purgeable_tables(), purge_deleted(regclass) TO ontology_derive;
