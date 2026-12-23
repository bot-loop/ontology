# 액션 기록의 추가 전용 표와 해시 연쇄 계약

이슈 #10의 구현 계약임. 구현 작업은 이 문서의 SQL, 이름, 오류 코드를 그대로 따름.
배경은 ADR-0003 「감사 기록 보관」, `docs/design/object-store.md`, `docs/design/architecture.md` 「표 모양」에 있음.
기준 코드는 main a8bdadf.

## 목표

- 액션 기록(`Proposal`, `Approval`, `Execution`, `Outcome`, 제안의 상태 바뀜)은 더하기만 하고, 서비스 역할은 고치거나 지우지 못함
- 기록이 커밋될 때마다 연쇄에 한 행이 더해짐. 행마다 앞 행의 해시가 들어 있어 고치거나 지우면 검사에서 드러남
- 연쇄의 행에는 무작위 참조 ID, 액션 종류, 솔트를 쓴 해시만 있음. 본문, 이유, 인자는 지울 수 있는 표에 있고 지운 뒤에도 연쇄 검사가 통과함
- `Proposal.status`는 `proposal_event`를 더할 때 DB가 채움

## 범위 밖

| 항목 | 맡는 이슈 |
|---|---|
| 연쇄의 일일 내보내기, 5년 보관, 삭제를 본문 백업까지 반영하는 절차, 내보내는 역할 | #11 |
| 13개월이 지난 기록의 정리, 이력 표의 월 파티션 | #12 |
| 퇴사자의 `Person` 가명 처리. 액션 기록에는 `person:<id>` 키만 있어 이 작업과 겹치지 않음 | #17 |
| 제안 API, 승인·실행 기록을 받는 API, 화면에서의 지우기 | #31 |
| 복구 리허설에서 검사 명령을 실행하고 실패를 경보로 올리는 일 | bot-deploy#39 |
| 링크 표의 연쇄. 아래 「한계」 | 없음 |

## 정한 것

| 항목 | 정한 것 | 이유 |
|---|---|---|
| 본문을 두는 곳 | 이미 있는 `obj_proposal`, `obj_approval`, `obj_execution`, `obj_outcome`과 새 표 `proposal_event` | 본문을 따로 복사하면 지울 곳이 늘어남 |
| 연쇄 | 새 표 `action_log` 하나. 다섯 표의 기록이 한 줄로 이어짐 | 표마다 연쇄를 두면 승인과 실행의 앞뒤를 증명하지 못함 |
| 연쇄와 본문의 연결 | 새 표 `action_ref`에 참조 ID, 기록 ID, 솔트를 둠 | 이 행을 지우면 연쇄의 해시로 본문을 짐작해 맞춰 볼 수 없음. 객체 ID도 연쇄에 남지 않음 |
| 연쇄에 더하는 방법 | 본문 표의 `AFTER INSERT` 제약 트리거. 함수는 표 소유자 권한으로 실행됨 | API가 연쇄를 빠뜨리거나 직접 쓸 수 없음. API 역할은 `action_log`에 `INSERT`도 없음 |
| 연쇄에 더하는 때 | 커밋 직전(`DEFERRABLE INITIALLY DEFERRED`) | 머리 행의 잠금이 커밋 처리 동안만 이어짐. 문장을 실행할 때 잠그면 트랜잭션이 끝날 때까지 다른 기록이 모두 기다림 |
| 순서 | `action_log_head`의 한 행을 `UPDATE`로 잠그고 번호와 해시를 바꿈 | 시퀀스는 롤백 때 번호가 비고 커밋 순서와 어긋남 |
| 액션 종류 | `<기록>:<액션 유형 ID>`. `Finding`의 판정은 `outcome`, 지웠다는 행은 `erase` | 본문을 지운 뒤에도 무엇에 관한 기록이었는지 남음. `CHECK`가 자유로운 글을 거부함 |
| 상태 바뀜 | `proposal_event`를 더하면 트리거가 `obj_proposal.status`를 바꿈. API 역할은 `status`에 `INSERT`도 없음 | `Proposal[status=pending]` 질의가 그대로 동작하고, 사건 없이 상태를 적을 수 없음 |
| 지우기 | DB 소유자만 부르는 함수 `erase_action(<기록 ID>)`. 지웠다는 행을 연쇄에 더함 | `DELETE`만 하면 이력 트리거가 지운 본문을 `_history`에 복사함. 지웠다는 행이 있으면 몰래 지운 것과 구별됨 |
| 검사 | Go로 해시를 다시 계산하는 `cmd/action-log verify` | DB의 함수가 바뀌어도 드러남. #11의 덤프도 같은 함수로 검사함 |

