# ops-board 집계에서 Endpoint 반영

- 이슈: #19. 근거: ADR-0003, `domain-ontology.md`의 `Endpoint`와 `endpoint_of`
- 코드: `collect/endpoint`, `cmd/collector/endpoint.go`, `migrations/0008_endpoint_window.sql`
- 파일 형식과 읽는 규칙은 ops-board `docs/design/tasks/ops-board-2.md`, 전달 방법은 같은 저장소 `docs/design/v0.1.md` #24의 계약임

## 실행

```sh
go run ./cmd/collector endpoint   # 마지막 파일을 한 번 반영하고 끝남. ops-board collect 뒤에 1시간마다 실행함
```

| 환경 변수 | 값 |
|---|---|
| `ENDPOINT_EXPORT_DIR` | ops-board `collect --export-dir`의 폴더. 읽기 전용으로 붙임 |
| `ONTOLOGY_DATABASE_URL` | `ontology_sync`로 접속하는 주소 |
| `ONTOLOGY_DERIVE_DATABASE_URL` | `ontology_derive`로 접속하는 주소. 파생 속성은 이 역할만 쓸 수 있음 |

- 내보낸 파일의 권한은 `0640`(`--file-mode`를 바꾸지 않았을 때). 폴더는 setgid이고 이 명령의 계정을 그 그룹에 넣음. 쿠버네티스에서는 두 파드의 `fsGroup`을 같게 함
- 처음 한 번은 ops-board `collect`를 `--window 336h`(14일)로 실행함. 그 뒤에는 기본값 48시간

| 종료 코드 1과 함께 나오는 말 | 쓴 것 | 할 일 |
|---|---|---|
| `최근 14일에 읽지 않은 시간이 있음` | 읽은 시간은 모두 반영함 | 문구에 나온 `--window`로 `collect`를 다시 실행. 채울 때까지 매번 실패함 |
| `라우트 템플릿이 아닌 경로를 뺌` | 나머지 줄은 모두 반영함 | ops-board의 라우트 검사가 바뀌었는지 봄. `go.mod`의 ops-board가 오래됐으면 올림 |
| `형식이 아님` | 없음 | 문구의 줄 번호와 필드로 ops-board의 버전을 확인 |
| `as_of ...가 DB의 시각보다 늦음` | 없음 | ops-board 서버의 시계를 고침. 5분까지는 받음 |

- 오류에 서비스 이름과 라우트를 적지 않음

## 반영하는 순서

1. 이름순으로 마지막 `endpoint-window.v1.*.jsonl` 하나를 읽고 형식을 모두 확인함
2. 창을 `endpoint_window`에, 파일이 담은 시간을 `endpoint_hour`에 더함
3. 엔드포인트마다 저장된 최근 14일의 창으로 객체, `endpoint_of`, 파생 속성을 씀
4. 14일이 지난 창을 지우고 빠진 시간을 확인함

- 중간에 멈추면 다음 실행이 처음부터 다시 함. 같은 파일을 다시 읽어도 결과가 같음
- 창을 따로 저장하는 이유: 매시간 오는 파일에는 48시간만 있고, 느린 시간을 세려면 `p50_ms_by_hour`에 없는 창별 요청 수가 필요함

| 속성 | 값 |
|---|---|
| `id` | `endpoint:<service>/<method> <route>` |
| `req_per_h`, `error_rate` | 요청이 있던 마지막 창의 요청 수와 오류 비율. 샘플링하는 서비스에서는 받은 span의 수라 실제 요청보다 적음 |
| `source_version` | 그 창의 끝에 `revision` - 1을 나노초로 더한 값. `as_of`가 초까지 같은 정정본도 `revision`이 오르면 반영됨 |
| `observed_at` | 파일의 `as_of`. ops-board가 멈춘 동안 같은 파일을 다시 읽어도 새 값으로 보이지 않게 함 |
| `p50_ms_by_hour`, `p99_ms_by_hour` | `{"2026-12-21T01:00:00Z": 198.368}`. 키는 창의 시작(UTC). 요청이 없던 시간은 키가 없음 |
| `slow_hours_14d` | p50이 300ms 이상이고 요청이 10건 이상인 시간 수 |
| `endpoint_of` | `service:<service>` |

