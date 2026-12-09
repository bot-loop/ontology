# ontology

software-factory가 남긴 저널을 객체와 링크로 읽는 도구다. 읽기만 한다.

| 온톨로지의 말 | 여기서 뜻하는 것 | 지금 상태 |
|---|---|---|
| 객체 | 저널 표의 행을 key로 묶은 것: 일감(task), 실행(run), 단계(step), 점검(check) | 있음 |
| 링크 | 한 객체의 열 값이 다른 객체의 key인 것: 실행 → 일감, 단계 → 실행, 점검 → 그 점검으로 만든 일감 | 있음 |
| 액션 | 객체를 바꾸는 정해진 동작 | 없음 |

무엇이 객체이고 링크인지는 코드가 아니라 `schema.yaml`에 적는다.

## 쓰기

```sh
go build -o bin/ontology .
bin/ontology types                                   # 객체 종류와 링크
bin/ontology -d <프로젝트>/.factory/journal.db check  # 스키마의 표와 열이 저널에 있는지
bin/ontology -d <저널> list run                      # 실행 전부
bin/ontology -d <저널> list run outcome=escalated    # 사람 확인이 필요해 멈춘 실행
bin/ontology -d <저널> list run settled=closed       # 올렸지만 병합 없이 닫힌 실행
bin/ontology -d <저널> list run bug=1 outcome=escalated  # 사람에게 넘어간 결함 일감
bin/ontology -d <저널> list step name=verify ok=0    # 실패한 검증 단계
bin/ontology -C ~/projects list run outcome=escalated  # 모든 프로젝트에서 사람 확인이 필요해 멈춘 실행
bin/ontology -C ~/projects check                       # 모든 프로젝트의 저널이 스키마와 맞는지
bin/ontology -d <저널> count run outcome             # 결과별 실행 수
bin/ontology -d <저널> count step name ok=0          # 어느 단계가 자주 실패하나
bin/ontology -d <저널> count run settled outcome=published  # 올린 실행이 병합됐나 닫혔나
bin/ontology -C ~/projects count run outcome         # 프로젝트별로 나눠서
bin/ontology -d <저널> show task T-2                 # 일감 하나와 그 일감의 실행들
bin/ontology -d <저널> show run 2                    # 실행 하나, 그 일감, 그 단계들
```

`count <종류> <열> [속성=값 ...]`은 조건에 맞는 객체를 그 열의 값별로 센다. 많은 값부터, 수가 같으면 값의 순서로 나온다.

```
$ bin/ontology -C ~/projects count step name ok=0
project	name	count
api-server	verify	4
api-server	agent	1
web-app	agent	1
```

세는 것은 표의 행이 아니라 객체라서, 수의 합은 같은 조건의 `list`가 보여 주는 줄 수와 같다. 열과 조건에는 그 종류의 key와 속성만 쓸 수 있다. `-C`에서는 프로젝트마다 따로 세고 전체 합은 내지 않는다.

### 다른 도구가 받아 쓰기

`-json`을 명령 앞에 주면 `list`, `show`, `count`가 표 대신 JSON 배열 하나를 낸다. 결과가 없으면 `[]`다.

```
$ bin/ontology -json -C ~/projects count step name ok=0
[
  {"project": "api-server", "value": "verify", "count": 4},
  {"project": "api-server", "value": "agent", "count": 1},
  {"project": "web-app", "value": "agent", "count": 1}
]
$ bin/ontology -json -d <저널> show run 3
[
  {
    "key": "3",
    "properties": {"task_id": "T-3", "outcome": "published", "started_at": "2026-12-08T14:20:00+09:00", ...},
    "links": [
      {"link": "task", "out": true, "type": "task", "keys": ["T-3"]},
      {"link": "run", "out": false, "type": "step", "keys": ["7", "8", "9"]}
    ]
  }
]
```

(위는 줄여 적은 것이다. 실제로는 칸마다 줄을 바꿔 찍는다.)

- `list`와 `show`의 원소는 `key`와 `properties`(속성 이름 → 값)다. `show`는 `links`를 더한다. `out`이 참이면 이 객체가 가리키는 쪽이다.
- `count`의 원소는 `value`와 `count`다.
- `project`는 `-C`일 때만 있다.
- 속성 값은 숫자와 시각도 표에 찍히는 것과 같은 문자열이다. 다만 표와 달리 값 안의 줄바꿈과 탭을 그대로 둔다. `count`의 `count`만 숫자다.
- 오류로 끝나면 표준 출력에는 아무것도 쓰지 않는다.

저널은 읽기 전용으로 연다. software-factory가 돌고 있어도 열 수 있다.

## 스키마

```yaml
objects:
  run:
    table: runs          # 읽을 표
    key: id              # 이 열의 값이 객체의 이름. 같은 값의 행이 여럿이면 한 객체로 보고 속성은 가장 큰 값을 쓴다
    properties: [task_id, outcome]
    times: [started_at]  # 밀리초 시각으로 읽을 속성
links:
  - {name: task, from: run, column: task_id, to: task}   # run의 task_id가 task의 key
```

이름은 소문자·숫자·`_`만 받는다. 스키마의 이름이 SQL에 그대로 들어가기 때문이다.

software-factory가 저널의 표를 바꾸면 `check`가 실패한다. 그때 `schema.yaml`과 `store_test.go`의 표 정의를 함께 고친다.

## 검사

main에 push할 때와 PR마다 GitHub Actions(`.github/workflows/ci.yml`)가 `.factory.yaml`의 verify와 같은 세 가지를 돌린다: `test -z "$(gofmt -l .)"`, `go vet ./...`, `go test ./...`. Go 버전은 `go.mod`에서 읽는다.

## 아직 없는 것

- 액션. 일감을 `ready`로 올리거나 실행을 다시 시키는 일은 software-factory의 명령과 일감 창구에서 한다.
- 저널 밖의 객체: 검토 요청(PR), 점검, llm-wiki의 페이지. 지금은 실행의 `url` 속성으로만 보인다.
- 프로젝트를 건너는 링크. `-C`는 저널마다 같은 조회를 돌려 이어 보여 줄 뿐이다.
- 열 둘 이상으로 나눠 세기, 프로젝트를 합친 수, 기간별 집계.
- `속성=값`보다 복잡한 조건(기간, 부등호)과 링크를 건너는 조건.

객체를 늘리는 순서는 software-factory를 실제 레포에 붙여 쓰면서 무엇을 자주 묻는지 보고 정한다.

## 확인한 것 (2026-12-09)

- `gofmt`, `go vet`, `golangci-lint` 0건, `go test ./...` 통과.
- `count`와 `-json`은 software-factory의 표 정의대로 만든 저널 두 개에 `-d`와 `-C`로 돌려 보았다. software-factory를 실제로 돌려 얻은 저널로는 아직 해 보지 않았다.
- software-factory로 일감 두 개(하나는 올라감, 하나는 시도를 다 씀)를 돌려 만든 저널에 `check`, `list`, `show`를 실행: 일감에서 실행으로, 실행에서 단계로 링크가 양쪽으로 따라가짐. 없는 객체와 모르는 종류는 오류로 끝남.