## 연쇄의 형식

`action_log`의 한 행

| 열 | 내용 |
|---|---|
| `seq` | 1부터 빈 번호 없이 이어짐. 커밋 순서와 같음 |
| `ref` | 무작위 UUID v4. `erase` 행은 지운 기록의 `ref` |
| `kind` | `proposal:block_ip`, `proposal_event:block_ip`, `approval:block_ip`, `execution:block_ip`, `outcome:block_ip`, `outcome`, `erase` |
| `digest` | `sha256(솔트 32바이트 ‖ 본문)`. `erase`는 0이 32바이트 |
| `prev_hash` | 앞 행의 `hash`. 첫 행은 0이 32바이트 |
| `hash` | 아래 |

```text
hash = sha256("bot-loop/action-log/v1\0" ‖ seq(8바이트, 빅 엔디언) ‖ prev_hash(32) ‖ ref(16) ‖ digest(32) ‖ kind(UTF-8))
```

- 길이가 변하는 값은 맨 뒤의 `kind` 하나라 필드의 경계가 섞이지 않음
- 시각은 넣지 않음. 이슈 댓글이 연쇄의 내용을 참조 ID, 액션 종류, 해시로 한정함. 시각은 본문에 있음
- 솔트는 `gen_random_uuid()` 둘을 이은 32바이트(무작위 244비트). `pgcrypto`의 `gen_random_bytes`는 확장이 필요해 쓰지 않음

본문은 행의 `to_jsonb` 결과에서 아래를 뺀 `jsonb`의 글(`action_body()`)

| 빼는 것 | 이유 |
|---|---|
| 맨 위 단계의 빈 값 | 속성을 나중에 더하면 옛 행에도 빈 열이 생겨 해시가 달라짐. `params` 안의 `null`은 남음 |
| `valid_from`, `Proposal`의 `status` | 트리거가 나중에 바꾸는 열 |

- `timestamptz`의 글은 세션의 시간대를 따르므로 트리거와 검사 모두 UTC로 고정함
- 고정값(`TestSum_Golden`). `ref`는 `00000000-0000-4000-8000-000000000001`

| 행 | `hash` |
|---|---|
| `seq` 1, 첫 행, `digest`는 `sha256("abc")`, `kind`는 `proposal:block_ip` | `82aa5564f15a98a665bb0b6dff82e1891b3123f3787c1aff4ed54ce6e8f17719` |
| `seq` 2, 앞 행은 위, `digest`는 0, `kind`는 `erase` | `4bd36bf98765ee07f172a3439b83db4ffecbbf4b306967b8251613751bd3851b` |

## 상태

`obj_proposal.status`는 `pending`으로 시작하고 `proposal_event`를 더할 때만 바뀜.

| `status` | 뜻 | 다음 |
|---|---|---|
| `pending` | 승인을 기다림. 승인 버튼의 거부(`self_approval` 등)처럼 상태가 그대로인 사건도 이 값과 `refusal`로 남김 | 아래 전부 |
| `approved` | 승인 문서가 나감 | `rejected`, `refused`, `expired`, `executed`, `failed` |
| `refused` | 검증 규칙이 거부함 | 없음 |
| `rejected` | 승인자가 거절함 | 없음 |
| `expired` | 기한이 지남 | 없음 |
| `executed`, `failed` | 실행 결과 | 없음 |

- 순서가 바뀌어 늦게 온 사건도 기록하고 연쇄에 넣음. 지금 상태는 뒤로 돌아가지 않고, 끝난 상태는 먼저 온 것이 남음
- `refusal`은 `self_approval`, `validation:mute_of_alert` 같은 코드만 받음. 오류 문구는 넣지 못함
- `status`의 값 목록을 늘릴 때는 새 마이그레이션에서 `CHECK`를 바꿈. 정의(`types/proposal.yaml`)의 `status`는 `string` 그대로 둠

## `migrations/0004_action_log.sql`

아래 그대로임. 번호는 구현할 때 main의 마지막 번호 다음으로 맞춤. 작업 정의의 `0002_action_log.sql`은 번호가 이미 쓰여 따르지 않음.

```sql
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
```

