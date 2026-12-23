-- 받은 bot-record span. trace마다 BotRun 하나로 합칠 때 읽음. 규칙은 docs/design/collect-botrun.md
-- bot이 빈 글이면 실행이 부른 모델 단계이고 model만 채움
-- 같은 span은 started_at도 같음. 월 파티션의 키로 쓸 수 있게 기본 키에 넣음
CREATE TABLE bot_run_span (
    trace_id text NOT NULL,
    span_id text NOT NULL,
    parent_id text NOT NULL,
    started_at timestamptz NOT NULL,
    ended_at timestamptz NOT NULL,
    bot text NOT NULL,
    model text NOT NULL,
    trigger text NOT NULL,
    task_key text NOT NULL,
    execution_status text NOT NULL,
    data_scope text NOT NULL,
    prompt_version text NOT NULL,
    cost_usd double precision,
    latency_ms bigint NOT NULL,
    verified bigint,
    unverified bigint,
    PRIMARY KEY (trace_id, span_id, started_at)
);

GRANT SELECT, INSERT ON bot_run_span TO ontology_sync_botrun;
