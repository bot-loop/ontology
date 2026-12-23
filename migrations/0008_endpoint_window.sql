-- ops-board가 내보낸 시간 창. Endpoint의 파생 속성을 계산하는 재료. 규칙은 docs/design/collector-endpoint.md

-- 요청이 있던 창만 행이 있음
CREATE TABLE endpoint_window (
    service text NOT NULL,
    method text NOT NULL,
    route text NOT NULL,
    window_start timestamptz NOT NULL,
    revision bigint NOT NULL,
    request_count bigint NOT NULL,
    error_count bigint NOT NULL,
    p50_ms double precision NOT NULL,
    p99_ms double precision NOT NULL,
    PRIMARY KEY (service, method, route, window_start)
);

-- 읽은 파일이 담은 시간 전부. 요청이 없던 시간과 아직 읽지 않은 시간을 가름
CREATE TABLE endpoint_hour (window_start timestamptz PRIMARY KEY);

GRANT SELECT, INSERT, UPDATE (revision, request_count, error_count, p50_ms, p99_ms), DELETE ON endpoint_window TO ontology_sync_ops_board;
GRANT SELECT, INSERT, DELETE ON endpoint_hour TO ontology_sync_ops_board;
