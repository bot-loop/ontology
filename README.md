# ontology

software-factory가 남긴 저널을 객체와 링크로 읽는 도구임. 읽기만 함.

| 온톨로지의 말 | 여기서 뜻하는 것 | 지금 상태 |
|---|---|---|
| 객체 | 저널 표의 행을 key로 묶은 것: 일감(task), 실행(run), 단계(step), 점검(check), 문맥 페이지(context), 그림자 병합 판정(shadow_merge) | 있음 |
| 링크 | 한 객체의 열 값이 다른 객체의 key인 것: 실행 → 일감, 단계 → 실행, 문맥 페이지 → 실행, 그림자 병합 판정 → 실행, 점검 → 그 점검으로 만든 일감 | 있음 |
| 액션 | 조건에 맞는 객체마다 낼 정해진 명령 | 제안만(`act`). 실행은 사람이 함 |

- 무엇이 객체이고 링크인지는 `schema.yaml`에 적음(코드에는 적지 않음).

목차

- [쓰기](#쓰기)
- [액션 제안](#액션-제안)
- [한 주에 한 번 보는 것](#한-주에-한-번-보는-것)
- [스키마](#스키마)
- [검사](#검사)
- [아직 없는 것](#아직-없는-것)
- [확인한 것 (2026-12-09)](#확인한-것-2026-12-09)

## 쓰기

```sh
go build -o bin/ontology .
bin/ontology types                                   # 객체 종류, 속성 설명, 링크
bin/ontology -json version                           # -json 출력 모양의 판 번호(json_contract)
bin/ontology lint types                              # types/, links/의 업무 객체·링크 정의 검사
bin/ontology -d <프로젝트>/.factory/journal.db check  # 스키마의 표와 열이 저널에 있는지, 시각 속성과 숫자 속성이 정수 열인지
bin/ontology -d <저널> list run                      # 실행 전부
bin/ontology -d <저널> list run outcome=escalated    # 사람 확인이 필요해 멈춘 실행
bin/ontology -d <저널> list run settled=closed       # 올렸지만 병합 없이 닫힌 실행
bin/ontology -d <저널> list run bug=1 outcome=escalated  # 사람에게 넘어간 결함 일감
bin/ontology -d <저널> list run outcome=published reminded_at=0  # 올렸고 검토를 기다린다고 알린 적 없는 실행
bin/ontology -d <저널> list run 'reminded_at>=2026-12-01'       # 12월 들어 검토를 기다린다고 알린 실행
bin/ontology -d <저널> list step name=verify ok=0    # 실패한 검증 단계
bin/ontology -d <저널> list run outcome=published 'attempts>=2'  # 올라갔지만 첫 시도에는 실패한 실행
bin/ontology -d <저널> list step ok=0 'attempt>=2'   # 두 번째 시도부터 실패한 단계
bin/ontology -C ~/projects list run outcome=escalated  # 모든 프로젝트에서 사람 확인이 필요해 멈춘 실행
bin/ontology -C ~/projects check                       # 모든 프로젝트의 저널이 스키마와 맞는지
bin/ontology -d <저널> count run outcome             # 결과별 실행 수
bin/ontology -d <저널> count step name ok=0          # 어느 단계가 자주 실패하나
bin/ontology -d <저널> count run settled outcome=published  # 올린 실행이 병합됐나 닫혔나
bin/ontology -d <저널> list run settled=merged 'settled_at>=7d'  # 지난 7일에 병합이 확인된 실행
bin/ontology -C ~/projects count run outcome         # 프로젝트별로 나눠서
bin/ontology -C ~/projects -sum count run outcome 'started_at>=7d'  # 지난 7일의 결과별 수를 모든 프로젝트에서 합쳐서
bin/ontology -C ~/projects count run outcome 'started_at>=2026-12-01'  # 12월 1일부터 시작한 실행을 결과별로
bin/ontology -d <저널> count step name,ok            # 단계 이름과 성공 여부의 짝마다
bin/ontology -C ~/projects -sum count run started_at:week,outcome 'started_at>=4w'  # 온 주 넷과 이번 주의 주마다 결과별 수를 모든 프로젝트에서 합쳐서
bin/ontology -C ~/projects -sum -wide count run started_at:week,outcome 'started_at>=4w'  # 같은 수를 주마다 한 줄에 결과별 칸으로
bin/ontology -C ~/projects -sum -share count run started_at:week,settled outcome=published 'settled!='  # 주마다 결말이 난 검토 요청 가운데 병합된 비율
bin/ontology -C ~/projects -sum -share count step started_at:week,ok name=verify attempt=1 'started_at>=4w'  # 주마다 첫 시도 검증의 통과율
bin/ontology -C ~/projects -sum -stat attempts count run started_at:week 'outcome!=' 'started_at>=4w'  # 주마다 실행당 시도 수의 최소, 중앙값, 최대, 합
bin/ontology -C ~/projects -sum -stat settled_at-ended_at:h count run settled_at:week settled=merged  # 주마다 병합된 검토 요청이 올린 뒤 기다린 시간
bin/ontology -C ~/projects list run outcome=escalated 'started_at>=1w' 'started_at<0w'  # 지난주에 시작해 사람에게 넘어간 실행
bin/ontology -C ~/projects count run started_at:day outcome=escalated 'started_at>=7d'  # 프로젝트별로 날마다 사람에게 넘어간 수
bin/ontology -d <저널> count run settled_at:week settled=merged  # 주마다 병합이 확인된 수
bin/ontology -C ~/projects -sum count run started_at:month,outcome 'started_at>=2026-07-01'  # 7월부터 달마다 결과별 수
bin/ontology -C ~/projects list run outcome=escalated 'started_at>=2026-12-01' 'started_at<=2026-12-07'  # 그 주에 멈춘 실행
bin/ontology -C ~/projects count run outcome 'started_at>=7d'            # 지난 7일에 시작한 실행을 결과별로
bin/ontology -C ~/projects list run outcome=escalated 'started_at>=7d'   # 지난 7일에 어느 레포에서 무엇이 멈췄나
bin/ontology -C ~/projects list run outcome=published settled= 'ended_at<3d'  # 올린 지 3일이 넘었고 결말이 나지 않은 실행
bin/ontology -C ~/projects list run settled=merged merged_head=same  # 사람 손이 닿지 않고 병합된 실행
bin/ontology -C ~/projects -sum count run merged_head settled=merged  # 병합된 실행을 사람 손이 닿았는지로 나눠서
bin/ontology -C ~/projects -sum -stat cost_micros count step name   # 단계 이름별 비용(미국 달러 × 1,000,000)
bin/ontology -C ~/projects -sum -stat cost_micros count run settled_at:month settled=merged  # 달마다 병합된 실행의 비용
bin/ontology -d <저널> show task T-2                 # 일감 하나와 그 일감의 실행들
bin/ontology -d <저널> show run 2                    # 실행 하나, 그 일감, 그 단계들, 그 문맥 페이지들, 그 그림자 병합 판정
bin/ontology -d <저널> count context page            # 페이지별로 구현 지시의 문맥에 들어갔거나 상한 때문에 빠진 수
bin/ontology -C ~/projects -sum count context page dropped=0 'started_at>=90d'  # 지난 90일에 문맥에 들어간 페이지별 실행 수
```

- `count <종류> <열>[,<열> ...] [조건 ...]`은 조건에 맞는 객체를 열의 값별로 셈.
  - 많은 값부터 나오고, 수가 같으면 값의 순서임.
  - 열을 쉼표로 이어 둘 이상 주면 값의 짝마다 셈.

```
$ bin/ontology -C ~/projects count step name ok=0
project	name	count
api-server	verify	4
api-server	agent	1
web-app	agent	1
```

- 세는 단위는 표의 행이 아닌 객체임.
  - 수의 합은 같은 조건의 `list`가 보여 주는 줄 수와 같음.
- 열과 조건에는 그 종류의 key와 속성만 쓸 수 있음.
- `-C`에서는 프로젝트마다 따로 셈.

- `-C`에 `-sum`을 더하면 프로젝트별 수를 값별로 더한 것만 냄.
  - `project` 칸이 없어 `-d`의 `count`와 모양이 같음.
  - 더한 수로 다시 많은 값부터 늘어놓음.

```
$ bin/ontology -C ~/projects -sum count step name ok=0
name	count
verify	4
agent	2
```

- 값이 같은 글자면 한 줄로 합침.
  - `outcome`이나 단계 이름처럼 모든 프로젝트에서 뜻이 같은 열에 씀.
  - `task_id`는 프로젝트마다 다른 일감이 같은 ID를 쓸 수 있어서 합친 수에 뜻이 없음.
- 저널 하나라도 읽지 못하면 오류로 끝나고 합친 수는 내지 않음.
- `-sum`은 `-C`의 `count`에만 씀.
  - `-d`나 다른 명령에 주면 오류로 끝남.

### 날, 주, 달로 묶어 세기

- `count`의 열 자리에 시각 속성을 `started_at:day`, `started_at:week`, `started_at:month`로 적으면 그 속성의 날, 주, 달마다 셈.
- 다른 열과 쉼표로 이으면 주마다 결과별 수가 나옴.

```
$ bin/ontology -C ~/projects -sum count run started_at:week,outcome 'started_at>=28d'
started_at:week	outcome	count
2026-11-09	escalated	0
2026-11-09	published	0
2026-11-16	escalated	1
2026-11-16	published	1
2026-11-23	escalated	0
2026-11-23	published	1
2026-11-30	escalated	0
2026-11-30	published	2
2026-12-07	escalated	1
2026-12-07	published	3
```

(2026-12-09 수요일에 돌린 것)

- 주는 월요일에 시작하고 그 월요일의 날짜로 찍음.
  - 날은 그 날짜, 달은 그 달 1일의 날짜(`2026-11-01`)임.
  - 찍힌 값은 조건에 그대로 쓸 수 있음.
  - `'started_at>=2026-11-30' 'started_at<2026-12-07'`이 `2026-11-30` 주의 실행이고 `'started_at>=2026-11-01' 'started_at<2026-12-01'`이 11월의 실행임.
- 날짜는 이 도구를 돌리는 기계의 시간대로 가름.
  - 표에 찍히는 시각, 시간대를 적지 않은 조건과 같은 기준임.
- 줄은 명령에 쓴 열의 순서대로 값의 순서로 나옴.
  - 묶은 열을 앞에 쓰면 날짜 순서임.
  - `outcome,started_at:week`로 쓰면 결과마다 주가 이어짐.
  - 묶지 않은 `count`만 많은 값부터임.
- 객체가 없는 날, 주, 달도 수 0으로 나옴.
  - 구간은 묶은 속성에 건 시각 조건이 정함.
  - 시작을 정한 조건(`>=`, `>`)이 없으면 객체가 있는 첫 묶음부터임.
  - 끝을 정한 조건(`<=`, `<`)이 없으면 지금이 든 묶음까지임.
- 다른 열과 함께 적으면 0인 줄은 결과에 나온 그 열의 값마다 채움.
  - 위에서 `escalated`가 한 번도 없었다면 `escalated` 줄은 나오지 않음.
- `-C`는 프로젝트마다 따로 채우고 `-sum`은 합친 뒤에 채움.
- 조건이 주의 가운데를 자르면 그 주는 잘린 만큼만 셈.
  - 위의 `28d`는 11월 11일 수요일 이 시각부터라서 `2026-11-09` 줄은 수요일부터의 수임.
  - 온 주를 보려면 `'started_at>=4w'`로 적음.
  - 11월 9일 월요일 0시부터라서 같은 다섯 줄이 모두 온 주임(마지막은 이번 주의 지금까지).
- 시각이 빈 객체(끝나지 않은 실행의 `ended_at`)는 빈 칸 한 줄로 세고 어느 묶음에도 넣지 않음.
  - 수의 합은 묶어 세어도 같은 조건의 `list` 줄 수와 같음.
- 묶는 열은 하나만 적음.
  - 단위는 `day`, `week`, `month`뿐임.
  - 시각 속성이 아닌 열에 적으면 오류로 끝남.

### 값을 칸으로 펼친 표

- 열을 둘 이상 준 `count`에 `-wide`를 주면 마지막 열의 값을 칸으로 펼치고 나머지 열의 값마다 한 줄을 냄.
- 주마다 결과별 수가 주마다 한 줄이 됨.

```
$ bin/ontology -C ~/projects -sum -wide count run started_at:week,outcome 'started_at>=4w'
started_at:week	escalated	published
2026-11-09	0	1
2026-11-16	1	0
2026-11-23	0	1
2026-11-30	0	2
2026-12-07	1	3
```

(2026-12-10 목요일에 돌린 것)

- 수는 `-wide`를 뺀 같은 명령과 같음.
  - 세는 규칙과 0을 채우는 구간은 그대로이고 찍는 모양만 다름.
- 펼치는 것은 마지막에 쓴 열임.
  - `outcome,started_at:week`로 쓰면 결과마다 한 줄에 주별 칸이 됨.
- 칸은 결과에 나온 값이고 값의 순서로 놓임.
  - 짝이 없는 칸은 0임.
  - 값이 빈 글자(결과가 아직 없는 실행의 `outcome`)면 머리줄의 그 칸도 비어 있음.
- 줄은 나머지 열의 값의 순서임.
  - 묶지 않은 열에서도 많은 값부터가 되지 않음.
- `-C`는 프로젝트마다 줄을 내고 칸은 모든 프로젝트에 나온 값임.
  - 칸을 정하려면 저널을 모두 읽어야 해서 머리줄도 그 뒤에 찍음.
  - 저널 하나라도 읽지 못하면 표준 출력에 아무것도 쓰지 않음.
- 열 하나인 `count`, 다른 명령, `-json`에 주면 오류로 끝남.
  - 다른 도구는 `-json`의 `values`를 받아 씀.

### 줄의 합에 대한 비율

- `-wide` 대신 `-share`를 주면 같은 줄마다 나머지 열 뒤에 그 줄의 합(`total`)을 냄.
- 그 뒤에 마지막 열의 값마다 합에 대한 백분율을 냄.
- 아래는 주마다 첫 시도 검증 가운데 실패(`0`)와 통과(`1`)의 비율임.

```
$ bin/ontology -C ~/projects -sum -share count step started_at:week,ok name=verify attempt=1 'started_at>=4w'
started_at:week	total	0	1
2026-11-09	1	0%	100%
2026-11-16	1	100%	0%
2026-11-23	1	0%	100%
2026-11-30	2	0%	100%
2026-12-07	4	25%	75%
```

(2026-12-10 목요일에 돌린 것)

- 분모는 조건이 정함.
  - 위는 `name=verify attempt=1`이라 첫 시도의 검증 단계임.
  - 병합률은 `count run started_at:week,settled outcome=published 'settled!='`로, 결말이 난 검토 요청 가운데 `merged`의 비율임.
  - `'settled!='`를 빼면 결말이 나지 않은 것도 분모에 들고 빈 칸 하나가 더 생김.
- `total`을 함께 읽음.
  - 한 주에 몇 건뿐이면 1건 가운데 1건도 100%임.
- `total`은 나머지 열 바로 뒤, 값의 칸보다 앞에 옴.
  - 값이 `total`이라는 글자여도 자리로 구별됨.
- 백분율은 정수로 반올림하고 `%`를 붙임.
  - 그래서 한 줄의 백분율을 더하면 100이 아닐 수 있음(`50%`, `13%`, `38%`).
- 합이 0인 줄은 `total`이 0이고 백분율 칸은 빈 칸임.
  - 줄은 빠지지 않아서 객체가 없던 주도 남음.
- 줄과 칸의 순서, `-C`에서 칸을 모든 프로젝트의 값으로 맞추는 것, 저널을 다 읽은 뒤에 찍는 것은 `-wide`와 같음.
  - `-C -sum`은 합친 수의 비율임.
- 열 하나인 `count`, 다른 명령, `-json`, `-wide`와 함께 주면 오류로 끝나고 표준 출력에 아무것도 쓰지 않음.
  - 다른 도구는 `-json`의 `values`와 `count`로 계산함.

### 묶음마다 숫자 속성 요약

- `count`에 `-stat <숫자 속성>`을 주면 줄마다 `count` 뒤에 그 줄의 객체들이 가진 값의 최소(`min`), 중앙값(`median`), 최대(`max`), 합(`total`)을 냄.

```
$ bin/ontology -C ~/projects -sum -stat attempts count run started_at:week 'outcome!=' 'started_at>=4w'
started_at:week	count	min	median	max	total
2026-11-09	1	1	1	1	1
2026-11-16	1	2	2	2	2
2026-11-23	1	1	1	1	1
2026-11-30	2	1	1	1	2
2026-12-07	4	1	1	2	5
```

(2026-12-10 목요일에 돌린 것)

- 받는 속성은 스키마의 `numbers`에 든 것임.
  - 지금은 실행의 `attempts`, `cost_micros`와 단계의 `attempt`, `cost_micros`, `turns`임.
  - 다른 이름은 오류로 끝남.
- 값이 짝수 개면 중앙값은 가운데 둘의 평균임.
  - 넷 모두 소수 첫째 자리까지 반올림하고 끝의 `.0`은 뗌(`2`, `1.5`).
  - 평균은 `total`을 `count`로 나눠 얻음.
- `count`는 전과 같이 객체의 수임.
  - 값이 빈 객체는 네 칸의 계산에서만 빠짐.
  - 객체가 없는 묶음은 `count`가 0이고 네 칸은 빈 칸임.
- `-C -sum`은 모든 프로젝트의 값을 모은 뒤에 요약함.
  - 프로젝트별 중앙값의 중앙값과 다름.
- `-json`은 원소마다 `count` 뒤에 `min`, `median`, `max`, `total`을 수로 붙임.
  - 값이 없는 묶음은 네 키가 `null`임.
- `count`가 아닌 명령, `-wide`, `-share`와 함께 주면 오류로 끝남.

#### 시각의 차이 요약

- `-stat`에 `<시각 속성>-<시각 속성>:<단위>`를 적으면 앞 시각에서 뒤 시각을 뺀 길이를 그 단위로 요약함.
- 아래는 결말이 난 검토 요청이 올린 때(`ended_at`)부터 결말을 확인한 때(`settled_at`)까지 기다린 시간임.

```
$ bin/ontology -C ~/projects -sum -stat settled_at-ended_at:h count run settled outcome=published
settled	count	min	median	max	total
	4				
merged	3	5	48	72	125
closed	1	24	24	24	24
```

(2026-12-10 목요일에 돌린 것)

- 단위는 `s`(초), `m`(분), `h`(시간), `d`(24시간) 가운데 하나를 꼭 적음.
  - 리뷰 대기는 시간에서 날, 실행 시간(`ended_at-started_at:s`)은 초에서 분이라 기본 단위를 두지 않음.
- `d`는 24시간임.
  - 서머타임이 바뀐 날을 껴도 흐른 시간으로 셈.
- 어느 한쪽 시각이 빈 객체(결말이 나지 않은 실행의 `settled_at`, 끝나지 않은 실행의 `ended_at`)는 `count`에만 들고 네 칸의 계산에서 빠짐.
  - 위의 첫 줄이 결말이 빈 넷임.
- 시각은 표에 찍히는 초 단위로 뺌.
  - 앞 시각이 더 이르면 음수가 그대로 나옴.
- `settled_at`은 software-factory의 `poll`이 결말을 확인한 때임.
  - 실제로 병합된 때보다 `poll` 주기만큼 늦을 수 있음.
- 단위가 없거나 모르는 단위, 시각 속성이 아닌 이름은 오류로 끝남.

### 조건에도 맞는 비율

- `count`에 `-ratio <조건>`을 주면 줄마다 `count` 뒤에 그 조건에도 맞는 객체의 수(`match`)와 `count`에 대한 백분율(`ratio`)을 냄.
- 분모는 명령의 조건, 분자는 거기에 `-ratio`의 조건을 더한 것임.
- 아래는 주마다 병합된 검토 요청 가운데 결말 확인까지 24시간 안에 끝난 비율임.

```
$ bin/ontology -C ~/projects -sum -ratio 'review_h<=24' count run settled_at:week settled=merged 'settled_at>=4w'
settled_at:week	count	match	ratio
2026-11-16	1	1	100%
2026-11-23	2	1	50%
2026-11-30	1	1	100%
2026-12-07	2	1	50%
2026-12-14	0	0	
```

(2026-12-14 월요일에 돌린 것. 결말과 시각은 저널에 직접 적어 넣은 값임)

- `-share`는 한 열의 값마다 비율을 냄.
- `-ratio`는 열의 값과 상관없는 조건 하나의 비율임.
  - 분자를 `'review_h<=24'`, `'reverted_at!='`, `'step.ok=0'`처럼 고름.
- 조건은 하나임.
  - 둘 이상을 함께 걸려면 `schema.yaml`의 조건 묶음(`-ratio @stale`)을 씀.
  - 링크 조건, 파생 속성, 계산 속성도 됨.
- `-ratio`의 시각 조건은 0을 채울 구간을 바꾸지 않음.
  - 구간은 명령의 조건이 정함.
- 백분율은 `-share`처럼 정수로 반올림하고 `%`를 붙임.
  - `count`가 0인 줄은 `match`가 0이고 `ratio`는 빈 칸임.
- 빈 조건(`-ratio ''`, 셸 변수가 빈 채로 넘어간 경우)은 오류로 끝나고 종료 코드는 1임.
- `-C -sum`은 프로젝트마다 센 `count`와 `match`를 더한 뒤 비율을 냄.
- `count`가 아닌 명령, `-json`, `-wide`, `-share`, `-stat`과 함께 주면 오류로 끝남.
  - 다른 도구는 `-json`의 `count`와 조건을 더한 `-json`의 `count`로 나눔.

### 앞 묶음 대비 변화

- 날, 주, 달로 묶은 `count`에 `-delta`를 주면 줄마다 `count` 뒤에 앞 묶음의 `count`를 뺀 값(`delta`)을 냄.

```
$ bin/ontology -C ~/projects -sum -delta count run started_at:week 'started_at>=4w'
started_at:week	count	delta
2026-11-16	1	
2026-11-23	2	1
2026-11-30	3	1
2026-12-07	4	1
2026-12-14	0	-4
```

(2026-12-14 월요일에 돌린 것. 마지막 줄은 이번 주의 지금까지임)

- 앞 묶음은 묶은 열 밖의 값이 같고 묶음이 하나 앞인 줄임.
  - `started_at:week,outcome`이면 결과마다 따로 뺌.
  - 표에서 바로 앞 줄과 다를 수 있음.
- 값은 부호 있는 정수임(`2`, `-1`, `0`).
  - 0을 채운 묶음도 0과의 차이를 냄.
- 구간의 첫 묶음은 빈 칸임.
  - 조건이 그 앞을 잘라 내어 앞 묶음의 수를 모름.
  - 묶은 시각이 빈 줄도 빈 칸임.
- 이번 주처럼 아직 끝나지 않은 묶음은 지금까지의 수라서 음수로 나오기 쉬움.
  - 온 주끼리 보려면 `'started_at<0w'`를 더함.
- `-C`는 프로젝트마다, `-C -sum`은 합친 수로 뺌.
- 묶은 열이 없는 `count`, 다른 명령, `-json`, `-wide`, `-share`, `-stat`, `-ratio`와 함께 주면 오류로 끝남.

### 조건

- `list`와 `count`의 조건은 아래 둘 가운데 하나임.
  - `속성=값`, `속성!=값`.
  - 시각 속성(스키마의 `times`)과 숫자 속성(스키마의 `numbers`)을 `>=`, `<=`, `>`, `<`로 견주는 `started_at>=2026-12-01`, `attempts>=2`.
- 여러 개를 주면 모두 맞는 객체만 남음.

- `속성!=값`은 `속성=값`이 고르지 않는 객체를 모두 고름.
  - 같은 조건의 `=`와 `!=`를 합치면 그 종류의 객체 전부임.
  - 값이 NULL인 객체(끝나지 않은 실행의 `ended_at`)도 `!=` 쪽에 듦.
- 값은 `=`와 같이 저널에 적힌 값과 글자로 견줌.
  - 값을 비운 `'outcome!='`는 결과가 있는 실행임.
- `!=`는 셸이 바꾸지 않지만 다른 비교 조건과 맞춰 따옴표로 감쌈.

```sh
bin/ontology -d <저널> list run 'outcome!=escalated'                  # 사람에게 넘어가지 않은 실행
bin/ontology -d <저널> count run settled outcome=published 'settled!='  # 결말이 난 검토 요청만 결말별로
```

- 셸은 `>`와 `<`를 리다이렉션으로 읽음.
  - 따옴표 없이 `started_at>=2026-12-01`이라고 쓰면 조건은 `started_at`만 넘어가 오류로 끝남.
  - 표의 머리줄만 든 `=2026-12-01`이라는 파일이 생김.
- 견주는 조건은 `'started_at>=2026-12-01'`처럼 따옴표로 감쌈.

시각 속성과 견줄 값은 날짜와 시각 네 가지 모양, 날수, 주의 수 중 하나로 적음.

| 값 | 가리키는 구간 |
|---|---|
| `2026-12-01` | 그날 하루 |
| `2026-12-01T09:00` | 그 1분 |
| `2026-12-01T09:00:00` | 그 1초 |
| `2026-12-01T09:00:00+09:00` | 그 1초 (시간대를 적은 것. 표에 찍히는 모양) |
| `7d` | 지금부터 7일 전의 그 순간 |
| `4w` | 지금부터 28일 전이 든 주의 월요일 0시. `0w`는 이번 주 월요일 0시 |

- 시간대를 적지 않은 값은 이 도구를 돌리는 기계의 시간대로 읽음.
  - 표에 찍히는 시각도 같은 시간대임.
- 값은 구간을 통째로 가리킴.
  - `<=2026-12-07`은 7일의 끝까지, `>2026-12-07`은 8일 0시부터임.
  - 그래서 `'started_at>=2026-12-01' 'started_at<=2026-12-07'`은 1일부터 7일까지 이레임.
- 표에 찍힌 시각을 그대로 `>=`와 `<=`에 쓰면 그 객체가 잡힘.
  - 저널의 시각은 밀리초이고 표는 초까지 찍음.
- 끝나지 않은 실행의 `ended_at`처럼 빈 시각은 어느 쪽으로 견줘도 맞지 않음.
  - 저널이 0으로 적는 없는 시각(알린 적 없는 실행의 `reminded_at`)도 같고, 표에도 빈 칸으로 찍힘.
- 표에 빈 칸으로 찍힌 시각은 값 없이 쓴 `속성=`로 고름.
  - 저널의 값이 NULL이든 0이든 함께 잡힘.
  - `'속성!='`는 시각이 있는 객체임.
  - 표에 찍힌 값을 그대로 조건에 쓰면 그 객체가 잡힌다는 규칙이 빈 칸에도 맞음.
  - `list run outcome=published settled_at=`는 올렸고 결말이 나지 않은 실행, `list run ended_at=`는 끝나지 않은 실행임.
- 날수는 1 이상의 수에 `d`를 붙임.
  - `'started_at>=7d'`는 지난 7일에 시작한 것, `'ended_at<3d'`는 끝난 지 3일이 넘은 것임.
  - software-factory의 `stats -since 7d`와 같은 표기이고 같은 때를 가리킴.
- 날수는 달력의 날로 셈.
  - 오늘 15시 30분에 돌리면 `7d`는 7일 전 15시 30분임.
  - 그날 0시부터 보려면 날짜를 적음.
  - "지금"은 명령을 시작한 때 하나라서 `-C`의 모든 프로젝트가 같은 때부터 셈.
- 주의 수는 0 이상의 수에 `w`를 붙임.
  - 주는 월요일에 시작하고 0시는 이 기계의 시간대임.
  - `'started_at>=4w'`는 온 주 넷과 이번 주의 지금까지, `'started_at>=1w' 'started_at<0w'`는 지난주 하나임.
  - 수요일에 돌리든 일요일에 돌리든 같은 월요일을 가리킴.
- 주의 수도 날수처럼 한 순간임.
  - `>=4w`는 그 월요일 0시부터, `<0w`는 이번 주 월요일 0시 앞까지임.
- 위 모양이 아닌 값은 오류로 끝남.
  - 시간(`7h`) 단위는 받지 않음.
- 값을 적은 `=`와 `!=`는 시각 속성에서도 저널에 적힌 값(밀리초 수)과 글자로 견줌.
  - 날짜로 고르려면 `>=`와 `<=`를 함께 씀.

- 숫자 속성과 견줄 값은 `3` 같은 정수임.
  - 지금 스키마의 숫자 속성은 실행의 `attempts`, `cost_micros`와 단계의 `attempt`, `cost_micros`, `turns`임.
  - 정수가 아닌 값(`abc`, `1.5`, `3d`)은 오류로 끝남.
- `task_id`나 `bug`처럼 스키마가 시각으로도 숫자로도 적지 않은 속성을 견주면 오류로 끝남.
  - 글자로 견주면 `T-10`이 `T-2`보다 앞서서 틀린 답이 오류 없이 나옴.
- 조건의 속성 이름은 그 종류의 key와 속성만 받음.
- 값은 SQL 문장에 넣지 않고 따로 묶어 보냄.

#### 조건 묶음

- `schema.yaml`의 `segments`에 조건 목록을 이름 붙여 두면 조건 자리에 `@이름`으로 씀.
  - 다른 조건과 함께 주면 모두 맞는 것만 남음.

| 객체 | 묶음 | 조건 |
|---|---|---|
| run | `@waiting` | `outcome=published settled_at=` (올렸고 결말이 나지 않은 검토 요청) |
| run | `@stale` | `outcome=published settled_at= 'ended_at<3d'` (그 가운데 올린 지 3일이 넘은 것) |

```sh
bin/ontology -C ~/projects list run @waiting                  # list run outcome=published settled_at=과 같다
bin/ontology -C ~/projects -sum count run bug @stale          # 3일 넘게 기다리는 것 가운데 결함 일감 수
```

- 묶음은 종류마다 둠.
  - `list step @waiting`처럼 그 종류에 없는 이름은 오류로 끝남.
  - 오류가 그 종류의 묶음 이름을 알려 줌.
- 묶음 안의 조건은 링크 조건, 파생 속성, 계산 속성을 그대로 씀.
  - 다른 묶음(`@`)은 쓰지 않음.
  - 링크 조건 안쪽(`run.@waiting`)에서도 쓰지 않음.
- 이름은 소문자, 숫자, `_`임.
  - 속성과 이름이 같아도 `@`로 구별됨.
  - 틀린 조건은 스키마를 읽을 때 오류로 끝남.
- `types`가 객체 줄 아래에 `  @waiting: outcome=published settled_at=`처럼 냄.

#### 파생 속성

- `schema.yaml`의 `derived`에 적은 파생 속성은 그 객체를 가리키는 객체들의 수, 합, 최소, 최대임.
  - 저널에는 없고 질의할 때 계산함.
  - 정수라서 숫자 속성처럼 조건(`=`, `!=`, 크기 비교), `count`의 열, `-stat`에 씀.

| 객체 | 파생 속성 | 뜻 |
|---|---|---|
| task | `runs` | 그 일감의 실행 수 |
| run | `steps` | 그 실행의 단계 수 |
| run | `failed_steps` | 실패한(`ok=0`) 단계 수 |
| run | `verify_tries` | 검증(`name=verify`) 단계의 가장 큰 시도 번호. 검증 단계가 없으면 빈 값 |

```sh
bin/ontology -d <저널> list task 'runs>=2'            # 실행이 둘 이상인 일감
bin/ontology -d <저널> list task runs=1 'run.outcome=escalated'  # 한 번 돌고 사람에게 넘어간 일감
bin/ontology -C ~/projects -sum count run failed_steps  # 실패한 단계 수별 실행 수
bin/ontology -C ~/projects -sum -stat verify_tries count run outcome  # 결과별 검증 시도 수
bin/ontology -d <저널> count run id,failed_steps       # 실행마다의 값
```

- `list`, `show`, `-json`에는 나오지 않음.
  - 실행마다의 값은 `count run id,<파생 속성>`으로 봄.
- 질의할 때 계산하는 것은 조건, `count`의 열, `-stat`에 쓴 파생 속성뿐임.
  - 파생 속성이 읽는 표(`steps`)가 없는 저널에서도 그 파생 속성을 쓰지 않는 `list`와 `count`는 됨.
- `count`는 이어진 객체가 없으면 0임.
  - `sum`도 0이고 `min`, `max`는 빈 값임.
  - 빈 값은 시각 속성처럼 값 없이 쓴 `verify_tries=`로 고르고 `'verify_tries!='`는 값이 있는 것임.
- `types`가 링크 줄 뒤에 `run.failed_steps = count(step) where ok=0`처럼 정의를 냄.
  - `check`는 파생 속성의 질의도 저널에 돌려 봄.

```yaml
objects:
  run:
    derived:
      - {name: failed_steps, of: step, agg: count, where: [ok=0]}                    # of: 이 객체를 가리키는 종류
      - {name: verify_tries, of: step, agg: max, property: attempt, where: [name=verify]}  # agg: count, sum, min, max
```

- `of`는 이 객체를 가리키는 링크의 출발 종류임.
  - 이 객체가 가리키는 쪽(`run`의 `task`)은 하나뿐이라 받지 않음.
  - 그쪽 값은 링크 조건으로 고름.
- `property`는 `sum`, `min`, `max`에만 적고 `of` 종류의 숫자 속성이어야 함.
- `where`는 `of` 종류의 조건임.
- 모으는 단위는 `of` 종류의 객체임.
  - key 하나에 행이 여럿인 종류면 `list`와 같이 속성마다 가장 큰 값을 그 객체의 값으로 봄.
  - `where`와 `property`도 그 값으로 따짐.
- 이름은 그 객체의 key, 속성, 다른 파생 속성과 겹치지 않음.
- `where`와 `property`는 다른 파생 속성과 링크 조건을 쓰지 않음.
- 틀리면 스키마를 읽을 때 오류로 끝남.

#### 계산 속성

- `schema.yaml`의 `durations`에 적은 계산 속성은 같은 객체의 두 시각의 차이임.
  - 값은 `-stat`의 `<시각>-<시각>:<단위>`와 같은 표기임.

| 객체 | 계산 속성 | 정의 | 뜻 |
|---|---|---|---|
| run | `run_m` | `ended_at-started_at:m` | 실행에 걸린 분 |
| run | `review_h` | `settled_at-ended_at:h` | 올린 뒤 결말을 확인하기까지 기다린 시간 |
| run | `lead_h` | `settled_at-started_at:h` | 실행 시작부터 결말 확인까지의 시간 |
| step | `run_s` | `ended_at-started_at:s` | 단계에 걸린 초 |

```sh
bin/ontology -C ~/projects list run 'review_h>48'                        # 결말 확인까지 48시간 넘게 걸린 검토 요청
bin/ontology -C ~/projects -sum -stat review_h count run settled 'settled!='  # -stat settled_at-ended_at:h와 같은 표
```

- 조건은 `>=`, `<=`, `>`, `<`로만 견줌.
  - 값은 정수나 소수(`'review_h>1.5'`)임.
  - `=`, `!=`는 오류로 끝남.
- 차이는 `-stat`처럼 표에 찍히는 초 단위로 뺌.
  - 그래서 조건으로 고른 객체와 `-stat`의 요약이 같은 수를 봄.
- 어느 한쪽 시각이 빈 객체(결말이 나지 않은 실행의 `review_h`)는 어느 비교에도 맞지 않음.
- `count`의 열, `list`, `show`, `-json`에는 쓰지 않음.
- `types`가 링크 줄 뒤에 `run.review_h = settled_at-ended_at:h`처럼 정의를 냄.
- 이름은 key, 속성, 파생 속성과 겹치지 않음.
- 식의 두 이름은 `times`에 든 속성이어야 함.
- 틀리면 스키마를 읽을 때 오류로 끝남.

#### 링크로 이어진 객체의 조건

- 속성 이름 앞에 링크로 이어진 종류의 이름과 `.`을 붙이면 그 종류의 객체에 조건을 검.
  - 조건에 맞는 이어진 객체가 하나라도 있는 객체를 고름.

```sh
bin/ontology -d <저널> list task 'run.outcome=escalated'           # 사람에게 넘어간 실행이 있는 일감
bin/ontology -d <저널> list run 'step.name=verify' 'step.ok=0'     # 검증 단계가 실패한 실행
bin/ontology -d <저널> list step 'run.settled=merged'              # 병합된 실행의 단계
bin/ontology -d <저널> count context page 'run.settled=merged'     # 병합된 실행의 문맥에 넣은 페이지
```

- 점 앞은 링크 이름이 아닌 종류 이름임.
  - 링크는 어느 방향이어도 됨.
  - `run`에서 `task.`은 실행이 가리키는 일감이고, `task`에서 `run.`은 그 일감을 가리키는 실행임.
- 같은 종류에 건 조건은 이어진 객체 하나가 모두 맞아야 함.
  - `'step.name=verify' 'step.ok=0'`은 실패한 검증 단계가 있는 실행임.
  - 검증 단계가 있고 다른 단계가 실패한 실행은 들지 않음.
- 조건의 규칙(`!=`, 빈 시각, 시각과 숫자의 크기 비교, `7d`, `4w`)은 이어진 종류의 속성에 그대로 씀.
  - 시각 조건은 `count`가 0을 채울 구간을 정하지 않음.
- 링크는 한 번만 건넘(`'run.step.ok=0'`은 오류).
  - 링크로 이어지지 않은 종류, 모르는 종류, 그 종류에 없는 속성도 오류로 끝남.
- `count`의 열 자리와 `-stat`에는 쓰지 않음.
  - 이어진 객체가 하나도 없는 것은 파생 속성(`'runs=0'`)으로 고름.

### 결과가 있으면 종료 코드 3

- `-fail`을 주면 `list`와 `count`가 결과를 다 찍은 뒤 객체가 하나라도 있으면 종료 코드 3으로 끝남.
  - 없으면 0임.
  - cron이나 스크립트가 "있으면 알림"을 종료 코드로 고름.

```sh
bin/ontology -C ~/projects -fail q waiting; echo $?     # 기다리는 검토 요청이 있으면 표를 찍고 3
bin/ontology -C ~/projects -fail q stale > stale.txt; [ $? -eq 3 ] && mail -s stale me < stale.txt  # 3일 넘게 기다린 것이 있을 때만 보냄
```

- 오류는 지금처럼 종료 코드 1이고 표준 오류에 `오류:` 줄을 씀.
- 결과가 있음(3)은 표준 오류에 아무것도 쓰지 않음.
- 2는 쓰지 않음.
  - Go 런타임이 panic이나 치명 오류로 끝낼 때의 종료 코드라 "도구가 죽음"과 섞이지 않게 3을 씀.
- `list`는 객체가 하나 이상, `count`는 모든 줄의 `count` 합이 1 이상이면 결과가 있음.
  - 0을 채운 줄만 있으면 없음.
- `-ratio`와 함께 주면 `match`의 합이 1 이상일 때 결과가 있음.
  - `-fail q revert-rate`는 되돌린 병합이 있을 때만 3임.
  - 병합만 있고 되돌림이 없으면 0임.
- `-C`는 모든 프로젝트를 합쳐 봄.
- `-json`, `-sum`, `-wide`, `-share`, `-stat`, `-ratio`, `-delta`와 함께 씀.
- 저장된 질의에는 옵션이 그대로 넘어감.
- 문턱(몇 건 넘으면)은 없음.
  - 조건으로 고른 객체가 있는지만 봄.
- `check`, `types`, `show`에 주면 오류로 끝남.

### 다른 도구가 받아 쓰기

- `-json`을 명령 앞에 주면 `list`, `show`, `count`가 표 대신 JSON 배열 하나를 냄.
  - 결과가 없으면 `[]`임.
  - `types`, `q`, `act`는 아래에 따로 적음.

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

(위는 줄여 적은 것임. 실제로는 칸마다 줄을 바꿔 찍음.)

- `list`와 `show`의 원소는 `key`와 `properties`(속성 이름별 값)임.
  - `show`는 `links`를 더함.
  - `out`이 참이면 이 객체가 가리키는 쪽임.
- `count`의 원소는 `value`와 `count`임.
  - 열을 둘 이상 주면 `value` 자리에 `values`가 오고, 명령에 쓴 열의 순서대로 값이 든 배열임.
  - 날, 주, 달로 묶은 값은 표와 같은 날짜 글자이고 0인 줄도 원소로 나옴.
- `project`는 `-C`일 때만 있음.
  - `-sum`으로 합친 `count`에는 없음.
- 속성 값은 숫자와 시각도 표에 찍히는 것과 같은 문자열임.
  - 표와 달리 값 안의 줄바꿈과 탭을 그대로 둠.
  - `count`의 `count`만 숫자임.
- 오류로 끝나면 표준 출력에는 아무것도 쓰지 않음.
  - 표준 오류에는 `오류:` 줄과 사용법 대신 `{"error":"<메시지>"}` 한 줄만 씀.
  - 메시지는 `-json` 없이 낼 오류와 같은 글임.
  - `-json`보다 앞에 적은 옵션이 틀리면 파서가 `-json`을 읽기 전이라 사람용 오류임.
- 종료 코드는 `-json`이어도 같음.
  - 오류 1, `-fail`의 결과 있음 3(표준 오류는 비어 있음), 그 밖 0임.

- `types`와 이름 없이 부른 `q`, `act`도 `-json`을 받음.
  - 저널 없이 정의를 JSON 배열로 냄.
  - 에이전트가 README를 읽지 않고 쓸 수 있는 종류, 속성, 조건 묶음, 저장된 질의, 액션의 이름을 앎.

```
$ bin/ontology -json types     # run 원소만 줄여 적음
[
  {"type": "run", "table": "runs", "key": "id", "properties": ["task_id", "outcome", ...], "times": [...], "numbers": ["attempts", "cost_micros"],
   "descriptions": {"attempts": "그 실행의 시도 수", ...}, "segments": {"waiting": ["outcome=published", "settled_at="], ...},
   "derived": [{"name": "verify_tries", "of": "step", "agg": "max", "property": "attempt", "where": ["name=verify"]}, ...],
   "durations": {"review_h": "settled_at-ended_at:h", ...}, "links": [{"name": "task", "column": "task_id", "to": "task"}]},
  ...
]
$ bin/ontology -json q
[{"name": "results", "description": "주마다 결과별 실행 수", "params": {"since": "4w"}, "args": ["-sum", "-wide", "count", ...]}, ...]
$ bin/ontology -json act
[{"name": "retry-usage-limit", "description": "...", "on": "run", "when": ["outcome=interrupted", "cause=usage_limit"], "command": "factory run {task_id}"}]
```

- `types`의 원소는 종류마다 하나이고 `types`와 같은 순서임.
  - `links`는 그 종류에서 나가는 링크라서 모든 링크가 한 번씩 나옴.
- 키는 늘 있음.
  - 빈 목록은 `[]`, 빈 사전은 `{}`, 없는 `property`는 `""`임.
- `q <이름>`에 준 `-json`은 그 질의의 명령으로 넘어감(`-json q waiting`은 `list`의 JSON).
- `act <이름>`에는 `-json`을 쓰지 않음.

#### 판 번호

- `-json`의 모양에는 판 번호가 있음.
  - `ontology -json version`이 스키마와 저널 없이 그 번호를 냄.

```
$ bin/ontology -json version
{"version":"v0.0.0-20261214010508-ca6fe6242f0f","json_contract":1}
$ bin/ontology version
ontology v0.0.0-20261214010508-ca6fe6242f0f json_contract=1
```

- 위 모양이 1판임.
  - 키를 더하기만 하는 변경은 같은 판임.
  - 받는 쪽은 모르는 키를 건너뜀.
- 키를 빼거나 이름, 형(문자열과 수), 뜻을 바꾸면 판을 올림.
  - 최상위 배열을 객체로 감싸는 것도 판을 올리는 변경임.
- `version`의 빌드 판은 Go가 빌드할 때 적는 모듈 판임.
  - git 작업 폴더에서 `go build`로 만들면 커밋 시각과 해시가 든 가짜 판이고 고친 파일이 있으면 끝에 `+dirty`가 붙음.
  - git 밖에서 빌드하면 `(devel)`임.

#### CSV로 받기

- `-csv`를 명령 앞에 주면 `list`와 `count`가 같은 칸의 표를 CSV(RFC 4180)로 냄.
  - 스프레드시트에 그대로 엶.

```
$ bin/ontology -C ~/projects -csv -sum -wide count run started_at:week,outcome 'started_at>=4w'
started_at:week,escalated,published
2026-11-16,0,1
2026-11-23,0,2
2026-11-30,1,2
2026-12-07,1,3
2026-12-14,0,0
```

(2026-12-14 월요일에 돌린 것)

- 머리줄과 칸의 수, 순서는 탭 표와 같음.
  - 묶은 열, `-sum`, `-wide`, `-share`, `-stat`, `-ratio`, `-delta`에 모두 씀.
- 글자 칸의 값이 `=`, `+`, `-`, `@`, 탭, CR로 시작하면 앞에 `'`를 붙임(`'=HYPERLINK(...)`).
  - 스프레드시트가 그런 칸을 수식으로 읽기 때문임.
  - 시각 속성, 숫자 속성, 파생 속성의 칸과 `count`, `-stat`, `-ratio`, `-delta`의 칸(`-2`)은 그대로임.
- 그 밖의 값은 저널의 값 그대로임.
  - 쉼표, 큰따옴표, 줄바꿈, 탭이 든 값(`detail`)은 큰따옴표로 감싸고 줄바꿈을 그대로 둠.
  - 탭 표는 이런 글자를 공백 하나로 바꾸되 `list`의 key와 `project` 칸은 저널과 폴더 이름 그대로 둠(v0.6과 같음).
  - 찍힌 key로 `show`를 하고 찍힌 프로젝트 이름으로 폴더를 찾기 때문임.
- 줄 끝은 `\n`임.
- 엑셀용 BOM은 붙이지 않음.
- `-json`과 함께, 또는 `check`, `types`, `show`에 주면 오류로 끝남.

#### 읽기 전용

- 저널은 읽기 전용으로 엶.
  - software-factory가 돌고 있어도 열 수 있음.

### 사람 손 병합과 비용

software-factory가 저널에 적는 다섯 열을 속성으로 읽음.

- 실행의 `merged_head`
  - 병합된 검토 요청이 마지막으로 올린 커밋 그대로 병합됐으면 `same`임.
  - 사람 커밋이 더해진 뒤 병합됐으면 `changed`임.
  - 모르면 빈 값임. 이 열이 생기기 전의 행과 병합되지 않은 실행이 여기에 듦.
  - 글자 속성이라 `=`와 `!=`로만 고름.
- 실행의 `pushed_sha`: 그 실행이 올린 커밋임.
  - `merged_head`를 정할 때 병합 시점의 head와 견주는 값임.
- 단계와 실행의 `cost_micros`: 비용을 미국 달러 × 1,000,000의 정수로 적은 것임.
  - 실행의 값은 그 실행의 단계 비용 합임.
- 단계의 `turns`: 에이전트가 쓴 턴 수임.
- 셋 모두 숫자 속성이라 크기 조건과 `-stat`에 씀.
  - 적기 전의 행은 0임.

```
$ bin/ontology -C ~/projects -sum count run merged_head settled=merged
merged_head	count
same	2
changed	1
$ bin/ontology -C ~/projects -sum -stat cost_micros count step name name=agent
name	count	min	median	max	total
agent	12	0	650000	900000	5600000
```

(2026-12-10에 돌린 것. 결말, `merged_head`, 비용은 저널에 직접 적어 넣은 값임)

- 이 열들이 없는 저널(software-factory가 열을 더하기 전에 만든 것)에서는 실행과 단계의 `check`와 조회가 `no such column`으로 끝남.
  - 새 software-factory로 `poll`이나 `stats`를 한 번 돌리면 열이 생김.
- 비용이 0인 단계(에이전트를 부르지 않는 단계, 열을 더하기 전의 행)도 `count`와 중앙값에 듦.
  - 에이전트 단계만 보려면 `name=agent`로 거름.

### 그림자 병합 판정

software-factory의 `shadow_merge: true` 설정이 저널 표 `shadow_merges`에 적는 「자동 병합했다면」 판정을 `shadow_merge` 객체로 읽음.

- key는 `run_id`이고 실행과 링크로 이어짐. 속성은 `risk`, `would_merge`, `reason`, `created_at`임.
- 판정만 적은 것이고 실제 병합은 하지 않음. 설정을 켜지 않은 실행과 재작업 실행에는 행이 없음.

```sh
bin/ontology -d <저널> list shadow_merge would_merge=1                  # 병합했을 것이라고 본 판정
bin/ontology -d <저널> count shadow_merge risk,would_merge run.settled=merged  # 병합된 실행의 등급별 판정
```

- `shadow_merges` 표가 없는 저널(software-factory가 표를 더하기 전에 만든 것)은 빈 판정으로 읽지 않고 오류로 끝냄.
  - `check`, `shadow_merge`의 조회, `show run`이 `no such table: shadow_merges`로 끝남.
  - 실행, 단계 등 다른 객체의 `list`와 `count`는 그대로 됨.
  - 새 software-factory로 `poll`이나 `stats`를 한 번 돌리면 표가 생김.

### 문맥 페이지

software-factory가 실행마다 구현 지시의 문맥에 넣은 위키 페이지를 표 `context_pages`에 한 줄씩 적음.
그 한 줄이 문맥 페이지(`context`) 객체 하나이고 key는 행의 `id`임.

- `page`: 문맥 폴더(`memory.dir`) 기준 상대 경로(`배포 절차.md`)임.
  - `count context page`는 페이지별로 그 페이지가 적힌 실행의 수를 냄.
- `dropped`: 문맥 상한(`memory.max_bytes`) 때문에 지시에서 뺀 페이지면 1, 넣은 페이지면 0임.
  - 글자처럼 `=`와 `!=`로만 고름.
  - 쓰인 페이지만 세려면 `dropped=0`을 줌.
- `started_at`: 그 실행의 시작 시각(`runs.started_at`)임.
  - 시각 속성이라 `'started_at>=90d'`처럼 기간으로 거름.
  - 실행의 다른 속성(병합 여부)으로는 `'run.settled=merged'`처럼 링크로 거름.
- `run_id`: 그 실행임.
  - 링크 `run`으로 `show run`에 그 실행의 문맥 페이지들이 나옴.

```
$ bin/ontology -d <저널> count context page
page	count
go-style.md	3
테스트.md	2
큰-규범.md	1
$ bin/ontology -d <저널> count context page dropped=0 'started_at>=90d'
page	count
go-style.md	2
테스트.md	1
```

(2026-12-10에 돌린 것. 실행 하나의 시각은 저널에서 100일 전으로 옮겼음)

- `context_pages` 표가 없는 저널(software-factory가 이 표를 적기 전에 만든 것)에서는 `check`가 `객체 context: ... no such table: context_pages`로 끝남.
  - 링크를 따라 이 표를 읽는 `show run`도 `no such table: context_pages`로 끝남.
  - 실행과 단계의 `list`와 `count`는 그대로 됨.
- 표는 있고 `id`나 `started_at`이 없는 저널(software-factory PR #72 전의 정의)에서도 `check`가 `no such column`으로 끝남.
  - 그 PR 뒤의 팩토리로 열면 `started_at`은 0으로 생기지만 `id`는 생기지 않음.
  - 그런 운영 저널은 없음.

#### llm-wiki 규범 점검의 입력

- llm-wiki의 `python3 tools/lint.py --unused-norms <파일>`(승인했는데 지시에 들어가지 않은 규범)과 `--norm-effect <파일>`(규범이 들어간 실행과 빠진 실행의 결과 비교)은 저널에 있는 기록을 입력으로 받음.
- 저널이 있는 호스트의 ontology 저장소에서(`schema.yaml`을 상대 경로로 읽음) 아래로 두 파일을 만듦.
- llm-wiki처럼 `norms`를 문맥 폴더(`memory.dir`)로 두면 `page`가 곧 규범 파일 이름임.

```sh
# --unused-norms: 한 줄에 규범 파일 이름 하나. since와 아래 --since-days는 같은 기간
bin/ontology -C ~/projects q used-pages since=90d > used.tsv && tail -n +2 used.tsv | cut -f1 > used.txt

# --norm-effect: 실행마다 문맥에 오른 페이지 한 줄씩의 TSV(project, run_id, page, dropped, outcome, attempts)
bin/ontology -C ~/projects list run 'outcome!=' 'attempts>=1' 'started_at>=90d' > runs.txt
bin/ontology -C ~/projects list context 'started_at>=90d' > pages.txt
awk -F'\t' -v OFS='\t' '
FNR == 1 {
  split("", c); for (i = 1; i <= NF; i++) c[$i] = i
  n = split(NR == FNR ? "project key outcome attempts" : "project run_id page dropped", need, " ")
  for (i = 1; i <= n; i++) if (!(need[i] in c)) { print FILENAME ": 머리줄에 " need[i] " 열이 없습니다" | "cat 1>&2"; exit 1 }
  if (NR != FNR) print "project", "run_id", "page", "dropped", "outcome", "attempts"; next
}
NR == FNR { run[$c["project"] FS $c["key"]] = $c["outcome"] OFS $c["attempts"]; next }
($c["project"] FS $c["run_id"]) in run { print $c["project"], $c["run_id"], $c["page"], $c["dropped"], run[$c["project"] FS $c["run_id"]] }
' runs.txt pages.txt > effect.tsv
```

- `used.txt`와 `effect.tsv`를 위키 작업 폴더로 옮긴 뒤 그 폴더에서 실행함.

```sh
python3 tools/lint.py --unused-norms used.txt --since-days 90
python3 tools/lint.py --norm-effect effect.tsv
```

- `used-pages`는 저장된 질의임(`-sum count context page dropped=0 'started_at>={since}'`, 기본 90일).
  - `count`의 첫 칸이 이름 목록이라 머리줄과 수 칸만 잘라 냄.
  - `used.tsv`를 거치는 것은 ontology가 실패하면(`-C` 경로 오타 등) 0이 아닌 종료 코드로 멈추게 하려는 것임.
  - 파이프로 바로 이으면 종료 코드가 `cut`의 것이라 빈 `used.txt`가 생기고, lint가 승인한 규범을 모두 "사용 기록에 없음"으로 적음.
- `--norm-effect`의 TSV는 문맥 페이지의 `page`, `dropped`와 그 실행의 `outcome`, `attempts`를 한 줄에 둠.
  - `list`는 한 종류의 속성만 내므로 두 목록을 `project`와 실행 key로 이음.
  - llm-wiki가 다른 열을 허용해서 `project`, `run_id`는 그대로 둠.
  - 열 이름으로 칸을 찾으므로 스키마에 속성이 늘어도 그대로 실행됨.
  - 찾는 열 이름이 머리줄에 없으면(속성 이름이 바뀜, 앞 명령이 실패해 파일이 빔) 표준 오류에 적고 1로 끝남.
  - 이 확인이 없으면 macOS awk는 멈추지만 gawk, mawk, busybox awk는 머리줄만 있는 TSV를 내고 lint가 0으로 끝남.
- 끝나지 않은 실행(빈 `outcome`, 시도 0)은 `'outcome!='`, `'attempts>=1'`로 뺌.
  - llm-wiki가 그런 행을 읽지 못한 행으로 보고 1로 끝나기 때문임.
- 탭 표는 값 안의 탭과 줄바꿈을 공백으로 바꾸므로 TSV의 칸이 밀리지 않음.
  - 그 대신 탭이나 줄바꿈이 든 `page`(`리뷰<탭>규칙.md`)는 공백으로 바뀐 이름(`리뷰 규칙.md`)과 구별되지 않아 사용 기록과 효과 비교에 섞임.
  - `used-pages`에는 같은 이름 줄이 둘 찍힘.
  - `-C`로만 씀.
  - `-d`의 표에는 `project` 칸이 없음.
- `--norm-effect` 쪽을 저장된 질의로 두지 않은 것은 `report`가 모든 저장된 질의를 돌리기 때문임.
  - 그 입력은 실행마다 문맥 페이지 한 줄씩이라 90일이면 실행 수 × 페이지 수만큼 길어져 주간 보고를 덮음.
  - 같은 90일 기간인 `used-pages`(페이지별 합계)와 `replay-cases`(병합된 실행만)는 짧아 저장된 질의로 둠.

확인한 것

- 2026-12-14에 `testdata/factory-journal.sql`로 만든 프로젝트 둘의 저널과 llm-wiki `origin/99-orphan-links`의 `tools/lint.py`로 돌려 봄.
  - `--unused-norms`가 기록에 없는 규범 하나를 적고 1로 끝남.
  - `--norm-effect`가 규범마다 「판단 불가」 한 줄을 적고 0으로 끝남.
  - 실제로 팩토리를 돌린 저널로는 아직 해 보지 않음.
- 같은 날 #106의 명령으로 llm-wiki `origin/101-raw-secrets` 사본에서 다시 돌려 같은 결과를 얻음.
  - `-C` 경로가 틀리면 1로 끝나고 `used.txt`가 생기지 않음.
  - awk는 macOS awk, GNU Awk 5.3.2, mawk, busybox awk에서 열 이름이 없을 때 1로 끝남.

## 액션 제안

- `schema.yaml`의 `actions`에 "어느 종류의 객체가 어떤 조건에 맞으면 어떤 명령을 낼지"를 적음.
- `act <이름>`은 조건에 맞는 객체마다 명령 틀을 그 객체의 값으로 채운 줄을 찍기만 함.
  - 실행하지 않고 저널에도 쓰지 않음.

```
$ bin/ontology act
retry-usage-limit	run	에이전트 사용량 한도로 멈춘 실행의 일감을 다시 돌리는 명령. 그 일감의 가장 최근 실행일 때만. 한도가 풀린 뒤 그 프로젝트 폴더에서	outcome=interrupted cause=usage_limit	factory run {task_id}
$ bin/ontology -C ~/projects act retry-usage-limit
project	key	command
b	2	factory run T-2
$ bin/ontology -C ~/projects act retry-usage-limit 'started_at>=0w'   # 이번 주에 멈춘 것만
project	key	command
```

(2026-12-14 월요일에 돌린 것. 결과 `interrupted`와 원인 `usage_limit`은 저널에 직접 적어 넣은 값임)

- 팩토리는 사용량 한도로 멈춘 실행을 `outcome=interrupted`, `cause=usage_limit`으로 닫음(시도 수를 세지 않음)
  - 2026-12-18까지 이 액션의 조건이 `outcome=escalated`라 실제 저널에서는 아무것도 걸리지 않았음
- 그 일감은 `ready`로 돌아가 다음 `poll`이 다시 가져감. 이 액션은 한도가 풀린 뒤 기다리지 않고 바로 돌릴 때 씀
- `latest_per: task_id`라서 그 일감의 가장 최근 실행일 때만 냄
  - 2026-12-18까지는 같은 일감이 다시 돌아 올라간 뒤에도 옛 실행을 계속 제안했음

```yaml
actions:
  - name: retry-usage-limit                 # 소문자, 숫자, -, _
    description: 에이전트 사용량 한도로 멈춘 실행의 일감을 다시 돌리는 명령
    on: run                                 # 객체 종류
    when: [outcome=interrupted, cause=usage_limit]  # 조건. 비울 수 없다
    latest_per: task_id                     # 선택. 이 속성 값이 같은 것 가운데 key가 가장 큰 것만 본다
    command: factory run {task_id}          # {이름}은 on 종류의 key나 속성
```

- `latest_per`의 key 견줌: 정수끼리는 수로, 글자끼리는 사전순, 정수가 글자보다 앞. 그 속성 값이 빈 객체는 묶지 않고 각각 봄
- `act`(이름 없음)는 액션마다 이름, 종류, 설명, 조건, 명령 틀을 한 줄로 냄.
  - 저널 없이도 됨.
- `act <이름> [조건 ...]`의 조건은 `when`에 더해져 모두 맞는 객체만 남음.
  - 조건의 규칙은 `list`와 같음.
- 값은 셸의 한 낱말로 넣음.
  - 영문자, 숫자, `_./:@%+=,-`만 든 값은 그대로 넣음.
  - 그 밖의 글자(공백, 한글, `;`, `$`)가 들거나 빈 값이면 작은따옴표로 감쌈.
  - 일감 제목에 `$(...)`가 들어도 명령 줄의 뜻이 바뀌지 않음.
- 자리표시자는 따옴표 밖의 낱말 자리에 둠(`factory note {title}`, `--id={id}`).
  - 따옴표는 `act`가 붙임.
  - `"{title}"`, `'{title}'`처럼 따옴표 안, 백틱이나 `$(` 안, `$`나 `\` 바로 뒤에 두면 틀의 따옴표와 `act`의 따옴표가 짝을 이뤄 값이 명령으로 읽힘.
  - 그래서 스키마를 읽을 때 오류로 끝남.
- key, `project`, 채울 값에 제어 문자(탭, 줄바꿈, CR 등)가 든 객체는 건너뛰고 표준 오류에 `알림: 액션 <이름>: ...` 한 줄을 씀.
  - 탭이 든 key는 `command` 칸을 밀어내 `cut -f2 | sh`가 key 안의 글자를 명령으로 돌리기 때문임.
  - 표의 칸과 종료 코드는 그대로임.
- 채울 값이 `-`로 시작하는 객체(일감 이름 `--help`)도 같은 알림을 내고 건너뜀.
  - 따옴표로 감싸도 명령이 옵션으로 읽기 때문임.
  - 값 가운데의 `-`(`T-1`)는 그대로임.
- `-C`에서는 `project` 칸이 그 명령을 돌릴 프로젝트 폴더임.
  - 폴더로 옮겨 가는 일은 명령 줄에 넣지 않음.
- 찍힌 줄을 `sh`에 넘길지는 사람이 정함.
  - 이 도구는 `os/exec`를 쓰지 않음.
- 정의가 틀리면 스키마를 읽을 때 `액션 <이름>: `이 붙은 오류로 끝남.
  - 틀린 경우는 이름 모양, 겹치는 이름, 빈 설명, 모르는 종류, 빈 `when`, 읽을 수 없는 조건, 빈 명령이나 두 줄 명령, key와 속성이 아닌 `{이름}`, 따옴표 안의 `{이름}`임.
- `-s`, `-d`, `-C` 밖의 옵션과 함께 주면 오류로 끝남.

## 한 주에 한 번 보는 것

- 여러 저장소를 혼자 볼 때 한 주에 한 번 아래 아홉을 차례로 실행함.
  - 이 아홉은 주마다 보는 기본 묶음이고, 저장된 질의 전체는 아래 표에 있음.
  - 지표마다 표 하나가 나옴.
- 아홉은 `schema.yaml`의 `queries`에 저장된 질의임.
  - `bin/ontology q`가 이름, 설명, 실제로 도는 인자를 보여 줌.
- 기간은 매개변수 `since`이고 기본값 `4w`(온 주 넷과 이번 주)임.
  - 그래서 어느 요일에 돌려도 주의 줄이 잘리지 않음.

```sh
bin/ontology -C ~/projects q results       # 1. 주마다 결과별 실행 수
bin/ontology -C ~/projects q merge-rate    # 2. 결말이 난 검토 요청의 병합률
bin/ontology -C ~/projects q first-pass    # 3. 첫 시도 검증 통과율
bin/ontology -C ~/projects q attempts      # 4. 실행당 시도 수의 중앙값과 최대
bin/ontology -C ~/projects q review-wait   # 5. 병합까지 기다린 시간
bin/ontology -C ~/projects q waiting       # 6. 지금 기다리는 검토 요청
bin/ontology -C ~/projects q stale         # 7. 3일 넘게 기다린 것
bin/ontology -C ~/projects q escalated     # 8. 이번 주에 사람에게 넘어간 것
bin/ontology -C ~/projects q causes        # 9. 실행이 멈춘 원인별 수
```

- `report`는 `schema.yaml`의 저장된 질의 모두를 `schema.yaml`에 적힌 순서(아래 표의 순서)로 한 번에 실행함.
  - 질의마다 `# 이름: 설명` 한 줄 뒤에 `q <이름>`과 같은 표가 나옴.
  - 질의 사이는 빈 줄 하나임.

```
$ bin/ontology -C ~/projects report
# results: 주마다 결과별 실행 수
started_at:week	escalated	published
2026-11-16	0	1
...

# merge-rate: 결말이 난 검토 요청의 병합률
settled_at:week	total	closed	merged
...
```

- 매개변수는 모두 기본값임.
  - 기간을 바꾸려면 그 질의를 `q <이름> since=8w`로 따로 실행함.
- 질의 하나가 오류로 끝나면 거기서 멈추고 `질의 <이름>: `이 붙은 오류와 종료 코드 1로 끝남.
  - 그때까지의 표는 남음.
- `-C`로만 씀.
  - 저장된 질의 대부분이 `-sum`이라 `-d`로는 첫 질의에서 끝남.
  - `-s`와 `-C` 밖의 옵션은 오류로 끝남.

각 질의가 도는 명령은 아래와 같음(`-C ~/projects` 뒤에 붙는 인자).

| 이름 | 인자 |
|---|---|
| `results` | `-sum -wide count run started_at:week,outcome 'started_at>={since}'` |
| `merge-rate` | `-sum -share count run settled_at:week,settled 'settled_at>={since}'` |
| `first-pass` | `-sum -share count step started_at:week,ok name=verify attempt=1 'started_at>={since}'` |
| `review-pass` | `-sum -share count step started_at:week,ok name=review 'started_at>={since}'` |
| `review-miss` | `-sum -share count run settled_at:week,merged_head settled=merged 'merged_head!=' 'settled_at>={since}'` |
| `attempts` | `-sum -stat attempts count run started_at:week 'outcome!=' 'started_at>={since}'` |
| `review-wait` | `-sum -stat review_h count run settled_at:week settled=merged 'settled_at>={since}'` |
| `waiting` | `list run @waiting` |
| `stale` | `list run @stale` |
| `escalated` | `list run outcome=escalated 'started_at>={since}'` (`since` 기본값 `0w`) |
| `lead-time` | `-sum -stat lead_h count run settled_at:week settled=merged 'settled_at>={since}'` |
| `rework` | `-sum -share count run settled_at:week,bug settled=merged 'settled_at>={since}'` |
| `causes` | `-sum count run cause 'cause!=' 'started_at>={since}'` |
| `reverts` | `-sum count run reverted_at:week 'reverted_at>={since}'` |
| `revert-rate` | `-sum -ratio 'reverted_at!=' count run merged_at:week 'merge_sha!=' 'merged_at>={since}'` |
| `used-pages` | `-sum count context page dropped=0 'started_at>={since}'` (`since` 기본값 `90d`) |
| `replay-cases` | `list run settled=merged 'base_sha!=' 'settled_at>={since}'` (`since` 기본값 `90d`, `-d`로도 씀) |

둘째 질의는 그 주에 결말이 난 검토 요청 가운데 병합된 비율임.

- `review-pass`는 리뷰 단계의 승인율임.
  - 낮아진 것이 구현 탓인지 리뷰어 탓인지는 이 수로 가르지 못함.
- `review-miss`는 리뷰가 놓친 것의 근사임.
  - 병합된 실행 가운데 사람 커밋이 더해진 뒤 병합된 것(`changed`)의 비율임.
  - 리뷰어가 승인했는데 사람이 고쳐야 했다는 뜻이라 높으면 리뷰 지시를 봄.
  - 올린 커밋 그대로 병합됐는지 모르는 실행(빈 값)은 세지 않음.
- 리뷰어가 틀리게 거절한 것(오탐)은 저널에 사람의 판정이 없어 재지 못함.

```
$ bin/ontology -C ~/projects q merge-rate
settled_at:week	total	closed	merged
2026-11-09	1	0%	100%
2026-11-16	0		
2026-11-23	1	0%	100%
2026-11-30	1	100%	0%
2026-12-07	0		
```

(2026-12-10 목요일에 돌린 것)

- 병합률과 기다린 시간은 `settled_at`으로 묶음.
  - 분모는 그 주에 결말이 난 것임.
  - `'settled_at>=4w'`가 결말이 없는 실행을 뺌.
- 병합률은 건수(`total`)와 함께 읽음.
  - 한 주에 1건이면 100%도 0%도 1건임.
- 첫 시도 통과율은 테스트가 약하면 부풀려짐.
  - 검증이 통과한 것과 일감이 맞게 된 것은 다름.
- 시도 수는 `'outcome!='`로 아직 도는 실행을 뺌.
  - 중앙값과 최대를 함께 보면 한 실행이 시도를 다 쓴 주가 드러남.
- 기다린 시간의 `settled_at`은 `poll`이 결말을 확인한 때임.
  - 실제로 병합된 때보다 `poll` 주기만큼 늦을 수 있음.
- 6과 7은 지금 이 순간의 목록이라 주마다 묶지 않음.
  - `@waiting`은 `outcome=published settled_at=`임.
  - `@stale`은 거기에 `'ended_at<3d'`(올린 지 3일이 넘은 것)를 더한 조건 묶음임.
- 8의 `0w`는 이번 주 월요일 0시임.

#### 저장된 질의

```sh
bin/ontology q                                         # 이름, 설명, 인자 (저널 없이도 된다)
bin/ontology -C ~/projects q merge-rate since=8w       # 매개변수를 바꿔서
bin/ontology -json -C ~/projects q waiting             # -json은 부르는 쪽이 준다
```

- `ontology <옵션> q <이름> [매개변수=값 ...]`은 명령줄의 옵션 뒤에 질의의 인자를 붙여 손으로 친 것과 같은 출력과 오류를 냄.
- 정의는 `schema.yaml`의 `queries`임.
  - 원소마다 `name`, `description`, `params`(매개변수와 기본값), `args`(명령줄에서 `-d`나 `-C` 뒤에 적는 인자 그대로)임.
  - `args` 안의 `{since}`가 매개변수의 값으로 바뀜.
  - `args`의 중괄호는 자리표시자 자리라서 안의 이름이 소문자, 숫자, `_`가 아니면(`{Since}`) 스키마를 읽을 때 오류로 끝남.
- `-d`, `-C`, `-s`는 부르는 사람이 정하므로 정의에 넣지 않음.
- 질의가 질의를 부르는 `q`와 `report`도 넣지 않음.
  - `report`는 그 질의를 다시 돌려 스택이 넘칠 때까지 되부름.
- `-fail`도 명령줄에서만 줌.
  - 질의에 들면 `report`가 결과 있는 그 질의에서 멈추기 때문임.
- 매개변수를 바꾼 뒤의 인자도 같은 규칙임.
  - `'{opt}'` 자리에 `-d=x.db`나 `q`가 오면 오류로 끝남.
  - 기본값이 그렇게 펼쳐지는 정의는 스키마를 읽을 때 오류로 끝남.
- `-sum`이 든 질의(`results` 등)는 `-C`로만 실행됨.
  - `-d`로 부르면 `-sum은 -C의 count에만 씁니다`로 끝남.
- 모르는 이름, 정의에 없는 매개변수, `이름=값` 모양이 아닌 인자는 오류로 끝남.
- 정의의 이름 모양(소문자, 숫자, `-`, `_`), 겹치는 이름, 빈 설명, 선언하지 않았거나 쓰지 않는 매개변수는 스키마를 읽을 때 오류로 끝남.

### DORA 지표에 가깝게 보기

- DORA 지표 가운데 변경 리드 타임, 재작업률, 변경 실패율과 LinearB식 단계별 사이클 시간을 지금 명령으로 근사함.
- 팩토리에는 배포가 없어서 배포 자리에 병합 확인(`settled=merged`, `settled_at`)을 둠.
- 리드 타임과 재작업률은 저장된 질의 `lead-time`, `rework`로도 실행됨(`lead_h`는 `settled_at-started_at:h`).

```sh
# 리드 타임: 병합된 실행이 시작한 때부터 병합을 확인한 때까지
bin/ontology -C ~/projects -sum -stat settled_at-started_at:h count run settled_at:week settled=merged 'settled_at>=4w'
# 재작업률: 병합된 실행 가운데 결함 일감(bug=1)의 비율
bin/ontology -C ~/projects -sum -share count run settled_at:week,bug settled=merged 'settled_at>=4w'
# 단계별 사이클 시간: 실행 안의 단계마다 걸린 초
bin/ontology -C ~/projects -sum -stat ended_at-started_at:s count step name 'started_at>=4w'
# 실행 시간(분)과 올린 뒤 결말 확인까지 기다린 시간
bin/ontology -C ~/projects -sum -stat ended_at-started_at:m count run outcome 'started_at>=4w'
bin/ontology -C ~/projects -sum -stat settled_at-ended_at:h count run settled 'settled_at>=4w'
```

```
$ bin/ontology -C ~/projects -sum -stat settled_at-started_at:h count run settled_at:week settled=merged 'settled_at>=4w'
settled_at:week	count	min	median	max	total
2026-11-09	1	5	5	5	5
2026-11-16	0				
2026-11-23	1	72	72	72	72
2026-11-30	0				
2026-12-07	0				
$ bin/ontology -C ~/projects -sum -share count run settled_at:week,bug settled=merged 'settled_at>=4w'
settled_at:week	total	0	1
2026-11-09	1	100%	0%
2026-11-16	0		
2026-11-23	1	0%	100%
2026-11-30	0		
2026-12-07	0		
$ bin/ontology -C ~/projects -sum -stat ended_at-started_at:s count step name 'started_at>=4w'
name	count	min	median	max	total
agent	11	0	0	0	0
verify	11	0	0	0	0
accept	9	0	0	0	0
comment	7	0	0	0	0
open_cr	7	0	0	0	0
push	7	0	0	1	1
set_review	7	0	0	0	0
$ bin/ontology -C ~/projects -sum -stat settled_at-ended_at:h count run settled 'settled_at>=4w'
settled	count	min	median	max	total
merged	2	5	38.5	72	77
closed	1	24	24	24	24
```

(2026-12-10 목요일에 돌린 것. 에이전트가 `echo` 한 줄인 테스트 프로젝트라 단계 시간이 0초임. 결말, 결함 표시는 저널에 직접 적어 넣은 값임)

- 리드 타임의 DORA 정의는 커밋부터 운영 배포까지임.
  - 여기서는 실행 시작부터 `poll`이 병합을 확인한 때까지라서 커밋 시각 대신 실행 시작을, 배포 대신 병합 확인을 씀.
  - Datadog처럼 중앙값(`median`)으로 읽음.
- 같은 일감의 앞선 실행(사람에게 넘어갔다가 다시 돌린 것)은 리드 타임에 들지 않음.
  - 병합된 실행 하나의 시작부터 셈.
- `settled_at`은 `poll`이 결말을 확인한 때라서 실제로 병합된 때보다 `poll` 주기만큼 늦음.
  - 리드 타임과 기다린 시간이 그만큼 길게 나옴.
- 재작업률의 DORA 정의는 배포 가운데 결함을 고치는 계획 밖의 일의 비율임.
  - 여기서는 병합된 실행 가운데 `bug=1`의 비율임.
  - `bug`는 일감 글의 결함 표시라서 그 결함이 앞서 병합된 변경 때문인지는 모름.
- `-share`의 칸은 결과에 나온 값만 생김.
  - 기간 안에 결함 일감이 하나도 병합되지 않으면 `1` 칸이 없음.
  - 건수(`total`)와 함께 읽음.
- 단계별 사이클 시간은 LinearB의 coding에 실행 안의 단계(`agent`, `verify`)와 실행 시간을, review에 올린 뒤 기다린 시간(`settled_at-ended_at`)을 맞춤.
  - pickup(검토를 시작한 때)과 deploy는 저널에 시각이 없음.
- 시각은 초 단위로 빼서 1초 안에 끝난 단계는 0임.

#### 변경 실패율

- 변경 실패율은 병합 뒤 되돌림의 비율로 근사함.
  - 저장된 질의 `revert-rate`가 병합한 주마다 되돌림을 지켜본 병합(`merge_sha!=`) 가운데 되돌린 것(`reverted_at!=`)의 비율을 냄.

```
$ bin/ontology -C ~/projects q revert-rate
merged_at:week	count	match	ratio
2026-11-16	1	0	0%
2026-11-23	2	0	0%
2026-11-30	1	1	100%
2026-12-07	2	0	0%
2026-12-14	0	0	
```

(2026-12-14 월요일에 돌린 것. 병합과 되돌림은 저널에 직접 적어 넣은 값임)

- 인자는 `-sum -ratio 'reverted_at!=' count run merged_at:week 'merge_sha!=' 'merged_at>={since}'`임.
  - 같은 병합이 분모와 분자에서 같은 주(병합한 주)에 듦.
  - 되돌린 때로 묶는 `reverts`와 주가 다를 수 있음.
- 팩토리는 `limits.revert_watch_days`를 켠 GitHub 프로젝트에서만 `merge_sha`, `merged_at`, `reverted_at`을 적음.
  - 켜지 않은 프로젝트의 병합은 분모에 들지 않음.
- 최근 주의 병합은 지켜보는 기간이 끝나기 전이라 비율이 낮게 나올 수 있음.
- DORA의 변경 실패율은 배포 가운데 운영에서 실패를 일으킨 비율임.
  - 되돌리지 않고 앞으로 고친 실패는 여기에 들지 않음.

### replay 사례 뽑기

- `q replay-cases`는 software-factory의 `factory replay`에 쓸 사례 후보를 냄.
  - 병합된 실행 가운데 `base_sha`가 있는 것임. 사람이 받아들인 답이 있는 일감이라 사례로 쓰기 좋음.
  - `merged_head=same`은 올린 그대로 병합된 것이고 `changed`는 사람이 고친 뒤 병합된 것임. `changed`가 더 어려운 사례임.
  - 기간은 `since`이고 기본값은 `90d`임.
- 사례 폴더의 `case.yaml`에 옮길 값은 `base_sha`임. `repo`는 저널에 없어 사람이 적음.
- holdout은 사람이 정함.
  - 한 가지 방법은 그 실행이 올린 커밋(`pushed_sha`)에서 바뀐 테스트 파일을 사례의 `holdout/`에 두는 것임.
  - 재생하는 에이전트는 `base_sha`에서 시작하므로 그 테스트를 보지 못함.

```sh
bin/ontology -d <저널> -json q replay-cases since=180d
```

- 필요한 열만 보려면 위 출력을 `jq -r '.[].properties | [.task_id, .base_sha, .pushed_sha, .merged_head] | @tsv'`에 넘김.

### 아직 볼 수 없는 것

- DORA의 배포 빈도와 복구 시간
  - 팩토리에는 배포와 장애 기록이 없음.
- 되돌림 밖의 변경 실패
  - 결함 일감이 어느 병합된 실행을 고치는지 저널에 적히지 않음.
  - 재작업률과 구별하려면 그 링크가 필요함.

## 스키마

```yaml
objects:
  run:
    table: runs          # 읽을 표
    key: id              # 이 열의 값이 객체의 이름. 같은 값의 행이 여럿이면 한 객체로 보고 속성은 가장 큰 값을 쓴다
    properties: [task_id, outcome]
    times: [started_at]  # 밀리초 시각으로 읽을 속성. 0과 빈 값은 없는 시각으로 본다. 저널에서 INTEGER로 선언된 열만 적는다. 아니면 check가 알린다
    numbers: [attempts]  # 정수로 견줄 속성. 저널에서 INTEGER로 선언된 열만 적는다. 아니면 check가 알린다
    descriptions:        # key와 속성의 뜻을 한 줄로. 단위가 있으면 여기에 적는다. types가 찍는다
      attempts: 그 실행의 시도 수
links:
  - {name: task, from: run, column: task_id, to: task}   # run의 task_id가 task의 key
```

- 이름은 소문자·숫자·`_`만 받음.
  - 스키마의 이름이 SQL에 그대로 들어가기 때문임.
- `descriptions`의 이름은 그 객체의 key나 속성이어야 하고 글은 한 줄이어야 함.
  - 아니면 스키마를 읽을 때 오류로 끝남.
- `types`는 객체 줄 바로 아래에 설명이 있는 이름마다 두 칸 들여 쓴 `  <이름>: <설명>` 줄을 key, `properties` 순서로 냄.
  - 설명은 `list`, `show`, `-json`에는 나오지 않음.

```
$ bin/ontology types
...
step	steps.id	run_id, attempt, name, ok, detail, cost_micros, turns, model, prompt_sha, started_at, ended_at
  attempt: 몇 번째 시도의 단계인지
  ok: 통과했으면 1, 실패했으면 0
  cost_micros: 비용. 미국 달러 × 1,000,000의 정수. 적기 전의 행은 0
  turns: 에이전트가 쓴 턴 수. 적기 전의 행은 0
  model: 에이전트 단계의 모델 이름(여럿이면 이름순으로 쉼표로 이음). 모르면 빈 값
  prompt_sha: 에이전트 단계 지시 글의 SHA-256 16진수
...
```

- `times`나 `numbers`에 글자 열을 적으면 조건이 오류 없이 틀린 답을 냄.
  - SQLite가 글자 값을 어떤 정수보다 크다고 견주기 때문임.
- `check`는 두 목록의 속성이 저널에서 정수로 선언된 열인지 봄.
  - 아니면 그 객체와 속성을 알리고 종료 코드 1로 끝남.

#### 팩토리 표가 바뀔 때

- software-factory가 저널의 표를 바꾸면 `check`가 실패함.
- 테스트는 팩토리의 고정 커밋이 실제로 만든 표 정의(`testdata/factory-journal.sql`, 커밋과 만든 방법은 파일 머리 주석)로 빈 저널을 만들어 `check`를 실행함.
  - 스키마의 객체마다 key와 속성이 그 표에 있는지 봄.
  - `store_test.go`가 손으로 옮긴 표 정의(`journalDDL`)가 그것과 열 이름과 선언 형까지 같은지 봄.
- 팩토리를 올리면 그 파일을 새 커밋으로 다시 뽑고 테스트가 알리는 곳(`schema.yaml`, `journalDDL`)을 고침.
- ontology는 software-factory를 Go 의존성으로 들이지 않음.
- software-factory가 열을 더하기만 하면 조회는 그대로 맞게 돌고 `check`가 `알림:` 줄로 알림.
  - 종료 코드는 0 그대로임.

```
$ bin/ontology -d <저널> check
알림: 표 runs, 열 review_url: 어느 객체의 key나 속성도 아닙니다
스키마와 저널이 맞습니다
```

- 스키마가 읽는 표에 어느 객체의 key나 속성도 아닌 열이 있으면 알림.
  - 같은 표를 읽는 객체가 여럿이면(`runs`를 `task`와 `run`이 읽음) 그 객체들이 읽는 열을 모두 합쳐 봄.
- 이름이 `_at`으로 끝나는 정수 열을 속성으로 읽으면서 `times`에 적지 않았으면 알림.
  - 시각인데 밀리초 수로 찍히고 시각 조건을 받지 않는 속성임.
- 읽다가 실패한 객체의 표는 오류로 알리고 그 표의 열 알림은 내지 않음.
  - 오류와 알림이 함께 있으면 알림 줄을 먼저 찍고 종료 코드는 1임.
- 스키마가 읽지 않는 표(팩토리가 새로 만든 표)는 알리지 않음.

## 검사

- main에 push할 때와 PR마다 GitHub Actions(`.github/workflows/ci.yml`)가 일곱 가지를 이 순서로 실행함.
  - `test -z "$(gofmt -l .)"`
  - `go vet ./...`
  - golangci-lint: 공식 액션(`golangci/golangci-lint-action`)으로 v2.15.0을 받아 설정 파일 없이 기본 린터로 실행함.
  - `go run . lint types`: `types/`와 `links/`의 정의를 `schema/ontology.v1.json`으로 검사함. 지금 폴더를 읽고 `-s`와 저널이 필요 없음. 이름의 원본은 `docs/design/domain-ontology.md`의 표이고 `defs/domain_test.go`가 대조함.
  - `go run ./cmd/migrate-gen -check -base HEAD^1`: 정의 차이의 SQL이 `migrations/`의 새 파일에 있는지 확인함.
  - `go test ./...`
  - `go run . lint actions`: `actions/`의 액션 유형 정의를 검사함.
- 다른 작업(`migrate`)은 Postgres 18에서 `go test -p 1 -tags integration ./migrate/... ./store/... ./actionlog/... ./collect/... ./cmd/collector/... ./worm/... ./authz/... ./retention/... ./api/...`를 실행함.
  - `-p 1`: `store`, `actionlog`, `collect`의 패키지들, `cmd/collector`, `worm`, `authz`, `retention`, `api`가 같은 서버에 같은 이름의 DB와 역할을 만들어 패키지를 하나씩 실행함.
  - `migrate`: 생성한 SQL을 bot-deploy의 `bot-migrate`로 배포 셋에 나눠 적용함.
  - `store`: `migrations/`를 적용한 DB에서 이력 트리거와 역할별 권한을 확인함. 서버에 `ontology` DB와 역할을 만들었다 지우므로 버려도 되는 서버에서만 실행함.
  - `actionlog`: 같은 순서로 만든 DB에서 액션 기록의 해시 연쇄, 지우기, 검사를 확인함.
  - `collect/core`: 수집기의 쓰기 규칙과 inbox 읽기를 확인함. bot-runtime의 마이그레이션과 Temporal CLI를 내려받아 이벤트가 객체가 되기까지를 실제 서버로 실행함.
  - `collect/botrun`: 나뉘거나 겹쳐서 온 span이 `BotRun` 하나로 합쳐지는지, 값 오류에 503으로 답하지 않는지 확인함.
  - `collect/endpoint`: ops-board의 골든 파일과 고정 입력으로 `Endpoint`의 객체와 파생 속성을 확인함.
  - `collect/idp`: 그룹 파일에 맞추기, 인원 감소의 거부, 퇴사자의 가명 처리 뒤에도 액션 기록이 이어지는지를 확인함.
  - `collect/ops`: 알림의 해소, 재대조, 게이트웨이와 다른 차단의 표시, inbox에서 객체까지의 지연을 확인함.
  - `collect/reconcile`: 놓친 웹훅을 예약된 재대조가 고치는지, 일부만 읽은 목록으로 지우지 않는지를 실제 Temporal 서버로 확인함.
  - `collect/schedule`: 정의가 같은 예약을 고치지 않는지, 고치는 사이에 사람이 멈춘 상태가 남는지를 Temporal 서버의 두 예약 구현에서 확인함.
  - `collect/resync`: 구간의 재처리, 보관 30일 밖의 전체 재대조, 수집기의 커서가 그대로인지를 `ontology resync` 명령으로 확인함.
  - `cmd/collector`: 설정한 출처마다 재대조가 생기는지, 수집기가 `resync`를 받는지를 확인함.
  - `collect/access`: 접근 목록의 교체와 만료, 실패했을 때 그대로 두는지, 예약을 실제 Temporal 서버에서 확인함.
  - `authz`: 표지가 빠진 비공개 객체의 거부와 사람이 통과하는 표지를 DB 함수로 확인함. 행 보안이 주체마다 통과한 표지의 객체만 보여 주는지, 요청 사이에 주체가 남지 않는지는 `ontology_api`와 `ontology_analyst`로 직접 질의해 확인함. 방 구성원 모두가 볼 수 있는지의 판정을 구성원마다 읽은 결과와 견줌. 봇은 요청자와 봇 정의의 범위에 모두 드는 객체만 읽는지를 봄.
  - `worm`: 같은 DB의 연쇄를 SeaweedFS에 내보내고 지우기를 시도하고 복원함. 저장소를 컨테이너로 띄우므로 Docker가 필요함.
  - `api`: 질의의 조건, 링크, 쪽 나눔, 상한 셋을 `ontology_api`로 접속한 처리기로 확인함. 숨은 객체를 넣기 전과 뒤의 응답이 같은지도 봄.
  - `retention`: 월 파티션과 보관 기간의 경계, 지워진 객체의 정리, Temporal 예약을 확인함. Temporal 개발 서버는 테스트가 내려받아 띄움.
- `compat`(`.github/workflows/compat.yml`)은 이전 버전의 DB 테스트를 지금 `migrations/`를 적용한 DB에서 실행함(`tools/compat/run.sh`). 이전 버전을 고르는 규칙은 `docs/design/compat-ci.md`에 있음.
- `migration-number`(`.github/workflows/migrations.yml`)는 PR을 기준 브랜치의 최신 커밋과 병합한 결과에서 `migrations/`의 번호가 겹치면 실패함. 병합 충돌이 있어도 대조할 수 없어 실패함.
  - `main`의 `migrations/`가 바뀌면 `.github/workflows/migrations-rerun.yml`이 열린 PR의 이 검사를 다시 실행함. 다시 실행하지 못한 PR이 있으면 그 번호를 적고 실패함.
  - 번호가 겹친 PR은 자기 파일의 번호를 올려 다시 push함.
  - 처음 실행한 지 30일이 지난 검사는 GitHub이 다시 실행하지 않음. 그 PR은 새 커밋을 push하거나 닫았다가 다시 엶.
  - 두 워크플로의 스크립트는 `tools/migrations`의 테스트가 실행함. git 2.38 이상, bash, jq가 필요함.
- `go vet`과 `go test`는 `.factory.yaml`의 verify와 같음.
  - gofmt는 verify에서 `go`가 고른 도구 모음의 것(`"$(go env GOROOT)/bin/gofmt"`)을 씀. CI는 `setup-go`가 `go.mod`의 판을 PATH에 넣어 같은 판임.
  - golangci-lint는 CI에서만 실행됨.
- CI의 기계는 UTC라서 테스트를 `TZ=America/Los_Angeles`로 한 번 더 실행함.
  - 시각이 UTC보다 하루 앞 날짜로 찍히는 시간대임.
- Go 버전은 `go.mod`에서 읽음.

#### 액션 기록의 연쇄 검사

```sh
go run ./cmd/action-log verify                           # 연쇄만
go run ./cmd/action-log verify -bodies                   # 본문까지
go run ./cmd/action-log verify -anchor <번호>:<해시>     # 앞서 적어 둔 자리와 비교
```

- 접속 정보는 `PG*` 환경 변수에서 읽음. DB 소유자로 접속하고 운영에서는 `PGSSLMODE=verify-full`을 줌.
- 어긋남마다 `<코드> <번호> <기록 ID>` 한 줄, 마지막에 행의 수와 머리의 `<번호>:<해시>`를 찍음.
- 종료 코드: 어긋남이 없으면 0, 있으면 1, 잘못된 인자는 2, 검사하지 못하면 3.
- 형식, 어긋남의 코드, 지우는 방법은 `docs/design/object-store.md` 「액션 기록의 연쇄」에 있음.

#### 액션 기록의 내보내기와 본문 백업

```sh
go run ./cmd/action-log export            # 앞 덤프 다음의 연쇄를 오늘 덤프로. Object Lock 버킷에 5년
go run ./cmd/action-log verify-export     # 내보낸 덤프를 모두 검사
go run ./cmd/action-log backup            # 본문 백업을 DB와 맞추고 지운 기록의 백업을 지움
go run ./cmd/action-log restore -bodies   # 빈 DB에 연쇄와 본문을 복원
```

- 저장소는 `AWS_ENDPOINT_URL_S3`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `ACTION_LOG_WORM_BUCKET`, `ACTION_LOG_BODY_BUCKET`에서 읽음.
- 종료 코드의 뜻은 위와 같음. 날마다 실행할 순서, 삭제 요청, 실패했을 때 할 일은 `docs/design/worm-export.md`에 있음.

#### 온톨로지 API

```sh
export ONTOLOGY_API_LISTEN_ADDRESS=127.0.0.1:8080
export ONTOLOGY_API_DATABASE_URL='postgres://ontology_api@<호스트>/ontology?sslmode=verify-full&passfile=<파일>'
export ONTOLOGY_ROLES_FILE=authz/testdata/roles.json
export ONTOLOGY_CALLER_KEYS_FILE=<키 파일>
export ONTOLOGY_SLACK_WORKSPACE=<Slack 워크스페이스 ID>
go run ./cmd/api
```

- 경로는 `POST /v1/query`(객체 집합 질의), `GET /v1/issues/{id}`(이슈의 저장소), `POST /v1/authz/role-check`(역할 확인), `POST /v1/authz/room-check`(방 구성원의 열람 확인), `GET /healthz`, `GET /readyz`.
- 정의는 지금 폴더의 `types/`, `links/`, `schema/`에서 읽음. 다른 폴더면 `ONTOLOGY_DEFINITIONS_DIR`에 적음.
- 요청과 응답의 형식은 `api/openapi.yaml`, 조건의 문법과 상한, 키 파일의 모양은 `docs/design/query.md`에 있음.
- 종료 코드: 신호를 받고 끝나면 0, 설정이나 실행의 오류는 1, 인자가 있으면 2.

#### 수집기

```sh
go run ./cmd/collector                   # inbox를 따라 계속 실행
go run ./cmd/collector reconcile         # 출처마다 정해진 주기로 재대조
go run ./cmd/collector reconcile-issue   # GitHub·Jira 이슈 전체를 저장된 것과 한 번 맞춤
go run ./cmd/collector endpoint          # ops-board가 내보낸 시간별 지연을 한 번 반영
```

- bot-runtime inbox의 이벤트가 가리키는 객체를 출처 API에서 다시 읽어 객체 저장소에 씀. 이벤트 본문의 값은 쓰지 않음.
- GitHub의 저장소, PR, 커밋, 체크를 읽음(`docs/design/collect-github.md`). 읽기 전용 GitHub App의 설정이 없으면 시작하지 않음.
- GitHub과 Jira의 이슈를 읽음. 둘 다 설정하지 않으면 시작하지 않음. 설정과 `reconcile-issue`의 동작은 `docs/design/collect-issue.md`에 있음.
- 알림, 장애, 배포 수집기는 출처의 환경 변수가 있을 때 켜짐.
- `reconcile`은 놓친 웹훅과 지워진 객체를 찾아 고치고, 고친 수를 `ontology_reconcile_drift_total`로 OTLP 주소에 보냄. 주기와 설정은 `docs/design/reconcile.md`에 있음.
- `go run ./cmd/collector reconcile-ops`는 알림, 장애, 배포를 한 번 재대조하고 게이트웨이의 차단 목록과 다른 `IpBlock`을 표시함(`docs/design/collect-ops.md`).
- `endpoint`는 `Endpoint` 객체와 `p50_ms_by_hour`, `slow_hours_14d` 같은 파생 속성을 씀. 환경 변수, 종료 코드마다 할 일은 `docs/design/collector-endpoint.md`에 있음.
- 환경 변수, 쓰기 규칙, 수집기를 더하는 방법은 `docs/design/collector.md`에 있음.

```sh
go run . resync PullRequest --since 2026-12-20T09:00
```

- 수집기의 버그를 고쳐 배포한 뒤, 그 시각부터 온 이벤트가 가리키는 객체를 떠 있는 수집기가 다시 읽고 재대조함. 이벤트의 보관 30일보다 앞이면 저장된 객체 전부를 다시 읽음.
- `TEMPORAL_ADDRESS`와 `TEMPORAL_NAMESPACE`가 필요함. 실행하는 순서와 실패했을 때의 동작은 `docs/design/resync.md`에 있음.

```sh
go run ./cmd/collector botrun
```

- OTel Collector가 보내는 bot-record span을 OTLP/HTTP로 받아 trace마다 `BotRun` 하나를 씀. 재시도는 한 객체로 합침.
- 받을 주소는 `OTLP_LISTEN_ADDRESS`, 합치는 규칙과 응답은 `docs/design/collect-botrun.md`에 있음.

```sh
IDP_GROUP_FILE=<파일> go run ./cmd/collector idp
```

- 사람과 팀, 소속을 그룹 파일에 한 번 맞추고 끝남. 없어진 사람의 이름과 도구 ID를 지우고 `person:<id>`만 남김.
- 인원이 급격히 줄거나 응답이 비면 아무것도 쓰지 않고 종료 코드 1로 끝남.
- 파일 형식, 거부하는 기준, 종료 코드는 `docs/design/collector-idp.md`에 있음.

```sh
go run ./cmd/collector access
```

- 저장소마다 읽을 수 있는 사람의 목록을 GitHub과 한 번 맞추고, 비공개 저장소의 객체에 빠진 표지를 붙임. 인자 없이 띄운 `collector`가 30분마다 하는 일과 같음. 첫 설치와 급한 회수에 씀.
- 종료 코드: 모두 맞췄으면 0, 맞추지 못한 저장소가 있으면 1, 잘못된 인자는 2, 저장소의 목록이나 DB를 읽고 쓰지 못하면 3.
- 표지의 규칙과 실패했을 때의 동작은 `docs/design/markings.md`에 있음.

#### 보관 기간 정리

```sh
go run ./cmd/retention run      # 지금 한 번 정리하고 지운 것을 찍음
go run ./cmd/retention worker   # 매일 18:00 UTC의 Temporal 예약을 만들고 실행함
```

- DB 접속 정보는 `PG*` 환경 변수에서 읽음. 역할은 `ontology_derive`이고 운영에서는 `PGSSLMODE=verify-full`을 줌.
- Temporal 접속 정보는 Temporal CLI와 같은 `TEMPORAL_ADDRESS`, `TEMPORAL_NAMESPACE`, `TEMPORAL_TLS_*` 환경 변수에서 읽음.
- 종료 코드: 성공 0, 실패 1, 잘못된 인자 2.
- 지우는 기준과 보관 기간을 바꾸는 방법은 `docs/design/object-store.md` 「월 파티션과 보관 기간」에 있음.

#### 액션 유형 정의

- `ontology lint actions`는 지금 폴더의 `types/`, `links/`, `actions/`를 검사함. `-s`와 저널이 필요 없음.
  - 형식은 `schema/action_type.v1.json`, 규칙과 오류 코드는 `docs/design/tasks/on-action-schema.md`에 있음.
  - 통과하면 액션마다 `<id> <버전>` 한 줄을 찍음. 버전은 정의 파일 바이트의 SHA-256 앞 16자임.
  - `-handlers <파일>`은 `executor: guard` 액션의 핸들러를 이름이 한 줄에 하나인 목록과 대조함.
  - `-bots <폴더>`는 `proposers.bots`를 `<봇 id>/bot.yaml`의 `actions`와 대조함. 병합 키(`<<`)나 `!!merge` 태그를 붙인 키가 들었거나 YAML 문서가 둘 이상인 `bot.yaml`은 오류임.
  - 주지 않은 대조는 마지막 줄에 `대조하지 않음:`으로 적음.
- `actions/`에는 첫 액션 유형 다섯(`block_ip`, `post_review_comment`, `create_issue`, `promote_deploy`, `mute_alert`)과 각 되돌리기 액션 다섯, 뒤에 더한 `open_pr`이 있음.
  - CI의 마지막 단계가 `go run . lint actions`임. bot-guard의 핸들러와 봇 정의가 아직 일부만 있어 대조하지 않음.
  - `defs/actions_test.go`가 액션마다 버전 해시를 고정함. 정의 파일을 고치면 그 값도 함께 고침.
- 검증 규칙 함수의 Go 구현은 `rules/`, 판정 사례는 `testdata/rules/vectors.json`에 있음.
  - 지금 구현한 규칙은 `mute_of_alert` 하나임. 나머지와 이 함수를 부르는 제안 API는 이슈 #31에서 더함.

```sh
go run . lint actions -handlers <파일> -bots <폴더>
```

#### 마이그레이션 SQL 초안

- `types/`나 `links/`를 고친 PR은 아래 명령으로 만든 SQL을 함께 넣음.
  - 저장소 루트에서 실행하고, `HEAD`가 `origin/main`에서 갈라진 커밋의 정의와 지금 폴더를 비교함.
  - 열이나 표를 한 배포에서 지우는 차이, 이름 바꾸기, 형식 변경은 오류로 끝나고 파일을 만들지 않음.
  - 규칙은 `docs/design/migration-gen.md`에 있음.

```sh
go run ./cmd/migrate-gen -name add_repo_owner   # migrations/NNNN_add_repo_owner.sql
go run ./cmd/migrate-gen -check                 # 초안의 문장이 새 파일에 있는지 확인
go run ./cmd/grants-gen > sql/grants.sql        # 역할별 권한. 바뀌었으면 새 번호의 migrations/NNNN_grants.sql로 복사
```

- 이력 표와 권한의 규칙은 `docs/design/object-store.md`에 있음.

#### readme_test.go

- `readme_test.go`는 이 README의 코드 블록에서 `bin/ontology `나 `$ bin/ontology `로 시작하는 줄을 모두 뽑아 테스트의 고정 저널(두 프로젝트)로 실행함.
  - `<저널>`, `<프로젝트>/.factory/journal.db`, `~/projects`는 그 저널과 폴더로 바뀜.
  - `|`, `;`, `>` 뒤는 돌리지 않음.
  - 오류 없이 끝나는지만 보고 출력은 견주지 않음.
- 출력 예시는 실제 저널에서 다른 날에 찍은 것임.
- 예시 줄은 작은따옴표로만 감쌈.
  - 따옴표 밖의 `"`, `$`, `\`, 백틱은 테스트가 읽지 못해 실패함.

#### 이슈 양식

- 새 이슈의 양식은 `.github/ISSUE_TEMPLATE/agent-task.md`(구현 세션용 일감)에 있음.
  - 이슈만 보고 구현하는 세션에게 주는 일감의 소제목 구성임.

## 아직 없는 것

- 액션의 실행
  - `act`는 명령 줄을 찍기만 함.
  - 일감을 `ready`로 올리거나 실행을 다시 시키는 일은 software-factory의 명령과 일감 창구에서 사람이 함.
  - 확인을 받고 실행하기, 실행 기록, 매개변수를 받는 액션도 없음.
- 저널 밖의 객체: 검토 요청(PR), 점검, llm-wiki의 페이지
  - 검토 요청은 실행의 `url` 속성으로, 페이지는 문맥 페이지의 `page` 속성으로만 보임.
- 프로젝트를 건너는 링크
  - `-C`는 저널마다 같은 조회를 돌려 이어 보여 줄 뿐임.
- 프로젝트별 수와 합친 수를 한 번에 내기, 해 단위로 묶어 세기, `-wide`의 합계 칸, 전체 합이나 칸의 합에 대한 비율, 소수 자리 백분율.
- `-stat`의 평균, 백분위수, 표준편차, 숫자 속성 둘 이상을 한 번에 요약하기, 펼친 표의 요약.
- 파생 속성의 평균과 시각의 최소, 최대(일감의 첫 실행 시작), 두 번 건너는 집계.
- 스키마에 이름 붙이지 않은 두 시각의 차이를 조건에 쓰기, 지금과 시각의 차이(아직 기다리는 것의 나이), 초 아래 정밀도.
- 조건 묶음의 부정(`!@waiting`), 매개변수를 받는 묶음.
- 링크를 두 번 건너는 조건, 조건의 "또는", 값 여럿을 한 번에 빼는 표기, 소수와 견주기, key(`id`)의 크기 비교.
- 상대 시각의 날보다 작은 단위(`12h`)와 달의 시작에 맞춘 값.

- 객체를 늘리는 순서는 software-factory를 실제 레포에 붙여 쓰면서 무엇을 자주 묻는지 보고 정함.

## 확인한 것 (2026-12-09)

- `gofmt`, `go vet`, `golangci-lint` 0건, `go test ./...` 통과.
  - 테스트는 한국 시간대, `TZ=UTC`, `TZ=America/Los_Angeles`에서 실행함.
- `count`와 `-json`은 software-factory의 표 정의대로 만든 저널 두 개에 `-d`와 `-C`로 돌려 봄.
  - software-factory를 실제로 돌려 얻은 저널로는 아직 해 보지 않음.
- 시각 조건은 software-factory로 프로젝트 둘(하나는 올라감, 하나는 시도를 다 씀)을 돌려 만든 저널에 `-d`와 `-C`로 돌려 봄.
  - 날짜만, 분까지, 시간대까지 적은 값과 표에 찍힌 시각 그대로를 견줌.
  - 읽을 수 없는 값, 시각이 아닌 속성, 따옴표 없이 쓴 조건은 오류로 끝남.
  - 한국 시간대인 기계 한 대에서만 실행함.
- 상대 시각(`7d`)은 software-factory(그쪽 PR #18의 `stats-since` 브랜치)로 프로젝트 셋을 돌린 뒤 두 실행의 시각을 저널에서 10일 전과 5일 전으로 고친 저널에 돌려 봄.
  - `'started_at>=7d'`의 결과별 수가 같은 때 돌린 `factory stats -since 7d`와 같음.
  - `3d`로 줄이면 5일 전 실행이 빠짐.
  - `0d`, `7`, `7h`, `week`는 오류로 끝남.
- `-sum`은 위의 프로젝트 셋 저널에 돌려 봄.
  - 프로젝트별로 published 2, escalated 1, published 1이던 것이 published 3, escalated 1로 나옴.
  - 시각 조건과 `-json`을 함께 줘도 같은 식으로 합쳐짐.
  - `-d`와 `list`에 주면 오류로 끝남.
- 숫자 조건은 같은 저널에 돌려 봄.
  - `'attempts>=2'`는 두 번 시도하고 멈춘 실행 하나, `'attempts<=1'`은 한 번에 올라간 셋을 고름.
  - `abc`, `1.5`, `3d`와 `'bug>=1'`은 오류로 끝남.
  - `attempts`를 글자 열로 바꾼 저널에서는 `check`가 그 열을 알리고 종료 코드 1로 끝남.
- 시각 속성의 열 선언 확인은 software-factory(`claude-subscription` 브랜치)로 프로젝트 셋을 돌린 저널에 돌려 봄.
  - 셋 모두 `check`를 통과함.
  - 한 저널을 복사해 `steps.started_at`을 글자 열로 바꾼 파일에서는 `check`가 단계 객체의 `started_at`을 알리고 종료 코드 1로 끝남.
  - 고치기 전에는 같은 파일이 `check`를 통과했고 `'started_at>=2030-01-01'`이 모든 단계를 골랐음.
- 날과 주로 묶어 세기는 software-factory(`claude-subscription` 브랜치)로 프로젝트 셋에서 실행 아홉을 돌린 뒤 여섯의 시각을 저널에서 2일 전부터 23일 전까지로 옮긴 저널에 돌려 봄.
  - `-sum count run started_at:week,outcome 'started_at>=28d'`가 위 「날, 주, 달로 묶어 세기」의 표를 냄.
  - 주별 수를 더하면 published 7, escalated 2로 같은 때 돌린 `factory stats -since 28d`의 프로젝트별 수를 더한 것과 같음.
  - `-C`만 주면 프로젝트마다 자기 값으로 다섯 주를 채움.
  - `started_at:day`, 숫자 조건, `-json`과 함께 돌려도 같은 식임.
  - `outcome:week`, `started_at:month`, 묶는 열 둘은 오류로 끝남.
  - 한국 시간대인 기계 한 대에서만 실행함.
- 주의 수(`4w`)는 software-factory(`claude-subscription` 브랜치)로 프로젝트 셋에서 실행 열을 돌린 뒤 일곱의 시각을 저널에서 2일 전부터 45일 전까지로 옮긴 저널에 2026-12-10 목요일에 돌려 봄.
  - `-sum count run started_at:week 'started_at>=4w'`가 11월 9일 주부터 다섯 줄(1, 1, 1, 2, 4)을 냄.
  - 합 9는 같은 때 돌린 `factory stats -since 2026-11-09`의 프로젝트별 수를 더한 것과 같음.
  - 같은 때의 `28d`는 11월 10일 화요일의 실행이 빠져 첫 줄이 0이었음.
  - `'started_at>=1w' 'started_at<0w'`는 지난주의 실행 둘을 고름.
  - `1.5w`, `-1w`는 오류로 끝남.
  - 그 빌드의 `stats -since`는 `4w`를 아직 읽지 못해 같은 표기로는 견주지 못함.
- 달로 묶어 세기는 위의 주의 수와 같은 저널에 돌려 봄.
  - `-sum count run started_at:month,outcome`이 10월(published 1), 11월(escalated 1, published 2), 12월(escalated 1, published 5)을 냄.
  - 11월과 12월의 합 9는 같은 때 돌린 `factory stats -since 2026-11-01`의 프로젝트별 수를 더한 것과 같음.
  - 찍힌 `2026-11-01`을 조건에 쓴 `list run 'started_at>=2026-11-01' 'started_at<2026-12-01'`은 11월의 실행 셋을 고름.
  - 실행이 없는 9월은 0으로 나옴.
  - `started_at:year`는 오류로 끝남.
- 펼친 표(`-wide`)도 같은 저널에 돌려 봄.
  - `-sum -wide count run started_at:week,outcome 'started_at>=4w'`가 위 「값을 칸으로 펼친 표」의 다섯 줄을 냄.
  - 칸마다 수가 `-wide`를 뺀 명령의 줄과 같음.
  - `-C`만 주면 프로젝트 셋이 저마다 다섯 줄을 같은 두 칸으로 냄.
  - 묶지 않은 `outcome,attempts`와 열 셋(`started_at:month,name,ok`)도 펼쳐짐.
  - 열 하나, `-json`, `list`에 주면 오류로 끝남.
- `settled_at`은 software-factory의 요약 알림(그쪽 PR #21)이 들어간 빌드로 확인함.
  - 그 전 빌드가 만든 저널에서는 `check`가 열이 없다는 오류로 끝남.
  - 새 빌드로 저널을 한 번 연 뒤에는 통과함.
  - 결말이 나지 않은 실행은 빈 칸이고 `'settled_at>=7d'`에 잡히지 않음.
  - 병합 결말과 시각은 저널에 직접 적어 넣고 조회함(실제로 병합된 GitHub PR의 저널은 아님).
- `reminded_at`은 software-factory의 검토 대기 알림(그쪽 PR #13)이 들어간 빌드로 `poll`을 돌려 확인함.
  - 그 전 빌드가 만든 저널에서는 `check`와 실행 조회가 열이 없다는 오류로 끝남.
  - 새 빌드로 `poll`을 한 번 돌린 뒤에는 통과함.
  - 알리기 전에는 빈 칸, 알린 뒤에는 그 시각이 찍힘.
- software-factory로 일감 두 개(하나는 올라감, 하나는 시도를 다 씀)를 돌려 만든 저널에 `check`, `list`, `show`를 실행함.
  - 일감에서 실행으로, 실행에서 단계로 링크가 양쪽으로 따라가짐.
  - 없는 객체와 모르는 종류는 오류로 끝남.
- 비용, 턴 수, 사람 손 병합은 software-factory의 그쪽 PR #62, #64가 쌓인 빌드(PR #67의 head `e40431e`)로 확인함.
  - 프로젝트 셋을 `poll`한 저널에서 `check`가 셋 모두 통과함.
  - `origin/memory-cap`과 `origin/claude-subscription` 빌드가 만든 저널에서는 `check`가 실행과 단계의 `no such column: cost_micros`로 종료 코드 1로 끝남.
  - 그 옛 저널을 새 빌드의 `stats`로 한 번 연 뒤에는 통과함.
  - `pushed_sha`는 팩토리가 적음.
  - 결말, `merged_head`, 비용, 턴 수는 저널에 직접 적어 넣고 조회함(로컬 검토 요청이라 병합과 에이전트 비용이 없음).
  - `'merged_head>same'`과 `-stat merged_head`는 오류로 끝남.
- 문맥 페이지는 software-factory PR #72의 커밋 `efa734c`로 빌드한 팩토리로 확인함.
  - 규범 셋(하나는 상한 `max_bytes: 2000`을 넘음)을 둔 문맥 폴더로 일감 셋을 돌린 저널에서 `check`가 통과함.
  - 실행 하나의 시각을 100일 전으로 옮긴 뒤 `count context page`와 `count context page dropped=0 'started_at>=90d'`가 위 「문맥 페이지」의 표를 냄.
  - 상한 때문에 빠진 페이지는 `dropped`가 1이었음.
- 「한 주에 한 번 보는 것」의 여덟 명령은 software-factory(`claude-subscription` 브랜치)로 프로젝트 셋에서 실행 열을 돌리고 넷에 결말을 적은 저널에 2026-12-10 목요일에 그대로 돌려 봄(`~/projects` 대신 그 폴더).
  - 여덟 모두 종료 코드 0이었음.
  - 병합률은 결말이 난 셋이 든 주마다 한 줄이었음.
  - 기다린 시간은 5시간과 72시간이었음.
  - 지금 기다리는 검토 요청은 넷, 3일 넘게 기다린 것은 하나였음.
  - 한국 시간대인 기계 한 대에서만 실행함.
