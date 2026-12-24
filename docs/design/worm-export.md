# 액션 기록의 일일 내보내기와 본문 백업

- 이슈: #11. 근거: ADR-0003 「감사 기록 보관」, `object-store.md` 「액션 기록의 연쇄」
- 코드: `worm/`, 명령은 `cmd/action-log`

| 대상 | 버킷 | 담는 것 | 지우기 |
|---|---|---|---|
| 덤프 | Object Lock을 켠 버킷 | `action_log`의 행(번호, 무작위 참조 ID, 액션 종류, 해시) | 5년 동안 누구도 못 함 |
| 본문 백업 | 버전 관리를 켠 적이 없는 다른 버킷 | 기록 ID, 솔트, 본문 | 기록을 지우면 다음 백업이 지움 |

- 본문을 덤프에 넣지 않은 이유: compliance 잠금이 걸린 객체는 보관 기간 안에 지울 수 없어 삭제 요청을 처리하지 못함

## 명령

```sh
action-log export            # 하루에 한 번. 앞 덤프 다음의 연쇄를 오늘 덤프로
action-log verify-export     # 하루에 한 번. 저장소의 덤프를 모두 검사
action-log backup            # 하루에 한 번, 그리고 erase_action을 실행한 직후
action-log restore -bodies   # 마이그레이션만 적용한 빈 DB에 연쇄와 본문을 복원
```