- 이미 액션 기록이 있는 DB에서는 실패함. 연쇄에 없는 기록이 섞인 채 시작하는 일을 막음. 액션 기록을 쓰는 서비스(#31)가 아직 없어 정상 배포에서는 걸리지 않음
- `UPDATE ... RETURNING old.hash`는 PostgreSQL 18부터 됨([문서](https://www.postgresql.org/docs/18/dml-returning.html)). bot-deploy가 요구하는 버전도 18 이상임
- `READ COMMITTED`에서 앞 트랜잭션이 머리 행을 바꿨으면 뒤의 `UPDATE`는 커밋을 기다렸다가 바뀐 행으로 다시 계산함([문서](https://www.postgresql.org/docs/18/transaction-iso.html#XACT-READ-COMMITTED))
- 제약 트리거는 `SET CONSTRAINTS ... IMMEDIATE`로 앞당길 수 있음([문서](https://www.postgresql.org/docs/18/sql-set-constraints.html)). 앞당겨도 연쇄는 맞고 잠금만 길어짐

## 권한

`store/objects.go`가 만드는 `sql/grants.sql`에 넣고 `migrations/0005_grants.sql`로 복사함.

| 표 | `ontology_api` | 그 밖의 서비스 역할 |
|---|---|---|
| `proposal_event` | `SELECT`, `INSERT (id, proposal, status, refusal, actor, occurred_at)` | 없음 |
| `action_log`, `action_log_head`, `action_ref` | 없음 | 없음 |
| `obj_proposal` | 지금과 같고 `INSERT`에서 `status`만 뺌 | 지금과 같음 |
| `obj_approval`, `obj_execution`, `obj_outcome` | 지금과 같음(`SELECT`, `INSERT`) | 지금과 같음 |

- 권한을 거두는 `DO` 블록의 대상에 위 네 표를 더함. 손으로 준 권한이 다음 적용 때 사라짐

```sql
         WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p')
           AND (relname ~ '^(obj|link)_' OR relname IN ('proposal_event', 'action_log', 'action_log_head', 'action_ref'))
```

- `preamble`의 끝에 한 줄을 더함

```sql
GRANT SELECT, INSERT (id, proposal, status, refusal, actor, occurred_at) ON proposal_event TO ontology_api;
```

- `objectGrants`는 `const projected = "Proposal.status"`와 같은 속성을 쓰는 열에서 뺌. 읽는 열에는 남김
- `action_log`의 검사와 `erase_action`은 DB 소유자(`ontology`)나 그 권한을 받은 비상 접속 역할로 실행함

## 쓰는 쪽의 규칙

#31과 뒤 작업이 지킬 것

- 본문 표에 `INSERT`만 하면 됨. 연쇄와 `action_ref`는 DB가 채움
- `obj_proposal`에 `status`를 적지 않음. 접수 때 거부한 제안은 같은 트랜잭션에서 `proposal_event(status='refused', refusal='validation:...')`를 더함
- `Approval.proposal`, `Execution.proposal`, `proposal_event.proposal`은 이미 있거나 같은 트랜잭션에 있는 제안의 객체 ID. `Outcome.subject`는 `proposal:`로 시작하면 제안으로 봄
- `proposal_event.id`는 `proposal_event:<보낸 쪽의 사건 키>`. 같은 사건을 다시 받으면 같은 ID가 되게 하고 `ON CONFLICT DO NOTHING`으로 씀. 더하지 않은 행은 연쇄에도 들어가지 않음
- 격리 수준은 기본값 `READ COMMITTED`. `REPEATABLE READ` 이상에서는 다른 기록이 먼저 커밋되면 `40001`로 실패함
- 오류가 `INSERT`에서 나지 않고 `COMMIT`에서 날 수 있음. 커밋 오류를 확인하지 않으면 기록되지 않은 제안을 기록된 것으로 처리하게 됨

| SQLSTATE | 때 | 할 일 |
|---|---|---|
| `23503` | 가리키는 제안이 없음(지운 제안 포함) | 거부. 재시도하지 않음 |
| `23514` | `status`, `refusal`, `proposal_event.id`의 형식이나 액션 유형 ID가 틀림 | 거부. 보낸 쪽의 결함 |
| `23505` | 기록 ID가 이미 있음 | 같은 사건의 재전송으로 처리 |
| `40001`, `40P01` | 직렬화 실패, 교착(지우기와 겹침) | 트랜잭션 전체를 다시 실행 |
| `42501` | 권한 없음 | 결함. 재시도하지 않음 |

- 어느 오류든 본문과 연쇄가 함께 롤백됨

## 지우기

```sql
SELECT erase_action('proposal:<ID>');   -- 지운 기록의 수
```

- 제안을 주면 거기 딸린 사건, 승인, 실행, 판정까지 지움. 다른 기록의 ID를 주면 그 기록만 지움
- 지우는 것: 본문 행, 그 표의 `_history`, 기록에서 나가는 링크와 그 `_history`, `action_ref`
- 남는 것: 연쇄의 행과 `erase` 행. 어떤 종류의 기록이 몇 번째였고 지워졌는지만 알 수 있음
- 없는 ID면 `P0002`로 실패함
- 지우는 중에 같은 제안에 기록을 더하던 트랜잭션이 있으면 그 커밋을 기다렸다가 함께 지움. 뒤에 온 것은 `23503`으로 실패함
- 이 함수가 지우지 못하는 복사본: 액션이 만든 객체의 속성(`IpBlock.reason`, `Mute.reason`), bot-record span의 `bot.proposed_action`, bot-approval의 승인자, 검색 색인, 시점 복구 백업(35일)과 아직 비우지 않은 디스크 페이지. 백업은 #11, 검색 색인은 #30의 절차에 넣음

## Go 공개 인터페이스

`actionlog/chain.go`. DB를 모름

```go
// Package actionlog는 액션 기록의 해시 연쇄를 검사함. 규칙은 docs/design/object-store.md에 있음.
package actionlog

type Hash [32]byte

// Row는 연쇄의 한 행.
type Row struct {
	Seq                int64
	Ref                [16]byte
	Kind               string
	Digest, Prev, Hash Hash
}

func (r Row) Sum() Hash // 형식대로 다시 계산한 hash

// Point는 연쇄의 한 자리. 글로는 <번호>:<16진 64자>.
type Point struct {
	Seq  int64
	Hash Hash
}

func ParsePoint(s string) (Point, error)
func (p Point) String() string

// Break는 어긋난 자리 하나. Record는 본문 검사에서만 채움.
type Break struct {
	Code   string
	Seq    int64
	Record string
}

// VerifyChain은 start 다음 행부터 차례로 봄. 어긋난 뒤에도 끝까지 봄. 돌려주는 Point는 마지막 행.
func VerifyChain(rows iter.Seq2[Row, error], start Point, anchors ...Point) (Point, []Break, error)
```

`actionlog/postgres.go`

```go
type Report struct {
	Head   Point // 마지막 행
	Rows   int64 // 본 행의 수. erase 포함
	Erased int64 // erase 행의 수
	Breaks []Break
}

// Verify는 DB의 연쇄를 봄. bodies면 본문까지 맞춰 봄. 오류는 검사하지 못했다는 뜻이고 어긋남은 Report에 있음.
func Verify(ctx context.Context, conn *pgx.Conn, start Point, anchors []Point, bodies bool) (Report, error)
```

- `Verify`는 `REPEATABLE READ`, `READ ONLY` 트랜잭션 하나에서 모두 읽음. 문장마다 스냅숏이 다르면 검사하는 동안 더해진 행 때문에 머리가 어긋나 보임
- 연쇄는 `seq` 순서로 한 행씩 읽음. 전체를 메모리에 올리지 않음
- 본문 검사는 솔트와 `action_body()`의 글을 읽어 SHA-256을 Go에서 계산함. 글을 만드는 일은 DB 함수에 맡기므로 세션 시간대를 UTC로 둠
- 새 의존성은 `github.com/jackc/pgx/v5` v5.13.0 하나. bot-deploy의 `bot-migrate`와 같은 버전

어긋남의 코드

| 코드 | 뜻 | 검사 |
|---|---|---|
| `seq_gap` | 앞 행의 다음 번호가 아님 | 연쇄 |
| `prev_mismatch` | 번호는 이어지는데 `prev_hash`가 앞 행의 `hash`와 다름 | 연쇄 |
| `hash_mismatch` | 행의 내용으로 계산한 값과 `hash`가 다름 | 연쇄 |
| `head_mismatch` | 마지막 행이 `action_log_head`와 다름 | 연쇄 |
| `anchor_mismatch`, `anchor_missing` | `-anchor`로 준 번호의 해시가 다르거나 그 행이 없음 | 연쇄 |
| `body_changed` | 본문의 해시가 `digest`와 다름 | 본문 |
| `body_missing` | 본문이나 `action_ref`가 없는데 `erase` 행이 없음 | 본문 |
| `body_unlogged` | 본문은 있는데 연쇄에 없음. `Seq`는 0이고 `Record`에 기록 ID | 본문 |
| `erased_body_left` | `erase` 행이 있는데 `action_ref`가 남아 있음 | 본문 |
| `status_mismatch` | `obj_proposal.status`가 사건을 연쇄 순서로 적용한 값과 다름 | 본문 |

## `action-log verify`

```sh
go run ./cmd/action-log verify                                  # 연쇄만
go run ./cmd/action-log verify -bodies -anchor 1204:82aa55...   # 본문까지, 앞서 적어 둔 자리와 비교
```

| 인자 | 뜻 |
|---|---|
| `-bodies` | 본문도 맞춰 봄. 연쇄만 옮긴 DB(#11의 덤프)에서는 쓰지 않음 |
| `-anchor <번호>:<해시>` | 그 행의 해시가 같아야 함. 여러 번 줄 수 있음 |
| `-after <번호>:<해시>` | 그다음 행부터 봄. 앞부분을 정리한 연쇄에 씀 |

- 접속 정보는 `PG*` 환경 변수에서 읽음([`pgconn.ParseConfig`](https://pkg.go.dev/github.com/jackc/pgx/v5/pgconn#ParseConfig)). `sslmode`의 기본값은 라이브러리를 따르므로 운영에서는 `PGSSLMODE=verify-full`을 줌
- 표준 출력에 어긋남마다 `<코드> <번호> <기록 ID>` 한 줄(기록 ID는 있을 때만), 마지막에 `행 <수>개, 지운 기록 <수>개, 머리 <번호>:<해시>`
- 본문, 솔트, 서버 오류의 `DETAIL`은 찍지 않음

| 종료 코드 | 때 |
|---|---|
| 0 | 어긋남 없음 |
| 1 | 어긋남이 하나 이상 |
| 2 | 잘못된 인자 |
| 3 | 접속이나 읽기에 실패해 검사하지 못함. 표준 오류에 이유 |

- 1과 3을 나눈 이유: 변조와 접속 장애는 대응하는 사람이 다름
- 마지막 줄의 머리 값을 DB 밖에 적어 두고 다음 검사에서 `-anchor`로 줌. 매일 적는 일은 #11의 덤프가 맡음

## 한계

- DB 소유자는 트리거를 끄고 연쇄 전체를 다시 계산할 수 있음. DB 안의 값만으로는 드러나지 않고 DB 밖에 둔 `-anchor`와 비교해야 드러남. #11이 나오기 전에는 이 비교가 자동으로 되지 않음
- 링크 표(`approval_of`, `execution_of`, `outcome_of`, `proposal_targets`, `proposed_in`)는 연쇄에 없음. 앞의 셋은 본문의 `proposal`과 `subject`에, 대상은 `params`에 같은 값이 있음. `proposed_in`만 본문에 없어 bot-record의 trace와 맞춰 봐야 함
- 커밋은 머리 행에서 한 줄로 서므로 처리량의 상한은 커밋 하나의 시간이 정함. 동기 복제를 켜면 대기 서버의 응답까지 잠금 안에 들어감
- 액션 유형 ID의 모양만 `CHECK`가 봄. 정의에 있는 유형인지는 #31의 API가 확인함

## 고칠 파일

| 파일 | 바꾸는 것 |
|---|---|
| `migrations/0004_action_log.sql` | 새 파일. 위 SQL 그대로 |
| `migrations/0005_grants.sql` | 새 파일. 새 `sql/grants.sql`의 복사 |
| `sql/grants.sql` | `go run ./cmd/grants-gen`으로 다시 만듦 |
| `store/objects.go` | 「권한」의 `preamble`과 `projected` |
| `internal/pgtest/pgtest.go` | 새 파일. `//go:build integration`. `store/postgres_test.go`의 `run`, `psql`, `as`, `denied`, `deploy`와 상수를 옮기고 밖에서 쓰는 이름은 대문자로 시작 |
| `store/postgres_test.go` | 옮긴 도우미를 불러 씀. 아래 기대값 둘 |
| `actionlog/chain.go`, `actionlog/postgres.go` | 새 파일. 위 인터페이스 |
| `actionlog/chain_test.go`, `actionlog/postgres_test.go` | 새 파일. 아래 테스트. 뒤의 것은 `integration` 태그 |
| `cmd/action-log/main.go`, `cmd/action-log/main_test.go` | 새 파일. 명령과 인자, 종료 코드 테스트 |
| `go.mod`, `go.sum` | pgx 추가 |
| `.github/workflows/ci.yml` | `migrate` 작업의 명령을 `go test -p 1 -count=1 -tags integration ./migrate/... ./store/... ./actionlog/...`로 |
| `README.md` | 「검사」 절의 `migrate` 작업 설명에 `actionlog`와 `-p 1`, `action-log verify` 사용법 |
| `docs/design/object-store.md` | 「액션 기록의 연쇄」 절(형식, 상태, 지우기, 검사)을 더하고, 권한 표에 `proposal_event`와 연쇄 표를 넣고, 「뒤 이슈에서 정할 것」에서 `Proposal.status` 행을 지움 |
| `docs/design/architecture.md` | 「표 모양」의 액션 기록 줄과 「DB 역할」의 `ontology_api` 줄을 실제 표 이름에 맞춤 |
| `docs/design/action-types.md` | 「공통 감사 필드」의 `refusal`이 `proposal_event`에 있다는 것 |

- `-p 1`이 필요한 이유: `store`와 `actionlog`의 테스트가 같은 서버에 같은 이름의 DB와 역할을 만듦. 빠뜨리면 `CREATE DATABASE`가 실패해 드러남
- `types/`, `links/`, `migrations/0001`~`0003`, `store/objects_test.go`, `migrate/`는 고치지 않음
- #13(이전 버전 API의 호환 CI)도 `.github/workflows/ci.yml`을 고침. 이 작업은 `migrate` 작업의 명령 한 줄만 바꾸고 새 작업은 #13이 더함

`store/postgres_test.go`에서 기대값이 달라지는 곳

| 테스트 | 바꾸는 것 |
|---|---|
| `이력` | 표마다 실행하는 문장 전체를 `BEGIN; ... ROLLBACK`으로 감쌈. 견본 값의 `proposal`이 없는 제안이라 커밋하면 연쇄 트리거가 거부함. 비교하는 값과 단언은 그대로 |
| `역할별_권한` | 원하는 목록에 `proposal_event`의 `INSERT` 여섯 열과 `SELECT` 일곱 열을 더하고 `obj_proposal`의 `status` `INSERT`를 뺌. 모든 표를 도는 검사라 `action_log` 세 표에 권한이 생기면 여기서도 실패함 |

## 테스트

`actionlog/chain_test.go`(DB 없이)

- `TestSum_Golden`: 위 고정값 둘
- `TestVerifyChain`: 행 넷의 연쇄에서 하나씩 고치거나 뺀 사례와 원하는 `Break` 목록. 어긋난 행 뒤의 정상 행은 보고하지 않음
- `TestParsePoint`: 번호 없음, 음수, 짧은 해시, 16진이 아닌 글

`cmd/action-log/main_test.go`(DB 없이)

- 틀린 하위 명령, 틀린 `-anchor`는 2, 닿지 않는 서버는 3, 어긋남이 든 `Report`는 1, 없는 `Report`는 0
- 출력에 어긋남의 줄과 마지막 줄이 정한 모양으로 나옴

`actionlog/postgres_test.go`의 `TestPostgres` 아래. DB는 `pgtest.Deploy`가 배포 순서대로 만들고, 쓰기는 `ontology_api`로 접속해서 함

| 하위 테스트 | 하는 일 |
|---|---|
| `동시_추가` | 접속 8개가 제안과 사건을 50번씩 커밋하는 동안 `Verify(bodies)`를 20번 돌림. 매번 어긋남이 없고 끝난 뒤 800행이 1부터 800까지 이어짐 |
| `머리_잠금은_커밋_때만` | 제안을 더하고 커밋하지 않은 트랜잭션이 있어도 다른 접속이 `lock_timeout` 2초 안에 커밋함 |
| `머리_행_없음` | 머리 행을 지우면 기록을 더할 수 없음 |
| `개인정보` | 가짜 이름과 전화번호를 `params`와 `reason`에 넣고 `action_log`를 글, 글의 16진, 솔트 없는 SHA-256으로 찾아 0건. 솔트 없는 본문 해시와도 같지 않음. 제안을 지운 뒤 `public`의 모든 표를 같은 글과 기록 ID로 찾아 0건이고 `Verify(bodies)`가 통과 |
| `지운_본문` | 본문 표의 행을 `erase_action` 없이 `DELETE`해도 연쇄 검사는 통과하고 본문 검사는 `body_missing`. `action_ref`만 지웠을 때도 같음 |
| `지우기와_겹친_추가` | 승인을 더하고 `SET CONSTRAINTS ALL IMMEDIATE`까지 한 트랜잭션이 열린 채로 `erase_action`을 부르고 커밋함. 승인이 남지 않음 |
| `지우기_거부` | `ontology_api`의 호출은 `42501`, 없는 ID는 `P0002` |
| `종류` | 액션 유형 자리에 한글 이름, 빈칸이 든 글, 빈 글을 넣으면 `action_log_kind_check`로 실패하고 본문도 남지 않음 |
| `상태` | `pending`, `executed`, 늦게 온 `approved`, `failed` 순서로 더해 `executed`가 남음. 쓰는 접속의 시간대는 `America/Los_Angeles` |
| `제안_없는_기록` | 없는 제안의 사건, 승인, 실행, 판정이 `23503` |
| `판정` | `Finding`의 판정은 `outcome`, 제안의 판정은 `outcome:block_ip`로 남음 |
| `다시_온_사건` | 같은 ID를 `ON CONFLICT DO NOTHING`으로 두 번 넣어 연쇄에 한 행 |
| `변조` | 소유자로 고친 뒤 원하는 코드와 번호가 정확히 나오는지 봄: 종류 변경(`hash_mismatch`), 행 삭제(`seq_gap`), 해시까지 다시 계산한 변경(다음 행의 `prev_mismatch`), 마지막 행 삭제(`head_mismatch`), 머리까지 맞춘 마지막 행 삭제(`anchor_missing`), 다른 `-anchor`(`anchor_mismatch`), 앞부분 정리 뒤 `-after`(통과) |
| `본문_변조` | 요청자 변경(`body_changed`), 상태 변경(`status_mismatch`), 트리거를 끄고 넣은 제안(`body_unlogged`), 열을 하나 더한 표(통과) |
| `권한` | `../sql/grants.sql`을 다시 적용한 뒤 여덟 표의 `UPDATE`와 `DELETE`, 연쇄 표 셋의 `INSERT`, `obj_proposal`의 `status` `INSERT`가 `ontology_api`에서 `permission denied` |

- `권한`이 `../sql/grants.sql`을 다시 적용하는 이유: `Deploy`의 마지막 단계인 bot-deploy의 SQL이 `proposal_event`의 `UPDATE`, `DELETE`를 거둠. 그대로 두면 이 저장소가 실수로 준 권한이 가려져 테스트가 통과함

안전장치를 빼면 실패해야 하는 테스트

| 안전장치 | 빼는 방법 | 실패하는 테스트 |
|---|---|---|
| UPDATE·DELETE 권한 없음 | `preamble`의 `proposal_event`에 `UPDATE`나 `DELETE`를 더함. `action_log`에 권한을 줌 | `권한`, `store`의 `역할별_권한` |
| UPDATE·DELETE 권한 없음 | `objectGrants`에서 액션 기록의 예외를 지움 | `store`의 `역할별_권한`, `TestGrantsKeepsActionRecordsAppendOnly` |
| 사건 없이 상태를 적지 못함 | `projected` 예외를 지움 | `권한`, `store`의 `역할별_권한` |
| 연쇄 끊김 검출 | `VerifyChain`의 비교 하나(번호, 앞 해시, 행 해시, 앵커)나 머리 비교를 지움 | `TestVerifyChain`이나 `변조`의 그 사례 |
| 연쇄 끊김 검출 | 본문 표 하나의 트리거를 뺌 | `개인정보`, `제안_없는_기록` |
| 동시 추가 때 연쇄 순서 보존 | 머리 행을 `UPDATE` 전에 잠금 없이 읽음 | `동시_추가` |
| 머리 행 잠금 범위 | `INITIALLY DEFERRED`를 `INITIALLY IMMEDIATE`로 | `머리_잠금은_커밋_때만` |
| 한 스냅숏에서 검사 | `READ COMMITTED`로 읽음 | `동시_추가` |
| 솔트 | `digest`를 본문만으로 계산 | `개인정보` |
| 연쇄에 자유로운 글 금지 | `action_log_kind_check`를 지움 | `종류` |
| 지울 때 복사본까지 지움 | 이력이나 링크의 `DELETE`를 지움 | `개인정보` |
| 지웠다는 행 | `erase` 행을 더하지 않음 | `개인정보` |
| 지우기와 추가의 순서 | `FOR KEY SHARE`나 `FOR UPDATE`를 지움 | `지우기와_겹친_추가` |
| 없는 제안 거부 | `NOT FOUND` 검사를 지움 | `제안_없는_기록` |
| 끝난 상태 유지 | `UPDATE`의 상태 조건을 지움 | `상태` |
| 열을 더해도 옛 해시 유지 | `action_body()`가 빈 값을 남김 | `본문_변조` |
| 시간대 고정 | 트리거 함수의 `SET timezone`을 지움 | `상태` |

- 테스트로 구분되지 않는 것: `INTO STRICT`(빼도 `seq`의 `NOT NULL`이 막음), 함수들의 `SET search_path`(서비스 역할에 객체를 만들 권한이 없음)

## 이슈 완료 조건과 대응

| 조건 | 테스트 |
|---|---|
| API 역할의 UPDATE·DELETE 실패 | `권한` |
| 연쇄 검사 테스트 | `변조`, `본문_변조`, `TestVerifyChain` |
| 본문 표의 행을 지운 뒤에도 연쇄 검사 통과 | `지운_본문`, `개인정보` |
| 가짜 개인정보를 넣고 연쇄 표를 검색해 0건 | `개인정보` |

구현 PR이 위를 모두 채우면 `Closes #10`으로 엶.

## 검증 명령

```sh
go mod tidy
test -z "$(gofmt -l .)" && go vet ./... && golangci-lint run ./... && golangci-lint run --build-tags=integration ./...
go run ./cmd/migrate-gen -check -base origin/main
go test ./...
go test -race -p 1 -count=1 -tags integration ./migrate/... ./store/... ./actionlog/...
```

- 마지막 명령은 `PGHOST`, `PGPORT`, `PGUSER`, `PGPASSWORD`가 가리키는 버려도 되는 Postgres 18 서버와 `psql`이 필요함. 서버의 `ontology` DB와 역할을 만들고 지움
- 출력에 `SKIP`이 없어야 함

## 기존 문서와 다른 점

| 자리 | 적힌 내용 | 이 계약 |
|---|---|---|
| `architecture.md` 「표 모양」 | 표 `proposal`, `approval`, `execution`, `outcome`의 행마다 앞 행 해시 | 본문은 #9가 만든 `obj_*` 표, 해시는 `action_log`. 이슈 댓글의 분리 요구를 따름 |
| ADR-0003 「감사 기록 보관」 | 액션 기록 표의 행마다 앞 행 해시 | 같음. 결정(추가 전용, 연쇄, WORM)은 그대로이고 해시를 두는 표만 다름. ADR은 고치지 않음 |
| bot-deploy `sql/roles/ontology.sql` | `UPDATE`, `DELETE`를 거두는 표가 `proposal`, `proposal_event`, `approval`, `execution`, `outcome` | 실제로 있는 이름은 `proposal_event` 하나. 아래에 넘김 |

## 다음 작업에 넘기는 것

- bot-deploy: `sql/roles/ontology.sql`의 목록에 `obj_proposal`, `obj_approval`, `obj_execution`, `obj_outcome`, `action_log`, `action_log_head`, `action_ref`를 더함. 그 전까지 이 표들은 이 저장소의 `sql/grants.sql`만 막음
- bot-deploy#39: 복구한 DB에서 `action-log verify -bodies`를 실행하고 종료 코드 1과 3을 따로 알림
- #11: 내보낼 표는 `action_log` 하나. 내보내는 역할과 그 `SELECT`를 더함. 덤프의 마지막 행이 다음 검사의 `-anchor`이고, 덤프를 읽는 검사는 `VerifyChain`에 행을 넘김
- #12: 기간이 지난 본문은 `erase_action`으로 지움. 연쇄의 앞부분은 #11이 내보낸 번호까지만 지우고 그 자리를 `-after`로 남김
- 액션 기록 유형(`Proposal` 등)의 속성은 보관 기간 안에 정의에서 지우지 않음. 열이 없어지면 그 값이 있던 기록이 모두 `body_changed`가 됨
- #31: 위 「쓰는 쪽의 규칙」

## 확인한 것

- 위 SQL과 같은 구조의 Go 검사를 저장소 밖 사본에 만들어 PostgreSQL 18.7(맥, arm64)에서 돌림. 사본은 저장소에 넣지 않음
  - bot-deploy의 역할 SQL, `bot-migrate`, 접속 권한 SQL을 배포 순서대로 적용한 DB에서 `0004`, `0005`가 적용되고, 위 두 기대값을 바꾼 `store`의 테스트와 `migrate`의 테스트가 통과함
  - `migrate-gen -check`가 통과함
  - 「안전장치를 빼면」 표의 SQL, 권한, 스냅숏 항목을 하나씩 빼 적힌 테스트가 실패하는 것을 확인함. `VerifyChain`의 비교를 하나씩 지우는 확인은 하지 않음
- 고정값 둘은 SQL 함수와 Go에서 따로 계산해 같음
- 같은 ID를 `ON CONFLICT DO NOTHING`으로 두 번 넣으면 연쇄에 한 행, 액션 기록이 있는 DB에 `0004`를 적용하면 실패함
- 접속 8개로 400번 커밋하는 데 0.24초. 맥의 로컬 디스크이고 복제가 없는 값이라 운영의 처리량으로 쓰지 않음

## 확인하지 못한 것

- 동기 복제를 켠 운영 구성의 커밋 시간과 그때의 처리량 [미측정]. 측정은 #39
- 기록이 수백만 행일 때 `verify -bodies`에 걸리는 시간 [미측정]
- `cmd/action-log`와 `Break.Record`는 프로토타입에 없음. 형식만 정함
- `jsonb`를 글로 바꾼 결과가 다음 메이저 버전에서도 같은지 [미확인]. 메이저 업그레이드 앞뒤로 `verify -bodies`를 실행하면 드러남
- 삭제와 보관 기간의 법적 근거. 사람 이슈 #2에서 정함