- 최근 14일은 지금까지 읽은 마지막 시간에서 거꾸로 336시간. ops-board의 후보 판정은 업무일 기준이라 그쪽 `slow_hours`와 값이 다를 수 있음
- 300ms, 10건, 14일의 원본은 ops-board `rules/slow.yaml`. `go.mod`의 ops-board 버전과 다르면 `TestOpsBoardRules`가 실패함
- 겹쳐 온 창은 `revision`이 큰 쪽이 남음
- 14일 동안 요청이 없으면 시간별 값은 `{}`, `slow_hours_14d`는 0이 됨. 없어진 엔드포인트인지 알 수 없어 `deleted_at`은 적지 않음

## 파일을 거부하는 경우

- 모르는 `schema`나 필드, `rows`와 다른 줄 수, 머리글에 없는 창, 두 번 나온 창
- 한 시간씩 이어지지 않는 머리글의 `windows`
- 빠졌거나 `null`인 값. p50이 없는 줄을 0ms로, 머리글 `windows`의 빠진 건수를 0건으로 읽지 않음
- 음수인 건수, 1보다 작거나 3,600,000,000,000보다 큰 `revision`. 상한을 넘으면 `source_version`이 다음 창보다 커짐
- 요청이 0건인 줄

라우트 템플릿이 아닌 경로는 그 줄만 뺌. ops-board의 `sketch.CheckRoute`를 그대로 씀. ops-board가 먼저 거부하므로 여기서 걸리면 그쪽의 검사가 빠진 것임. 나머지 엔드포인트까지 멈추지 않도록 파일은 받고 종료 코드로 알림

## 크기

2026-12-24에 노트북의 Postgres 18.7에서 엔드포인트 2,000개(ops-board의 창당 상한), 모든 시간에 요청이 있는 무작위 값으로 잼

| 항목 | 값 |
|---|---|
| 처음 실행(336시간, 파일 145 MiB) | 9.8초 |
| 매시간 실행(48시간, 파일 20 MiB) 세 번 | 5.3초, 5.6초, 13.0초 |
| `endpoint_window` | 114 MB |
| `obj_endpoint_history` | 한 시간에 약 32 MB. 엔드포인트 하나에 약 16 KB |

- 이력이 이전 행 전체를 남겨 시간별 값 336개가 매시간 두 번씩 쌓임. 이 속도로 13개월이면 2,000개는 약 300 GB, 200개는 약 30 GB임
- 실제 엔드포인트 수를 아직 모름. 용량 측정(#39)에서 확인하고, 크면 시간별 값을 이력에서 빼는 것을 정함

## 뒤에 정할 것

| 항목 | 이슈 |
|---|---|
| 1시간 예약, 공유 볼륨, 종료 코드의 티켓 경보 | 없음. bot-deploy에 더해야 함 |
| ops-board가 멈춘 것의 경보. 이 명령은 옛 파일을 다시 읽고 0으로 끝남. `observed_at`과 출력의 `as_of`가 멈춤 | #37 |
| `calls`(servicegraph) | 없음. ops-board가 아직 내보내지 않음 |

## 확인

| 안전장치 | 테스트 |
|---|---|
| 원시 경로 거부 | `TestDecode_RawRoute`, `원시_경로` |
| 빈 시간 창을 0ms로 치지 않음 | `TestGolden`, `TestProperties`, `TestDecode_Rejects`의 `null인_p50`, `빠진_p50`, `요청이_없는_창_줄` |
| 형식이 다른 파일 거부 | `TestDecode_Rejects` |
| 머리글의 빠진 건수를 0으로 읽지 않음 | `TestDecode_RejectsHourCounts`, `TestDecode_Rejects`의 `빠진_rows` |
| `as_of`가 같은 정정본을 객체 속성에도 반영 | `같은_as_of의_정정본`, `TestVersion` |
| 옛 파일이나 작은 `revision`으로 되돌아가지 않음 | `다시_계산` |
| 요청이 끊긴 엔드포인트의 오래된 창을 뺌 | `14일이_지난_창` |
| 빠진 시간을 알림 | `읽지_않은_시간` |
| 앞선 시계의 파일 거부 | `앞선_시계` |

이름만 적은 것은 `collect/endpoint/postgres_test.go`의 `TestPostgres` 아래에 있음. 골든 파일은 ops-board의 `export/testdata/endpoint-window.v1.golden.jsonl`이고 `TestOpsBoardGolden`이 `go.mod`의 버전과 대조함.