| 환경 변수 | 내용 |
|---|---|
| `PG*` | DB 접속. `verify-export`는 DB에 접속하지 않음 |
| `ACTION_LOG_WORM_BUCKET` | 덤프 버킷 |
| `ACTION_LOG_BODY_BUCKET` | 본문 백업 버킷 |
| `AWS_ENDPOINT_URL_S3`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_CA_BUNDLE` | 저장소 접속. AWS SDK가 읽음. 주소는 버킷 이름을 경로에 넣는 방식 |

| 종료 코드 | 때 |
|---|---|
| 0 | 성공. 어긋남 없음 |
| 1 | 어긋남이 있음. `export`는 덤프를 쓰지 않음. `restore`는 있는 그대로 복원함 |
| 2 | 잘못된 인자나 빈 환경 변수 |
| 3 | 접속, 읽기, 쓰기, 잠금 확인의 실패 |

- 전체 실행 시간의 상한은 명령에 없음. 부르는 쪽에서 정함(쿠버네티스는 `activeDeadlineSeconds`)

## 덤프

이름은 `action-log/<UTC 날짜>.jsonl`. 첫 줄은 머리, 다음 줄부터 행

```json
{"format":"bot-loop/action-log-dump/v1","date":"2026-12-25","prev":{"date":"2026-12-24","sha256":"…"},"after":"1204:…","head":"1310:…","rows":106}
{"seq":1205,"ref":"…","kind":"proposal:block_ip","digest":"…","prev_hash":"…","hash":"…"}
```

| 필드 | 내용 |
|---|---|
| `prev` | 앞 덤프의 날짜와 파일 전체의 SHA-256. 첫 덤프는 `null` |
| `after`, `head` | 담은 구간의 앞자리와 마지막 자리(`<번호>:<해시>`). 기록이 없던 날은 둘이 같고 행이 없음 |

- 하루치만 담음. 전체를 날마다 담으면 5년 뒤 첫 행이 1,800번 넘게 저장됨
- 읽을 때 다시 만든 글과 바이트까지 비교함. 잘린 파일이나 필드가 더 붙은 파일은 `dump_malformed`
- 형식을 바꾸면 `format`의 번호를 올리고 옛 번호도 5년 동안 읽음

`export`의 순서

1. 마지막 덤프와 그 앞 덤프를 읽어 해시와 구간을 맞춰 봄
2. 마지막 덤프의 머리부터 DB의 연쇄를 읽으며 검사함. 이미 내보낸 행을 DB에서 고치거나 지웠으면 여기서 드러남
3. `If-None-Match: *`로 씀. compliance 모드, 날짜는 덤프한 날이 끝나고 5년
4. 같은 버전을 다시 읽어 SHA-256, 잠금 모드, 잠금 날짜를 확인함. 하나라도 다르면 종료 코드 3

- 4가 필요한 이유: 잠금 헤더를 무시하는 저장소에서도 쓰기는 성공함
- 오늘 덤프가 이미 있으면 새로 쓰지 않고 1과 4만 함. 실패한 작업을 같은 날 다시 실행해도 됨
- 잠금은 객체의 새 버전과 삭제 표시를 막지 않음. 모든 버전을 목록에서 보고 맨 처음 버전을 덤프로 읽음

`verify-export`의 코드. 연쇄의 코드(`object-store.md` 「검사」)도 덤프의 날짜와 함께 나옴

| 코드 | 뜻 |
|---|---|
| `dump_malformed` | 정한 모양이 아님 |
| `dump_missing` | 보관 기간이 남은 앞 덤프가 없음 |
| `dump_prev_mismatch` | 앞 덤프의 해시와 다름 |
| `dump_gap` | 앞 덤프의 머리 다음부터가 아님 |
| `dump_stale` | 마지막 덤프가 어제보다 이르거나 덤프가 없음 |
| `lock_missing` | compliance 잠금이 없거나 정한 날짜보다 일찍 풀림 |
| `unexpected_object` | 덮어쓴 버전, 삭제 표시, 이름이 다른 객체 |

- 보관 기간이 지난 앞 덤프는 없어도 됨. 버킷의 수명 주기로 지워도 검사가 통과함
- 마지막 줄의 머리 값을 `action-log verify -anchor`에 주면 DB가 덤프와 같은 연쇄인지 봄

## 본문 백업

- 기록마다 객체 하나. 이름은 `action-body/<참조 ID>.json`이고 기록 ID는 이름에 없음
- 본문은 연쇄가 해시한 글(`action_body()`) 그대로라 복원할 때 `digest`와 맞춰 봄
- `backup`은 백업에 없는 기록을 쓰고, 연쇄에 `erase` 행이 있는 기록의 백업을 지움
- `erase` 행이 없는데 DB에 없는 백업은 지우지 않고 종료 코드 3으로 끝남. 빈 DB에 잘못 접속해도 백업이 남음
- 버킷의 버전 관리가 켜져 있거나 켰다가 멈춘 상태면 실패함. 지운 본문이 옛 버전으로 남기 때문

### 삭제 요청

1. `SELECT erase_action('proposal:<ID>')`(DB 소유자)
2. `action-log backup`. 지운 백업의 수가 1의 결과와 같은지 봄. 아직 백업하지 않은 기록이 있으면 그만큼 적음
3. 시점 복구 백업에는 35일까지 남음. 그 사이에 시점 복구를 하면 1을 다시 실행함
4. 액션이 만든 객체의 속성과 검색 색인은 `object-store.md` 「지우기」

- 2가 실패해도 다음 날의 `backup`이 지움
- 다른 `backup`이 실행 중일 때 지운 기록은 그 실행이 다시 쓸 수 있음. 그것도 다음 실행이 지움

## 복원

- 연쇄가 비어 있는 DB에만 함. 덤프에 어긋남이 있어도 그대로 넣고 종료 코드 1로 알림
- 연쇄에 `erase` 행이 있는 기록은 백업이 남아 있어도 넣지 않음
- 덤프 뒤에 백업한 본문은 연쇄에 없으므로 넣지 않음
- 마지막 덤프 뒤에 지운 기록은 `erase` 행이 덤프에 없어 복원한 DB의 검사에서 `body_missing`으로 나옴
- `Proposal.status`는 사건을 연쇄 순서로 넣으면서 다시 만듦. 이력 표와 링크는 복원하지 않고, `valid_from`은 복원한 시각이 됨
- 복원한 뒤 `action-log verify -bodies`로 확인함. 첫 덤프들이 만료됐으면 남은 첫 덤프의 `after`를 `-after`로 줌

## 권한

역할은 bot-deploy가 만듦. 아직 없어 DB 소유자로 실행해야 함. 역할이 생기면 아래를 `store/objects.go`의 권한에 더함. 테스트는 이 권한만 받은 역할로 실행함

```sql
GRANT SELECT ON action_log, action_log_head TO ontology_export;
GRANT SELECT ON action_log, action_ref, proposal_event, obj_proposal, obj_approval, obj_execution, obj_outcome TO ontology_backup;
GRANT EXECUTE ON FUNCTION action_body(text, jsonb) TO ontology_backup;
SELECT keep_policy(body, 'backup', 'FOR SELECT TO ontology_backup USING (true)')
  FROM unnest('{proposal_event,obj_proposal,obj_approval,obj_execution,obj_outcome}'::regclass[]) AS body;
```

- 본문 표에는 행 보안이 걸려 있음(`authz.md`). 마지막 문장의 정책이 없으면 `ontology_backup`이 0행을 읽고 `backup`이 `본문이 DB에 없음`으로 실패함

| 명령 | 저장소의 권한 |
|---|---|
| `export` | 덤프 버킷의 `ListBucketVersions`, `GetObjectVersion`, `PutObject`, `PutObjectRetention`, `GetObjectRetention` |
| `verify-export`, `restore` | 위에서 `Put*`을 뺀 것 |
| `backup` | 본문 버킷의 `GetBucketVersioning`, `ListBucket`, `PutObject`, `DeleteObject` |
| `restore -bodies` | 본문 버킷의 `GetBucketVersioning`, `ListBucket`, `GetObject` |

## 실패했을 때

| 증상 | 할 일 |
|---|---|
| `export`가 3, 접속이나 쓰기 오류 | 고친 뒤 다시 실행. 며칠 밀려도 다음 덤프가 밀린 행을 모두 담음 |
| `export`가 3, 잠금 오류 | 저장소가 compliance 모드를 지원하는지 확인. 쓴 객체에는 `PutObjectRetention`으로 잠금을 건 뒤 다시 실행 |
| `export`가 1 | DB나 덤프가 바뀜. 변조로 보고 조사. DB는 `action-log verify`, 덤프는 `verify-export` |
| `dump_stale` | 내보내기가 실행되지 않음. 예약 작업을 확인 |

- 종료 코드가 0이 아니면 티켓. `export`가 아예 실행되지 않은 날은 `verify-export`의 `dump_stale`로 드러나므로 둘을 다른 작업으로 예약함

## 저장소

- 테스트의 저장소는 bot-deploy가 쓰는 SeaweedFS 4.23. compliance 모드를 지원함: 버전 삭제, governance 우회 삭제, 보관 단축, 모드 변경, 버킷 삭제를 모두 거부함
- SeaweedFS의 잠금은 S3 API에서만 지켜짐. filer나 볼륨 서버, 디스크에 직접 닿는 사람은 지울 수 있어 로컬 확인용으로만 씀
- 운영 제품은 정해지지 않음. 정한 뒤 그 저장소에서 `worm`의 테스트와 같은 삭제 시도를 해 봄

## 정하지 않은 것

| 항목 | 내용 |
|---|---|
| 13개월이 지난 본문 | #12가 `erase_action`으로 지우면 본문 백업에서도 지워져 5년 동안 남는 것은 연쇄뿐임. 본문까지 5년이 필요한지는 #2에서 정함 |
| 덤프보다 앞 시점으로 복구한 DB | 연쇄가 덤프와 갈라져 `export`가 계속 1로 끝남. 갈라진 자리를 기록하고 다시 잇는 절차가 없음 |
| 예약과 경보 | bot-deploy에 예약 작업 셋과 티켓 경보를 더해야 함 |

## 확인

`worm/dump_test.go`(DB 없이)와 `worm/postgres_test.go`(CI의 `migrate` 작업. Postgres 18과 Docker로 띄운 SeaweedFS).

| 안전장치 | 테스트 |
|---|---|
| 잠금 확인 실패 때 내보내기 실패 | `잠금_확인`: 잠금 헤더를 버리는 저장소, governance로 바꾸는 저장소, 하루 짧게 적는 저장소 |
| 앞 덤프 해시 대조 | `앞_덤프_변조`, `TestAudit` |
| 삭제 거부 | `삭제_거부` |
| 덤프 복원 뒤 연쇄 일치 | `내보내기와_복원` |
| 지운 개인정보 0건 | `개인정보`: 지운 뒤 DB의 모든 표, 본문 백업, 덤프를 글, 16진, SHA-256, 솔트로 검색 |
| 지운 기록이 복원으로 되살아나지 않음 | `되살리지_않음` |
