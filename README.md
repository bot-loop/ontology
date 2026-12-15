# ontology

software-factory가 남긴 저널을 객체와 링크로 읽는 도구다. 읽기만 한다.

| 온톨로지의 말 | 여기서 뜻하는 것 | 지금 상태 |
|---|---|---|
| 객체 | 저널 표의 행을 key로 묶은 것: 일감(task), 실행(run), 단계(step), 점검(check), 문맥 페이지(context) | 있음 |
| 링크 | 한 객체의 열 값이 다른 객체의 key인 것: 실행 → 일감, 단계 → 실행, 문맥 페이지 → 실행, 점검 → 그 점검으로 만든 일감 | 있음 |
| 액션 | 조건에 맞는 객체마다 낼 정해진 명령 | 제안만(`act`). 실행은 사람이 한다 |

무엇이 객체이고 링크인지는 코드가 아니라 `schema.yaml`에 적는다.

## 쓰기

```sh
go build -o bin/ontology .
bin/ontology types                                   # 객체 종류, 속성 설명, 링크
bin/ontology -json version                           # -json 출력 모양의 판 번호(json_contract)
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
bin/ontology -d <저널> show run 2                    # 실행 하나, 그 일감, 그 단계들, 그 문맥 페이지들
bin/ontology -d <저널> count context page            # 페이지별로 구현 지시의 문맥에 들어갔거나 상한 때문에 빠진 수
bin/ontology -C ~/projects -sum count context page dropped=0 'started_at>=90d'  # 지난 90일에 문맥에 들어간 페이지별 실행 수
```

`count <종류> <열>[,<열> ...] [조건 ...]`은 조건에 맞는 객체를 열의 값별로 센다. 많은 값부터, 수가 같으면 값의 순서로 나온다. 열을 쉼표로 이어 둘 이상 주면 값의 짝마다 센다.

```
$ bin/ontology -C ~/projects count step name ok=0
project	name	count
api-server	verify	4
api-server	agent	1
web-app	agent	1
```

세는 것은 표의 행이 아니라 객체라서, 수의 합은 같은 조건의 `list`가 보여 주는 줄 수와 같다. 열과 조건에는 그 종류의 key와 속성만 쓸 수 있다. `-C`에서는 프로젝트마다 따로 센다.

`-C`에 `-sum`을 더하면 프로젝트별 수를 값별로 더한 것만 낸다. `project` 칸이 없어 `-d`의 `count`와 모양이 같고, 더한 수로 다시 많은 값부터 늘어놓는다.

```
$ bin/ontology -C ~/projects -sum count step name ok=0
name	count
verify	4
agent	2
```

- 값이 같은 글자면 한 줄로 합친다. `outcome`이나 단계 이름처럼 모든 프로젝트에서 뜻이 같은 열에 쓴다. `task_id`는 프로젝트마다 다른 일감이 같은 ID를 쓸 수 있어서 합친 수에 뜻이 없다.
- 저널 하나라도 읽지 못하면 오류로 끝나고 합친 수는 내지 않는다.
- `-sum`은 `-C`의 `count`에만 쓴다. `-d`나 다른 명령에 주면 오류로 끝난다.

### 날, 주, 달로 묶어 세기

`count`의 열 자리에 시각 속성을 `started_at:day`, `started_at:week`, `started_at:month`로 적으면 그 속성의 날, 주, 달마다 센다. 다른 열과 쉼표로 이으면 주마다 결과별 수가 나온다.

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

- 주는 월요일에 시작하고 그 월요일의 날짜로 찍는다. 날은 그 날짜, 달은 그 달 1일의 날짜(`2026-11-01`)다. 찍힌 값은 조건에 그대로 쓸 수 있다. `'started_at>=2026-11-30' 'started_at<2026-12-07'`이 `2026-11-30` 주의 실행이고 `'started_at>=2026-11-01' 'started_at<2026-12-01'`이 11월의 실행이다.
- 날짜는 이 도구를 돌리는 기계의 시간대로 가른다. 표에 찍히는 시각, 시간대를 적지 않은 조건과 같은 기준이다.
- 줄은 명령에 쓴 열의 순서대로 값의 순서로 나온다. 묶은 열을 앞에 쓰면 날짜 순서이고, `outcome,started_at:week`로 쓰면 결과마다 주가 이어진다. 묶지 않은 `count`만 많은 값부터다.
- 객체가 없는 날, 주, 달도 수 0으로 나온다. 구간은 묶은 속성에 건 시각 조건이 정한다. 시작을 정한 조건(`>=`, `>`)이 없으면 객체가 있는 첫 묶음부터, 끝을 정한 조건(`<=`, `<`)이 없으면 지금이 든 묶음까지다.
- 다른 열과 함께 적으면 0인 줄은 결과에 나온 그 열의 값마다 채운다. 위에서 `escalated`가 한 번도 없었다면 `escalated` 줄은 나오지 않는다.
- `-C`는 프로젝트마다 따로 채우고 `-sum`은 합친 뒤에 채운다.
- 조건이 주의 가운데를 자르면 그 주는 잘린 만큼만 센다. 위의 `28d`는 11월 11일 수요일 이 시각부터라서 `2026-11-09` 줄은 수요일부터의 수다. 온 주를 보려면 `'started_at>=4w'`로 적는다. 11월 9일 월요일 0시부터라서 같은 다섯 줄이 모두 온 주(마지막은 이번 주의 지금까지)다.
- 시각이 빈 객체(끝나지 않은 실행의 `ended_at`)는 빈 칸 한 줄로 세고 어느 묶음에도 넣지 않는다. 수의 합은 묶어 세어도 같은 조건의 `list` 줄 수와 같다.
- 묶는 열은 하나만 적는다. 단위는 `day`, `week`, `month`뿐이고 시각 속성이 아닌 열에 적으면 오류로 끝난다.

### 값을 칸으로 펼친 표

열을 둘 이상 준 `count`에 `-wide`를 주면 마지막 열의 값을 칸으로 펼치고 나머지 열의 값마다 한 줄을 낸다. 주마다 결과별 수가 주마다 한 줄이 된다.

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

- 수는 `-wide`를 뺀 같은 명령과 같다. 세는 규칙과 0을 채우는 구간은 그대로이고 찍는 모양만 다르다.
- 펼치는 것은 마지막에 쓴 열이다. `outcome,started_at:week`로 쓰면 결과마다 한 줄에 주별 칸이 된다.
- 칸은 결과에 나온 값이고 값의 순서로 놓인다. 짝이 없는 칸은 0이다. 값이 빈 글자(결과가 아직 없는 실행의 `outcome`)면 머리줄의 그 칸도 비어 있다.
- 줄은 나머지 열의 값의 순서다. 묶지 않은 열에서도 많은 값부터가 되지 않는다.
- `-C`는 프로젝트마다 줄을 내고 칸은 모든 프로젝트에 나온 값이다. 칸을 정하려면 저널을 모두 읽어야 해서 머리줄도 그 뒤에 찍는다. 저널 하나라도 읽지 못하면 표준 출력에 아무것도 쓰지 않는다.
- 열 하나인 `count`, 다른 명령, `-json`에 주면 오류로 끝난다. 다른 도구는 `-json`의 `values`를 받아 쓴다.

### 줄의 합에 대한 비율

`-wide` 대신 `-share`를 주면 같은 줄마다 나머지 열 뒤에 그 줄의 합(`total`)을, 그 뒤에 마지막 열의 값마다 합에 대한 백분율을 낸다. 아래는 주마다 첫 시도 검증 가운데 실패(`0`)와 통과(`1`)의 비율이다.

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

- 분모는 조건이 정한다. 위는 `name=verify attempt=1`이라 첫 시도의 검증 단계다. 병합률은 `count run started_at:week,settled outcome=published 'settled!='`로, 결말이 난 검토 요청 가운데 `merged`의 비율이다. `'settled!='`를 빼면 결말이 나지 않은 것도 분모에 들고 빈 칸 하나가 더 생긴다.
- `total`을 함께 읽는다. 한 주에 몇 건뿐이면 1건 가운데 1건도 100%다.
- `total`은 나머지 열 바로 뒤, 값의 칸보다 앞에 온다. 값이 `total`이라는 글자여도 자리로 구별된다.
- 백분율은 정수로 반올림하고 `%`를 붙인다. 그래서 한 줄의 백분율을 더하면 100이 아닐 수 있다(`50%`, `13%`, `38%`).
- 합이 0인 줄은 `total`이 0이고 백분율 칸은 빈 칸이다. 줄은 빠지지 않아서 객체가 없던 주도 남는다.
- 줄과 칸의 순서, `-C`에서 칸을 모든 프로젝트의 값으로 맞추는 것, 저널을 다 읽은 뒤에 찍는 것은 `-wide`와 같다. `-C -sum`은 합친 수의 비율이다.
- 열 하나인 `count`, 다른 명령, `-json`, `-wide`와 함께 주면 오류로 끝나고 표준 출력에 아무것도 쓰지 않는다. 다른 도구는 `-json`의 `values`와 `count`로 계산한다.

### 묶음마다 숫자 속성 요약

`count`에 `-stat <숫자 속성>`을 주면 줄마다 `count` 뒤에 그 줄의 객체들이 가진 값의 최소(`min`), 중앙값(`median`), 최대(`max`), 합(`total`)을 낸다.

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

- 받는 속성은 스키마의 `numbers`에 든 것이다. 지금은 실행의 `attempts`, `cost_micros`와 단계의 `attempt`, `cost_micros`, `turns`이고 다른 이름은 오류로 끝난다.
- 값이 짝수 개면 중앙값은 가운데 둘의 평균이다. 넷 모두 소수 첫째 자리까지 반올림하고 끝의 `.0`은 뗀다(`2`, `1.5`). 평균은 `total`을 `count`로 나눠 얻는다.
- `count`는 전과 같이 객체의 수다. 값이 빈 객체는 네 칸의 계산에서만 빠진다. 객체가 없는 묶음은 `count`가 0이고 네 칸은 빈 칸이다.
- `-C -sum`은 모든 프로젝트의 값을 모은 뒤에 요약한다. 프로젝트별 중앙값의 중앙값과 다르다.
- `-json`은 원소마다 `count` 뒤에 `min`, `median`, `max`, `total`을 수로 붙인다. 값이 없는 묶음은 네 키가 `null`이다.
- `count`가 아닌 명령, `-wide`, `-share`와 함께 주면 오류로 끝난다.

`-stat`에 `<시각 속성>-<시각 속성>:<단위>`를 적으면 앞 시각에서 뒤 시각을 뺀 길이를 그 단위로 요약한다. 아래는 결말이 난 검토 요청이 올린 때(`ended_at`)부터 결말을 확인한 때(`settled_at`)까지 기다린 시간이다.

```
$ bin/ontology -C ~/projects -sum -stat settled_at-ended_at:h count run settled outcome=published
settled	count	min	median	max	total
	4				
merged	3	5	48	72	125
closed	1	24	24	24	24
```

(2026-12-10 목요일에 돌린 것)

- 단위는 `s`(초), `m`(분), `h`(시간), `d`(24시간) 가운데 하나를 꼭 적는다. 리뷰 대기는 시간에서 날, 실행 시간(`ended_at-started_at:s`)은 초에서 분이라 기본 단위를 두지 않는다.
- `d`는 24시간이다. 서머타임이 바뀐 날을 껴도 흐른 시간으로 센다.
- 어느 한쪽 시각이 빈 객체(결말이 나지 않은 실행의 `settled_at`, 끝나지 않은 실행의 `ended_at`)는 `count`에만 들고 네 칸의 계산에서 빠진다. 위의 첫 줄이 결말이 빈 넷이다.
- 시각은 표에 찍히는 초 단위로 뺀다. 앞 시각이 더 이르면 음수가 그대로 나온다.
- `settled_at`은 software-factory의 `poll`이 결말을 확인한 때라서 실제로 병합된 때보다 `poll` 주기만큼 늦을 수 있다.
- 단위가 없거나 모르는 단위, 시각 속성이 아닌 이름은 오류로 끝난다.

### 조건에도 맞는 비율

`count`에 `-ratio <조건>`을 주면 줄마다 `count` 뒤에 그 조건에도 맞는 객체의 수(`match`)와 `count`에 대한 백분율(`ratio`)을 낸다. 분모는 명령의 조건, 분자는 거기에 `-ratio`의 조건을 더한 것이다. 아래는 주마다 병합된 검토 요청 가운데 결말 확인까지 24시간 안에 끝난 비율이다.

```
$ bin/ontology -C ~/projects -sum -ratio 'review_h<=24' count run settled_at:week settled=merged 'settled_at>=4w'
settled_at:week	count	match	ratio
2026-11-16	1	1	100%
2026-11-23	2	1	50%
2026-11-30	1	1	100%
2026-12-07	2	1	50%
2026-12-14	0	0	
```

(2026-12-14 월요일에 돌린 것. 결말과 시각은 저널에 직접 적어 넣은 값이다)

- `-share`는 한 열의 값마다 비율을 낸다. `-ratio`는 열의 값과 상관없는 조건 하나의 비율이라 분자를 `'review_h<=24'`, `'reverted_at!='`, `'step.ok=0'`처럼 고른다.
- 조건은 하나다. 둘 이상을 함께 걸려면 `schema.yaml`의 조건 묶음(`-ratio @stale`)을 쓴다. 링크 조건, 파생 속성, 계산 속성도 된다.
- `-ratio`의 시각 조건은 0을 채울 구간을 바꾸지 않는다. 구간은 명령의 조건이 정한다.
- 백분율은 `-share`처럼 정수로 반올림하고 `%`를 붙인다. `count`가 0인 줄은 `match`가 0이고 `ratio`는 빈 칸이다.
- 빈 조건(`-ratio ''`, 셸 변수가 빈 채로 넘어간 경우)은 오류로 끝나고 종료 코드는 1이다.
- `-C -sum`은 프로젝트마다 센 `count`와 `match`를 더한 뒤 비율을 낸다.
- `count`가 아닌 명령, `-json`, `-wide`, `-share`, `-stat`과 함께 주면 오류로 끝난다. 다른 도구는 `-json`의 `count`와 조건을 더한 `-json`의 `count`로 나눈다.

### 앞 묶음 대비 변화

날, 주, 달로 묶은 `count`에 `-delta`를 주면 줄마다 `count` 뒤에 앞 묶음의 `count`를 뺀 값(`delta`)을 낸다.

```
$ bin/ontology -C ~/projects -sum -delta count run started_at:week 'started_at>=4w'
started_at:week	count	delta
2026-11-16	1	
2026-11-23	2	1
2026-11-30	3	1
2026-12-07	4	1
2026-12-14	0	-4
```

(2026-12-14 월요일에 돌린 것. 마지막 줄은 이번 주의 지금까지다)

- 앞 묶음은 묶은 열 밖의 값이 같고 묶음이 하나 앞인 줄이다. `started_at:week,outcome`이면 결과마다 따로 뺀다. 표에서 바로 앞 줄과 다를 수 있다.
- 값은 부호 있는 정수다(`2`, `-1`, `0`). 0을 채운 묶음도 0과의 차이를 낸다.
- 구간의 첫 묶음은 빈 칸이다. 조건이 그 앞을 잘라 내어 앞 묶음의 수를 모른다. 묶은 시각이 빈 줄도 빈 칸이다.
- 이번 주처럼 아직 끝나지 않은 묶음은 지금까지의 수라서 음수로 나오기 쉽다. 온 주끼리 보려면 `'started_at<0w'`를 더한다.
- `-C`는 프로젝트마다, `-C -sum`은 합친 수로 뺀다.
- 묶은 열이 없는 `count`, 다른 명령, `-json`, `-wide`, `-share`, `-stat`, `-ratio`와 함께 주면 오류로 끝난다.

### 조건

`list`와 `count`의 조건은 `속성=값`, `속성!=값`이거나, 시각 속성(스키마의 `times`)과 숫자 속성(스키마의 `numbers`)을 `>=`, `<=`, `>`, `<`로 견주는 `started_at>=2026-12-01`, `attempts>=2`다. 여러 개를 주면 모두 맞는 객체만 남는다.

`속성!=값`은 `속성=값`이 고르지 않는 객체를 모두 고른다. 같은 조건의 `=`와 `!=`를 합치면 그 종류의 객체 전부이고, 값이 NULL인 객체(끝나지 않은 실행의 `ended_at`)도 `!=` 쪽에 든다. 값은 `=`와 같이 저널에 적힌 값과 글자로 견주고, 값을 비운 `'outcome!='`는 결과가 있는 실행이다. `!=`는 셸이 바꾸지 않지만 다른 비교 조건과 맞춰 따옴표로 감싼다.

```sh
bin/ontology -d <저널> list run 'outcome!=escalated'                  # 사람에게 넘어가지 않은 실행
bin/ontology -d <저널> count run settled outcome=published 'settled!='  # 결말이 난 검토 요청만 결말별로
```

셸은 `>`와 `<`를 리다이렉션으로 읽는다. 따옴표 없이 `started_at>=2026-12-01`이라고 쓰면 조건은 `started_at`만 넘어가 오류로 끝나고, 표의 머리줄만 든 `=2026-12-01`이라는 파일이 생긴다. 견주는 조건은 `'started_at>=2026-12-01'`처럼 따옴표로 감싼다.

시각 속성과 견줄 값은 날짜와 시각 네 가지 모양, 날수, 또는 주의 수로 적는다.

| 값 | 가리키는 구간 |
|---|---|
| `2026-12-01` | 그날 하루 |
| `2026-12-01T09:00` | 그 1분 |
| `2026-12-01T09:00:00` | 그 1초 |
| `2026-12-01T09:00:00+09:00` | 그 1초 (시간대를 적은 것. 표에 찍히는 모양) |
| `7d` | 지금부터 7일 전의 그 순간 |
| `4w` | 지금부터 28일 전이 든 주의 월요일 0시. `0w`는 이번 주 월요일 0시 |

- 시간대를 적지 않은 값은 이 도구를 돌리는 기계의 시간대로 읽는다. 표에 찍히는 시각도 같은 시간대다.
- 값은 구간을 통째로 가리킨다. `<=2026-12-07`은 7일의 끝까지, `>2026-12-07`은 8일 0시부터다. 그래서 `'started_at>=2026-12-01' 'started_at<=2026-12-07'`은 1일부터 7일까지 이레다.
- 표에 찍힌 시각을 그대로 `>=`와 `<=`에 쓰면 그 객체가 잡힌다. 저널의 시각은 밀리초이고 표는 초까지 찍는다.
- 끝나지 않은 실행의 `ended_at`처럼 빈 시각은 어느 쪽으로 견줘도 맞지 않는다. 저널이 0으로 적는 없는 시각(알린 적 없는 실행의 `reminded_at`)도 같고, 표에도 빈 칸으로 찍힌다.
- 표에 빈 칸으로 찍힌 시각은 값 없이 쓴 `속성=`로 고른다. 저널의 값이 NULL이든 0이든 함께 잡힌다. `'속성!='`는 시각이 있는 객체다. 표에 찍힌 값을 그대로 조건에 쓰면 그 객체가 잡힌다는 규칙이 빈 칸에도 맞는다. `list run outcome=published settled_at=`는 올렸고 결말이 나지 않은 실행, `list run ended_at=`는 끝나지 않은 실행이다.
- 날수는 1 이상의 수에 `d`를 붙인다. `'started_at>=7d'`는 지난 7일에 시작한 것, `'ended_at<3d'`는 끝난 지 3일이 넘은 것이다. software-factory의 `stats -since 7d`와 같은 표기이고 같은 때를 가리킨다.
- 날수는 달력의 날로 센다. 오늘 15시 30분에 돌리면 `7d`는 7일 전 15시 30분이고, 그날 0시부터 보려면 날짜를 적는다. "지금"은 명령을 시작한 때 하나라서 `-C`의 모든 프로젝트가 같은 때부터 센다.
- 주의 수는 0 이상의 수에 `w`를 붙인다. 주는 월요일에 시작하고 0시는 이 기계의 시간대다. `'started_at>=4w'`는 온 주 넷과 이번 주의 지금까지, `'started_at>=1w' 'started_at<0w'`는 지난주 하나다. 수요일에 돌리든 일요일에 돌리든 같은 월요일을 가리킨다.
- 주의 수도 날수처럼 한 순간이다. `>=4w`는 그 월요일 0시부터, `<0w`는 이번 주 월요일 0시 앞까지다.
- 위 모양이 아닌 값은 오류로 끝난다. 시간(`7h`) 단위는 받지 않는다.
- 값을 적은 `=`와 `!=`는 시각 속성에서도 저널에 적힌 값(밀리초 수)과 글자로 견준다. 날짜로 고르려면 `>=`와 `<=`를 함께 쓴다.

숫자 속성과 견줄 값은 `3` 같은 정수다. 지금 스키마의 숫자 속성은 실행의 `attempts`와 단계의 `attempt`다. 정수가 아닌 값(`abc`, `1.5`, `3d`)은 오류로 끝난다.

`task_id`나 `bug`처럼 스키마가 시각으로도 숫자로도 적지 않은 속성을 견주면 오류로 끝난다. 글자로 견주면 `T-10`이 `T-2`보다 앞서서 틀린 답이 오류 없이 나온다.

조건의 속성 이름은 그 종류의 key와 속성만 받고, 값은 SQL 문장에 넣지 않고 따로 묶어 보낸다.

#### 조건 묶음

`schema.yaml`의 `segments`에 조건 목록을 이름 붙여 두면 조건 자리에 `@이름`으로 쓴다. 다른 조건과 함께 주면 모두 맞는 것만 남는다.

| 객체 | 묶음 | 조건 |
|---|---|---|
| run | `@waiting` | `outcome=published settled_at=` (올렸고 결말이 나지 않은 검토 요청) |
| run | `@stale` | `outcome=published settled_at= 'ended_at<3d'` (그 가운데 올린 지 3일이 넘은 것) |

```sh
bin/ontology -C ~/projects list run @waiting                  # list run outcome=published settled_at=과 같다
bin/ontology -C ~/projects -sum count run bug @stale          # 3일 넘게 기다리는 것 가운데 결함 일감 수
```

- 묶음은 종류마다 둔다. `list step @waiting`처럼 그 종류에 없는 이름은 오류로 끝나고 그 종류의 묶음 이름을 알려 준다.
- 묶음 안의 조건은 링크 조건, 파생 속성, 계산 속성을 그대로 쓴다. 다른 묶음(`@`)은 쓰지 않는다. 링크 조건 안쪽(`run.@waiting`)에서도 쓰지 않는다.
- 이름은 소문자, 숫자, `_`다. 속성과 이름이 같아도 `@`로 구별된다. 틀린 조건은 스키마를 읽을 때 오류로 끝난다.
- `types`가 객체 줄 아래에 `  @waiting: outcome=published settled_at=`처럼 낸다.

#### 파생 속성

`schema.yaml`의 `derived`에 적은 파생 속성은 그 객체를 가리키는 객체들의 수, 합, 최소, 최대다. 저널에는 없고 질의할 때 계산한다. 정수라서 숫자 속성처럼 조건(`=`, `!=`, 크기 비교), `count`의 열, `-stat`에 쓴다.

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

- `list`, `show`, `-json`에는 나오지 않는다. 실행마다의 값은 `count run id,<파생 속성>`으로 본다.
- 질의할 때 계산하는 것은 조건, `count`의 열, `-stat`에 쓴 파생 속성뿐이다. 파생 속성이 읽는 표(`steps`)가 없는 저널에서도 그 파생 속성을 쓰지 않는 `list`와 `count`는 된다.
- `count`는 이어진 객체가 없으면 0이다. `sum`도 0이고 `min`, `max`는 빈 값이다. 빈 값은 시각 속성처럼 값 없이 쓴 `verify_tries=`로 고르고 `'verify_tries!='`는 값이 있는 것이다.
- `types`가 링크 줄 뒤에 `run.failed_steps = count(step) where ok=0`처럼 정의를 낸다. `check`는 파생 속성의 질의도 저널에 돌려 본다.

```yaml
objects:
  run:
    derived:
      - {name: failed_steps, of: step, agg: count, where: [ok=0]}                    # of: 이 객체를 가리키는 종류
      - {name: verify_tries, of: step, agg: max, property: attempt, where: [name=verify]}  # agg: count, sum, min, max
```

- `of`는 이 객체를 가리키는 링크의 출발 종류다. 이 객체가 가리키는 쪽(`run`의 `task`)은 하나뿐이라 받지 않는다. 그쪽 값은 링크 조건으로 고른다.
- `property`는 `sum`, `min`, `max`에만 적고 `of` 종류의 숫자 속성이어야 한다. `where`는 `of` 종류의 조건이다.
- 모으는 단위는 `of` 종류의 객체다. key 하나에 행이 여럿인 종류면 `list`와 같이 속성마다 가장 큰 값을 그 객체의 값으로 보고 `where`와 `property`를 그 값에 건다.
- 이름은 그 객체의 key, 속성, 다른 파생 속성과 겹치지 않는다. `where`와 `property`는 다른 파생 속성과 링크 조건을 쓰지 않는다. 틀리면 스키마를 읽을 때 오류로 끝난다.

#### 계산 속성

`schema.yaml`의 `durations`에 적은 계산 속성은 같은 객체의 두 시각의 차이다. 값은 `-stat`의 `<시각>-<시각>:<단위>`와 같은 표기다.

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

- 조건은 `>=`, `<=`, `>`, `<`로만 견준다. 값은 정수나 소수(`'review_h>1.5'`)다. `=`, `!=`는 오류로 끝난다.
- 차이는 `-stat`처럼 표에 찍히는 초 단위로 뺀다. 그래서 조건으로 고른 객체와 `-stat`의 요약이 같은 수를 본다.
- 어느 한쪽 시각이 빈 객체(결말이 나지 않은 실행의 `review_h`)는 어느 비교에도 맞지 않는다.
- `count`의 열, `list`, `show`, `-json`에는 쓰지 않는다. `types`가 링크 줄 뒤에 `run.review_h = settled_at-ended_at:h`처럼 정의를 낸다.
- 이름은 key, 속성, 파생 속성과 겹치지 않고 식의 두 이름은 `times`에 든 속성이어야 한다. 틀리면 스키마를 읽을 때 오류로 끝난다.

#### 링크로 이어진 객체의 조건

속성 이름 앞에 링크로 이어진 종류의 이름과 `.`을 붙이면 그 종류의 객체에 조건을 건다. 조건에 맞는 이어진 객체가 하나라도 있는 객체를 고른다.

```sh
bin/ontology -d <저널> list task 'run.outcome=escalated'           # 사람에게 넘어간 실행이 있는 일감
bin/ontology -d <저널> list run 'step.name=verify' 'step.ok=0'     # 검증 단계가 실패한 실행
bin/ontology -d <저널> list step 'run.settled=merged'              # 병합된 실행의 단계
bin/ontology -d <저널> count context page 'run.settled=merged'     # 병합된 실행의 문맥에 넣은 페이지
```

- 점 앞은 링크 이름이 아닌 종류 이름이다. 링크는 어느 방향이어도 된다. `run`에서 `task.`은 실행이 가리키는 일감이고, `task`에서 `run.`은 그 일감을 가리키는 실행이다.
- 같은 종류에 건 조건은 이어진 객체 하나가 모두 맞아야 한다. `'step.name=verify' 'step.ok=0'`은 실패한 검증 단계가 있는 실행이다. 검증 단계가 있고 다른 단계가 실패한 실행은 들지 않는다.
- 조건의 규칙(`!=`, 빈 시각, 시각과 숫자의 크기 비교, `7d`, `4w`)은 이어진 종류의 속성에 그대로 쓴다. 시각 조건은 `count`가 0을 채울 구간을 정하지 않는다.
- 링크는 한 번만 건넌다(`'run.step.ok=0'`은 오류). 링크로 이어지지 않은 종류, 모르는 종류, 그 종류에 없는 속성도 오류로 끝난다.
- `count`의 열 자리와 `-stat`에는 쓰지 않는다. 이어진 객체가 하나도 없는 것은 파생 속성(`'runs=0'`)으로 고른다.

### 결과가 있으면 종료 코드 3

`-fail`을 주면 `list`와 `count`가 결과를 다 찍은 뒤 객체가 하나라도 있으면 종료 코드 3으로 끝난다. 없으면 0이다. cron이나 스크립트가 "있으면 알림"을 종료 코드로 고른다.

```sh
bin/ontology -C ~/projects -fail q waiting; echo $?     # 기다리는 검토 요청이 있으면 표를 찍고 3
bin/ontology -C ~/projects -fail q stale > stale.txt; [ $? -eq 3 ] && mail -s stale me < stale.txt  # 3일 넘게 기다린 것이 있을 때만 보냄
```

- 오류는 지금처럼 종료 코드 1이고 표준 오류에 `오류:` 줄을 쓴다. 결과가 있음(3)은 표준 오류에 아무것도 쓰지 않는다. 2는 쓰지 않는다. Go 런타임이 panic이나 치명 오류로 끝낼 때의 종료 코드라 "도구가 죽음"과 섞이지 않게 3을 쓴다.
- `list`는 객체가 하나 이상, `count`는 모든 줄의 `count` 합이 1 이상이면 결과가 있다. 0을 채운 줄만 있으면 없다.
- `-ratio`와 함께 주면 `match`의 합이 1 이상일 때 결과가 있다. `-fail q revert-rate`는 되돌린 병합이 있을 때만 3이다. 병합만 있고 되돌림이 없으면 0이다.
- `-C`는 모든 프로젝트를 합쳐 본다. `-json`, `-sum`, `-wide`, `-share`, `-stat`, `-ratio`, `-delta`와 함께 쓴다. 저장된 질의에는 옵션이 그대로 넘어간다.
- 문턱(몇 건 넘으면)은 없다. 조건으로 고른 객체가 있는지만 본다.
- `check`, `types`, `show`에 주면 오류로 끝난다.

### 다른 도구가 받아 쓰기

`-json`을 명령 앞에 주면 `list`, `show`, `count`가 표 대신 JSON 배열 하나를 낸다. 결과가 없으면 `[]`다. `types`, `q`, `act`는 아래에 따로 적는다.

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
- `count`의 원소는 `value`와 `count`다. 열을 둘 이상 주면 `value` 자리에 `values`가 오고, 명령에 쓴 열의 순서대로 값이 든 배열이다. 날, 주, 달로 묶은 값은 표와 같은 날짜 글자이고 0인 줄도 원소로 나온다.
- `project`는 `-C`일 때만 있다. `-sum`으로 합친 `count`에는 없다.
- 속성 값은 숫자와 시각도 표에 찍히는 것과 같은 문자열이다. 다만 표와 달리 값 안의 줄바꿈과 탭을 그대로 둔다. `count`의 `count`만 숫자다.
- 오류로 끝나면 표준 출력에는 아무것도 쓰지 않는다. 표준 오류에는 `오류:` 줄과 사용법 대신 `{"error":"<메시지>"}` 한 줄만 쓴다. 메시지는 `-json` 없이 낼 오류와 같은 글이다. `-json`보다 앞에 적은 옵션이 틀리면 파서가 `-json`을 읽기 전이라 사람용 오류다.
- 종료 코드는 `-json`이어도 같다. 오류 1, `-fail`의 결과 있음 3(표준 오류는 비어 있음), 그 밖 0이다.

`types`와 이름 없이 부른 `q`, `act`도 `-json`을 받는다. 저널 없이 정의를 JSON 배열로 낸다. 에이전트가 README를 읽지 않고 쓸 수 있는 종류, 속성, 조건 묶음, 저장된 질의, 액션의 이름을 안다.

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
[{"name": "retry-usage-limit", "description": "...", "on": "run", "when": ["outcome=escalated", "cause=usage_limit"], "command": "factory run {task_id}"}]
```

- `types`의 원소는 종류마다 하나이고 `types`와 같은 순서다. `links`는 그 종류에서 나가는 링크라서 모든 링크가 한 번씩 나온다.
- 키는 늘 있다. 빈 목록은 `[]`, 빈 사전은 `{}`, 없는 `property`는 `""`다.
- `q <이름>`에 준 `-json`은 그 질의의 명령으로 넘어간다(`-json q waiting`은 `list`의 JSON). `act <이름>`에는 `-json`을 쓰지 않는다.

`-json`의 모양에는 판 번호가 있다. `ontology -json version`이 스키마와 저널 없이 그 번호를 낸다.

```
$ bin/ontology -json version
{"version":"v0.0.0-20261214010508-ca6fe6242f0f","json_contract":1}
$ bin/ontology version
ontology v0.0.0-20261214010508-ca6fe6242f0f json_contract=1
```

- 위 모양이 1판이다. 키를 더하기만 하는 변경은 같은 판이다. 받는 쪽은 모르는 키를 건너뛴다.
- 키를 빼거나 이름, 형(문자열과 수), 뜻을 바꾸면 판을 올린다. 최상위 배열을 객체로 감싸는 것도 판을 올리는 변경이다.
- `version`의 빌드 판은 Go가 빌드할 때 적는 모듈 판이다. git 작업 폴더에서 `go build`로 만들면 커밋 시각과 해시가 든 가짜 판이고 고친 파일이 있으면 끝에 `+dirty`가 붙는다. git 밖에서 빌드하면 `(devel)`이다.

`-csv`를 명령 앞에 주면 `list`와 `count`가 같은 칸의 표를 CSV(RFC 4180)로 낸다. 스프레드시트에 그대로 연다.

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

- 머리줄과 칸의 수, 순서는 탭 표와 같다. 묶은 열, `-sum`, `-wide`, `-share`, `-stat`, `-ratio`, `-delta`에 모두 쓴다.
- 글자 칸의 값이 `=`, `+`, `-`, `@`, 탭, CR로 시작하면 앞에 `'`를 붙인다(`'=HYPERLINK(...)`). 스프레드시트가 그런 칸을 수식으로 읽기 때문이다. 시각 속성, 숫자 속성, 파생 속성의 칸과 `count`, `-stat`, `-ratio`, `-delta`의 칸(`-2`)은 그대로다.
- 그 밖의 값은 저널의 값 그대로다. 쉼표, 큰따옴표, 줄바꿈, 탭이 든 값(`detail`)은 큰따옴표로 감싸고 줄바꿈을 그대로 둔다. 탭 표는 이런 글자를 공백 하나로 바꾸되 `list`의 key와 `project` 칸은 저널과 폴더 이름 그대로 둔다(v0.6과 같음). 찍힌 key로 `show`를 하고 찍힌 프로젝트 이름으로 폴더를 찾기 때문이다.
- 줄 끝은 `\n`이다. 엑셀용 BOM은 붙이지 않는다.
- `-json`과 함께, 또는 `check`, `types`, `show`에 주면 오류로 끝난다.

저널은 읽기 전용으로 연다. software-factory가 돌고 있어도 열 수 있다.

### 사람 손 병합과 비용

software-factory가 저널에 적는 다섯 열을 속성으로 읽는다.

- 실행의 `merged_head`: 병합된 검토 요청이 마지막으로 올린 커밋 그대로 병합됐으면 `same`, 사람 커밋이 더해진 뒤 병합됐으면 `changed`. 모르면 빈 값이다. 이 열이 생기기 전의 행과 병합되지 않은 실행이 여기에 든다. 글자 속성이라 `=`와 `!=`로만 고른다.
- 실행의 `pushed_sha`: 그 실행이 올린 커밋. `merged_head`를 정할 때 병합 시점의 head와 견주는 값이다.
- 단계와 실행의 `cost_micros`: 비용을 미국 달러 × 1,000,000의 정수로 적은 것. 실행의 값은 그 실행의 단계 비용 합이다. 단계의 `turns`는 에이전트가 쓴 턴 수다. 셋 모두 숫자 속성이라 크기 조건과 `-stat`에 쓴다. 적기 전의 행은 0이다.

```
$ bin/ontology -C ~/projects -sum count run merged_head settled=merged
merged_head	count
same	2
changed	1
$ bin/ontology -C ~/projects -sum -stat cost_micros count step name name=agent
name	count	min	median	max	total
agent	12	0	650000	900000	5600000
```

(2026-12-10에 돌린 것. 결말, `merged_head`, 비용은 저널에 직접 적어 넣은 값이다)

- 이 열들이 없는 저널(software-factory가 열을 더하기 전에 만든 것)에서는 실행과 단계의 `check`와 조회가 `no such column`으로 끝난다. 새 software-factory로 `poll`이나 `stats`를 한 번 돌리면 열이 생긴다.
- 비용이 0인 단계(에이전트를 부르지 않는 단계, 열을 더하기 전의 행)도 `count`와 중앙값에 든다. 에이전트 단계만 보려면 `name=agent`로 거른다.

### 문맥 페이지

software-factory가 실행마다 구현 지시의 문맥에 넣은 위키 페이지를 표 `context_pages`에 한 줄씩 적는다. 그 한 줄이 문맥 페이지(`context`) 객체 하나이고 key는 행의 `id`다.

- `page`: 문맥 폴더(`memory.dir`) 기준 상대 경로(`배포 절차.md`). `count context page`는 페이지별로 그 페이지가 적힌 실행의 수를 낸다.
- `dropped`: 문맥 상한(`memory.max_bytes`) 때문에 지시에서 뺀 페이지면 1, 넣은 페이지면 0. 글자처럼 `=`와 `!=`로만 고른다. 쓰인 페이지만 세려면 `dropped=0`을 준다.
- `started_at`: 그 실행의 시작 시각(`runs.started_at`). 시각 속성이라 `'started_at>=90d'`처럼 기간으로 거른다. 실행의 다른 속성(병합 여부)으로는 `'run.settled=merged'`처럼 링크로 거른다.
- `run_id`: 그 실행. 링크 `run`으로 `show run`에 그 실행의 문맥 페이지들이 나온다.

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

(2026-12-10에 돌린 것. 실행 하나의 시각은 저널에서 100일 전으로 옮겼다)

- `context_pages` 표가 없는 저널(software-factory가 이 표를 적기 전에 만든 것)에서는 `check`가 `객체 context: ... no such table: context_pages`로 끝나고, 링크를 따라 이 표를 읽는 `show run`도 `no such table: context_pages`로 끝난다. 실행과 단계의 `list`와 `count`는 그대로 된다.
- 표는 있고 `id`나 `started_at`이 없는 저널(software-factory PR #72 전의 정의)에서도 `check`가 `no such column`으로 끝난다. 그 PR 뒤의 팩토리로 열면 `started_at`은 0으로 생기지만 `id`는 생기지 않는다. 그런 운영 저널은 없다.

#### llm-wiki 규범 점검의 입력

llm-wiki의 `python3 tools/lint.py --unused-norms <파일>`(승인했는데 지시에 들어가지 않은 규범)과 `--norm-effect <파일>`(규범이 들어간 실행과 빠진 실행의 결과 비교)은 저널에 있는 기록을 입력으로 받는다. 저널이 있는 호스트의 ontology 저장소에서(`schema.yaml`을 상대 경로로 읽는다) 아래로 두 파일을 만든다. llm-wiki처럼 `norms`를 문맥 폴더(`memory.dir`)로 두면 `page`가 곧 규범 파일 이름이다.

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

`used.txt`와 `effect.tsv`를 위키 작업 폴더로 옮긴 뒤 그 폴더에서 돌린다.

```sh
python3 tools/lint.py --unused-norms used.txt --since-days 90
python3 tools/lint.py --norm-effect effect.tsv
```

- `used-pages`는 저장된 질의다(`-sum count context page dropped=0 'started_at>={since}'`, 기본 90일). `count`의 첫 칸이 이름 목록이라 머리줄과 수 칸만 잘라 낸다. `used.tsv`를 거치는 것은 ontology가 실패하면(`-C` 경로 오타 등) 0이 아닌 종료 코드로 멈추게 하려는 것이다. 파이프로 바로 이으면 종료 코드가 `cut`의 것이라 빈 `used.txt`가 생기고, lint가 승인한 규범을 모두 "사용 기록에 없음"으로 적는다.
- `--norm-effect`의 TSV는 문맥 페이지의 `page`, `dropped`와 그 실행의 `outcome`, `attempts`를 한 줄에 둔다. `list`는 한 종류의 속성만 내므로 두 목록을 `project`와 실행 key로 잇는다. llm-wiki가 다른 열을 허용해서 `project`, `run_id`는 그대로 둔다. 열 이름으로 칸을 찾으므로 스키마에 속성이 늘어도 그대로 돈다. 찾는 열 이름이 머리줄에 없으면(속성 이름이 바뀜, 앞 명령이 실패해 파일이 빔) 표준 오류에 적고 1로 끝난다. 이 확인이 없으면 macOS awk는 멈추지만 gawk, mawk, busybox awk는 머리줄만 있는 TSV를 내고 lint가 0으로 끝난다.
- 끝나지 않은 실행(빈 `outcome`, 시도 0)은 `'outcome!='`, `'attempts>=1'`로 뺀다. llm-wiki가 그런 행을 읽지 못한 행으로 보고 1로 끝나기 때문이다.
- 탭 표는 값 안의 탭과 줄바꿈을 공백으로 바꾸므로 TSV의 칸이 밀리지 않는다. 그 대신 탭이나 줄바꿈이 든 `page`(`리뷰<탭>규칙.md`)는 공백으로 바뀐 이름(`리뷰 규칙.md`)과 구별되지 않아 사용 기록과 효과 비교에 섞이고, `used-pages`에는 같은 이름 줄이 둘 찍힌다. `-C`로만 쓴다. `-d`의 표에는 `project` 칸이 없다.
- `--norm-effect` 쪽을 저장된 질의로 두지 않은 것은 `report`가 모든 저장된 질의를 돌려 90일치 목록이 주간 보고에 섞이기 때문이다.

(2026-12-14에 `testdata/factory-journal.sql`로 만든 프로젝트 둘의 저널과 llm-wiki `origin/99-orphan-links`의 `tools/lint.py`로 돌려 보았다: `--unused-norms`가 기록에 없는 규범 하나를 적고 1, `--norm-effect`가 규범마다 「판단 불가」 한 줄을 적고 0으로 끝났다. 실제로 팩토리를 돌린 저널로는 아직 해 보지 않았다. 같은 날 #106의 명령으로 llm-wiki `origin/101-raw-secrets` 사본에서 다시 돌려 같은 결과를 얻었다. `-C` 경로가 틀리면 1로 끝나고 `used.txt`가 생기지 않았고, awk는 macOS awk, GNU Awk 5.3.2, mawk, busybox awk에서 열 이름이 없을 때 1로 끝났다)

## 액션 제안

`schema.yaml`의 `actions`에 "어느 종류의 객체가 어떤 조건에 맞으면 어떤 명령을 낼지"를 적는다. `act <이름>`은 조건에 맞는 객체마다 명령 틀을 그 객체의 값으로 채운 줄을 찍기만 한다. 실행하지 않고 저널에도 쓰지 않는다.

```
$ bin/ontology act
retry-usage-limit	run	에이전트 사용량 한도로 멈춘 실행의 일감을 다시 돌리는 명령. 한도가 풀린 뒤 그 프로젝트 폴더에서	outcome=escalated cause=usage_limit	factory run {task_id}
$ bin/ontology -C ~/projects act retry-usage-limit
project	key	command
b	2	factory run T-2
$ bin/ontology -C ~/projects act retry-usage-limit 'started_at>=0w'   # 이번 주에 멈춘 것만
project	key	command
```

(2026-12-14 월요일에 돌린 것. 원인 `usage_limit`은 저널에 직접 적어 넣은 값이다)

```yaml
actions:
  - name: retry-usage-limit                 # 소문자, 숫자, -, _
    description: 에이전트 사용량 한도로 멈춘 실행의 일감을 다시 돌리는 명령
    on: run                                 # 객체 종류
    when: [outcome=escalated, cause=usage_limit]  # 조건. 비울 수 없다
    command: factory run {task_id}          # {이름}은 on 종류의 key나 속성
```

- `act`(이름 없음)는 액션마다 이름, 종류, 설명, 조건, 명령 틀을 한 줄로 낸다. 저널 없이도 된다.
- `act <이름> [조건 ...]`의 조건은 `when`에 더해져 모두 맞는 객체만 남는다. 조건의 규칙은 `list`와 같다.
- 값은 셸의 한 낱말로 넣는다. 영문자, 숫자, `_./:@%+=,-`만 든 값은 그대로, 그 밖의 글자(공백, 한글, `;`, `$`)가 들거나 빈 값이면 작은따옴표로 감싼다. 일감 제목에 `$(...)`가 들어도 명령 줄의 뜻이 바뀌지 않는다.
- 자리표시자는 따옴표 밖의 낱말 자리에 둔다(`factory note {title}`, `--id={id}`). 따옴표는 `act`가 붙인다. `"{title}"`, `'{title}'`처럼 따옴표 안, 백틱이나 `$(` 안, `$`나 `\` 바로 뒤에 두면 틀의 따옴표와 `act`의 따옴표가 짝을 이뤄 값이 명령으로 읽히므로 스키마를 읽을 때 오류로 끝난다.
- key, `project`, 채울 값에 제어 문자(탭, 줄바꿈, CR 등)가 든 객체는 건너뛰고 표준 오류에 `알림: 액션 <이름>: ...` 한 줄을 쓴다. 탭이 든 key는 `command` 칸을 밀어내 `cut -f2 | sh`가 key 안의 글자를 명령으로 돌리기 때문이다. 표의 칸과 종료 코드는 그대로다.
- 채울 값이 `-`로 시작하는 객체(일감 이름 `--help`)도 같은 알림을 내고 건너뛴다. 따옴표로 감싸도 명령이 옵션으로 읽기 때문이다. 값 가운데의 `-`(`T-1`)는 그대로다.
- `-C`에서는 `project` 칸이 그 명령을 돌릴 프로젝트 폴더다. 폴더로 옮겨 가는 일은 명령 줄에 넣지 않는다.
- 찍힌 줄을 `sh`에 넘길지는 사람이 정한다. 이 도구는 `os/exec`를 쓰지 않는다.
- 정의가 틀리면(이름 모양, 겹치는 이름, 빈 설명, 모르는 종류, 빈 `when`, 읽을 수 없는 조건, 빈 명령이나 두 줄 명령, key와 속성이 아닌 `{이름}`, 따옴표 안의 `{이름}`) 스키마를 읽을 때 `액션 <이름>: `이 붙은 오류로 끝난다.
- `-s`, `-d`, `-C` 밖의 옵션과 함께 주면 오류로 끝난다.

## 한 주에 한 번 보는 것

여러 저장소를 혼자 볼 때 한 주에 한 번 아래 아홉을 차례로 돌린다. 지표마다 표 하나가 나온다. 아홉은 `schema.yaml`의 `queries`에 저장된 질의이고 `bin/ontology q`가 이름, 설명, 실제로 도는 인자를 보여 준다. 기간은 매개변수 `since`이고 기본값 `4w`(온 주 넷과 이번 주)라서 어느 요일에 돌려도 주의 줄이 잘리지 않는다.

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

`report`는 `schema.yaml`의 저장된 질의 모두를 이 순서로 한 번에 돌린다. 질의마다 `# 이름: 설명` 한 줄 뒤에 `q <이름>`과 같은 표가 나오고 질의 사이는 빈 줄 하나다.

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

- 매개변수는 모두 기본값이다. 기간을 바꾸려면 그 질의를 `q <이름> since=8w`로 따로 돌린다.
- 질의 하나가 오류로 끝나면 거기서 멈추고 `질의 <이름>: `이 붙은 오류와 종료 코드 1로 끝난다. 그때까지의 표는 남는다.
- `-C`로만 쓴다. 저장된 질의 대부분이 `-sum`이라 `-d`로는 첫 질의에서 끝난다. `-s`와 `-C` 밖의 옵션은 오류로 끝난다.

각 질의가 도는 명령은 아래와 같다(`-C ~/projects` 뒤에 붙는 인자).

| 이름 | 인자 |
|---|---|
| `results` | `-sum -wide count run started_at:week,outcome 'started_at>={since}'` |
| `merge-rate` | `-sum -share count run settled_at:week,settled 'settled_at>={since}'` |
| `first-pass` | `-sum -share count step started_at:week,ok name=verify attempt=1 'started_at>={since}'` |
| `attempts` | `-sum -stat attempts count run started_at:week 'outcome!=' 'started_at>={since}'` |
| `review-wait` | `-sum -stat review_h count run settled_at:week settled=merged 'settled_at>={since}'` |
| `waiting` | `list run @waiting` |
| `stale` | `list run @stale` |
| `escalated` | `list run outcome=escalated 'started_at>={since}'` (`since` 기본값 `0w`) |
| `causes` | `-sum count run cause 'cause!=' 'started_at>={since}'` |

둘째 질의는 그 주에 결말이 난 검토 요청 가운데 병합된 비율이다.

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

- 병합률과 기다린 시간은 `settled_at`으로 묶는다. 분모는 그 주에 결말이 난 것이고 `'settled_at>=4w'`가 결말이 없는 실행을 뺀다.
- 병합률은 건수(`total`)와 함께 읽는다. 한 주에 1건이면 100%도 0%도 1건이다.
- 첫 시도 통과율은 테스트가 약하면 부풀려진다. 검증이 통과한 것과 일감이 맞게 된 것은 다르다.
- 시도 수는 `'outcome!='`로 아직 도는 실행을 뺀다. 중앙값과 최대를 함께 보면 한 실행이 시도를 다 쓴 주가 드러난다.
- 기다린 시간의 `settled_at`은 `poll`이 결말을 확인한 때라서 실제로 병합된 때보다 `poll` 주기만큼 늦을 수 있다.
- 6과 7은 지금 이 순간의 목록이라 주마다 묶지 않는다. `@waiting`은 `outcome=published settled_at=`, `@stale`은 거기에 `'ended_at<3d'`(올린 지 3일이 넘은 것)를 더한 조건 묶음이다.
- 8의 `0w`는 이번 주 월요일 0시다.

#### 저장된 질의

```sh
bin/ontology q                                         # 이름, 설명, 인자 (저널 없이도 된다)
bin/ontology -C ~/projects q merge-rate since=8w       # 매개변수를 바꿔서
bin/ontology -json -C ~/projects q waiting             # -json은 부르는 쪽이 준다
```

- `ontology <옵션> q <이름> [매개변수=값 ...]`은 명령줄의 옵션 뒤에 질의의 인자를 붙여 손으로 친 것과 같은 출력과 오류를 낸다.
- 정의는 `schema.yaml`의 `queries`다. 원소마다 `name`, `description`, `params`(매개변수와 기본값), `args`(명령줄에서 `-d`나 `-C` 뒤에 적는 인자 그대로)다. `args` 안의 `{since}`가 매개변수의 값으로 바뀐다. `args`의 중괄호는 자리표시자 자리라서 안의 이름이 소문자, 숫자, `_`가 아니면(`{Since}`) 스키마를 읽을 때 오류로 끝난다.
- `-d`, `-C`, `-s`는 부르는 사람이 정하므로 정의에 넣지 않는다. 질의가 질의를 부르는 `q`와 `report`도 넣지 않는다(`report`는 그 질의를 다시 돌려 스택이 넘칠 때까지 되부른다). `-fail`도 명령줄에서만 준다. 질의에 들면 `report`가 결과 있는 그 질의에서 멈추기 때문이다. 매개변수를 바꾼 뒤의 인자도 같아서 `'{opt}'` 자리에 `-d=x.db`나 `q`가 오면 오류로 끝나고, 기본값이 그렇게 펼쳐지는 정의는 스키마를 읽을 때 오류로 끝난다. `-sum`이 든 질의(`results` 등)는 `-C`로만 돈다. `-d`로 부르면 `-sum은 -C의 count에만 씁니다`로 끝난다.
- 모르는 이름, 정의에 없는 매개변수, `이름=값` 모양이 아닌 인자는 오류로 끝난다. 정의의 이름 모양(소문자, 숫자, `-`, `_`), 겹치는 이름, 빈 설명, 선언하지 않았거나 쓰지 않는 매개변수는 스키마를 읽을 때 오류로 끝난다.

### DORA 지표에 가깝게 보기

DORA 지표 가운데 변경 리드 타임, 재작업률, 변경 실패율과 LinearB식 단계별 사이클 시간을 지금 명령으로 근사한다. 팩토리에는 배포가 없어서 배포 자리에 병합 확인(`settled=merged`, `settled_at`)을 둔다. 리드 타임과 재작업률은 저장된 질의 `lead-time`, `rework`로도 돈다(`lead_h`는 `settled_at-started_at:h`).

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

(2026-12-10 목요일에 돌린 것. 에이전트가 `echo` 한 줄인 시험 프로젝트라 단계 시간이 0초다. 결말, 결함 표시는 저널에 직접 적어 넣은 값이다)

- 리드 타임의 DORA 정의는 커밋부터 운영 배포까지다. 여기서는 실행 시작부터 `poll`이 병합을 확인한 때까지라서 커밋 시각 대신 실행 시작을, 배포 대신 병합 확인을 쓴다. Datadog처럼 중앙값(`median`)으로 읽는다.
- 같은 일감의 앞선 실행(사람에게 넘어갔다가 다시 돌린 것)은 리드 타임에 들지 않는다. 병합된 실행 하나의 시작부터 센다.
- `settled_at`은 `poll`이 결말을 확인한 때라서 실제로 병합된 때보다 `poll` 주기만큼 늦다. 리드 타임과 기다린 시간이 그만큼 길게 나온다.
- 재작업률의 DORA 정의는 배포 가운데 결함을 고치는 계획 밖의 일의 비율이다. 여기서는 병합된 실행 가운데 `bug=1`의 비율이다. `bug`는 일감 글의 결함 표시라서 그 결함이 앞서 병합된 변경 때문인지는 모른다.
- `-share`의 칸은 결과에 나온 값만 생긴다. 기간 안에 결함 일감이 하나도 병합되지 않으면 `1` 칸이 없다. 건수(`total`)와 함께 읽는다.
- 단계별 사이클 시간은 LinearB의 coding에 실행 안의 단계(`agent`, `verify`)와 실행 시간을, review에 올린 뒤 기다린 시간(`settled_at-ended_at`)을 맞춘다. pickup(검토를 시작한 때)과 deploy는 저널에 시각이 없다.
- 시각은 초 단위로 빼서 1초 안에 끝난 단계는 0이다.

변경 실패율은 병합 뒤 되돌림의 비율로 근사한다. 저장된 질의 `revert-rate`가 병합한 주마다 되돌림을 지켜본 병합(`merge_sha!=`) 가운데 되돌린 것(`reverted_at!=`)의 비율을 낸다.

```
$ bin/ontology -C ~/projects q revert-rate
merged_at:week	count	match	ratio
2026-11-16	1	0	0%
2026-11-23	2	0	0%
2026-11-30	1	1	100%
2026-12-07	2	0	0%
2026-12-14	0	0	
```

(2026-12-14 월요일에 돌린 것. 병합과 되돌림은 저널에 직접 적어 넣은 값이다)

- 인자는 `-sum -ratio 'reverted_at!=' count run merged_at:week 'merge_sha!=' 'merged_at>={since}'`다. 같은 병합이 분모와 분자에서 같은 주(병합한 주)에 든다. 되돌린 때로 묶는 `reverts`와 주가 다를 수 있다.
- 팩토리는 `limits.revert_watch_days`를 켠 GitHub 프로젝트에서만 `merge_sha`, `merged_at`, `reverted_at`을 적는다. 켜지 않은 프로젝트의 병합은 분모에 들지 않는다.
- 최근 주의 병합은 지켜보는 기간이 끝나기 전이라 비율이 낮게 나올 수 있다.
- DORA의 변경 실패율은 배포 가운데 운영에서 실패를 일으킨 비율이다. 되돌리지 않고 앞으로 고친 실패는 여기에 들지 않는다.

### 아직 볼 수 없는 것

- DORA의 배포 빈도와 복구 시간. 팩토리에는 배포와 장애 기록이 없다.
- 되돌림 밖의 변경 실패. 결함 일감이 어느 병합된 실행을 고치는지 저널에 적히지 않는다. 재작업률과 구별하려면 그 링크가 필요하다.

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

이름은 소문자·숫자·`_`만 받는다. 스키마의 이름이 SQL에 그대로 들어가기 때문이다.

`descriptions`의 이름은 그 객체의 key나 속성이어야 하고 글은 한 줄이어야 한다. 아니면 스키마를 읽을 때 오류로 끝난다. `types`는 객체 줄 바로 아래에 설명이 있는 이름마다 두 칸 들여 쓴 `  <이름>: <설명>` 줄을 key, `properties` 순서로 낸다. 설명은 `list`, `show`, `-json`에는 나오지 않는다.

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

`times`나 `numbers`에 글자 열을 적으면 조건이 오류 없이 틀린 답을 낸다. SQLite가 글자 값을 어떤 정수보다 크다고 견주기 때문이다. `check`는 두 목록의 속성이 저널에서 정수로 선언된 열인지 보고, 아니면 그 객체와 속성을 알리고 종료 코드 1로 끝난다.

software-factory가 저널의 표를 바꾸면 `check`가 실패한다. 테스트는 팩토리의 고정 커밋이 실제로 만든 표 정의(`testdata/factory-journal.sql`, 커밋과 만든 방법은 파일 머리 주석)로 빈 저널을 만들어 `check`를 돌리고, 스키마의 객체마다 key와 속성이 그 표에 있는지, `store_test.go`가 손으로 옮긴 표 정의(`journalDDL`)가 그것과 열 이름과 선언 형까지 같은지 본다. 팩토리를 올리면 그 파일을 새 커밋으로 다시 뽑고 테스트가 알리는 곳(`schema.yaml`, `journalDDL`)을 고친다. ontology는 software-factory를 Go 의존성으로 들이지 않는다.

software-factory가 열을 더하기만 하면 조회는 그대로 맞게 돌고 `check`가 `알림:` 줄로 알린다. 종료 코드는 0 그대로다.

```
$ bin/ontology -d <저널> check
알림: 표 runs, 열 review_url: 어느 객체의 key나 속성도 아닙니다
스키마와 저널이 맞습니다
```

- 스키마가 읽는 표에 어느 객체의 key나 속성도 아닌 열이 있으면 알린다. 같은 표를 읽는 객체가 여럿이면(`runs`를 `task`와 `run`이 읽는다) 그 객체들이 읽는 열을 모두 합쳐 본다.
- 이름이 `_at`으로 끝나는 정수 열을 속성으로 읽으면서 `times`에 적지 않았으면 알린다. 시각인데 밀리초 수로 찍히고 시각 조건을 받지 않는 속성이다.
- 읽다가 실패한 객체의 표는 오류로 알리고 그 표의 열 알림은 내지 않는다. 오류와 알림이 함께 있으면 알림 줄을 먼저 찍고 종료 코드는 1이다.
- 스키마가 읽지 않는 표(팩토리가 새로 만든 표)는 알리지 않는다.

## 검사

main에 push할 때와 PR마다 GitHub Actions(`.github/workflows/ci.yml`)가 네 가지를 이 순서로 돌린다: `test -z "$(gofmt -l .)"`, `go vet ./...`, golangci-lint, `go test ./...`. golangci-lint는 공식 액션(`golangci/golangci-lint-action`)으로 v2.15.0을 받아 설정 파일 없이 기본 린터로 돌린다. 나머지 셋은 `.factory.yaml`의 verify와 같다. CI의 기계는 UTC라서 테스트를 `TZ=America/Los_Angeles`로 한 번 더 돌린다. 시각이 UTC보다 하루 앞 날짜로 찍히는 시간대다. Go 버전은 `go.mod`에서 읽는다.

`readme_test.go`는 이 README의 코드 블록에서 `bin/ontology `나 `$ bin/ontology `로 시작하는 줄을 모두 뽑아 테스트의 고정 저널(두 프로젝트)로 돌린다. `<저널>`, `<프로젝트>/.factory/journal.db`, `~/projects`는 그 저널과 폴더로 바뀌고 `|`, `;`, `>` 뒤는 돌리지 않는다. 오류 없이 끝나는지만 보고 출력은 견주지 않는다. 출력 예시는 실제 저널에서 다른 날에 찍은 것이다. 예시 줄은 작은따옴표로만 감싼다. 따옴표 밖의 `"`, `$`, `\`, 백틱은 테스트가 읽지 못해 실패한다.

새 이슈의 양식은 `.github/ISSUE_TEMPLATE/agent-task.md`(구현 세션용 일감)에 있다. 이슈만 보고 구현하는 세션에게 주는 일감의 소제목 구성이다.

## 아직 없는 것

- 액션의 실행. `act`는 명령 줄을 찍기만 한다. 일감을 `ready`로 올리거나 실행을 다시 시키는 일은 software-factory의 명령과 일감 창구에서 사람이 한다. 확인을 받고 실행하기, 실행 기록, 매개변수를 받는 액션도 없다.
- 저널 밖의 객체: 검토 요청(PR), 점검, llm-wiki의 페이지. 검토 요청은 실행의 `url` 속성으로, 페이지는 문맥 페이지의 `page` 속성으로만 보인다.
- 프로젝트를 건너는 링크. `-C`는 저널마다 같은 조회를 돌려 이어 보여 줄 뿐이다.
- 프로젝트별 수와 합친 수를 한 번에 내기, 해 단위로 묶어 세기, `-wide`의 합계 칸, 전체 합이나 칸의 합에 대한 비율, 소수 자리 백분율.
- `-stat`의 평균, 백분위수, 표준편차, 숫자 속성 둘 이상을 한 번에 요약하기, 펼친 표의 요약.
- 파생 속성의 평균과 시각의 최소, 최대(일감의 첫 실행 시작), 두 번 건너는 집계.
- 스키마에 이름 붙이지 않은 두 시각의 차이를 조건에 쓰기, 지금과 시각의 차이(아직 기다리는 것의 나이), 초 아래 정밀도.
- 조건 묶음의 부정(`!@waiting`), 매개변수를 받는 묶음.
- 링크를 두 번 건너는 조건, 조건의 "또는", 값 여럿을 한 번에 빼는 표기, 소수와 견주기, key(`id`)의 크기 비교.
- 상대 시각의 날보다 작은 단위(`12h`)와 달의 시작에 맞춘 값.

객체를 늘리는 순서는 software-factory를 실제 레포에 붙여 쓰면서 무엇을 자주 묻는지 보고 정한다.

## 확인한 것 (2026-12-09)

- `gofmt`, `go vet`, `golangci-lint` 0건, `go test ./...` 통과. 테스트는 한국 시간대, `TZ=UTC`, `TZ=America/Los_Angeles`에서 돌렸다.
- `count`와 `-json`은 software-factory의 표 정의대로 만든 저널 두 개에 `-d`와 `-C`로 돌려 보았다. software-factory를 실제로 돌려 얻은 저널로는 아직 해 보지 않았다.
- 시각 조건은 software-factory로 프로젝트 둘(하나는 올라감, 하나는 시도를 다 씀)을 돌려 만든 저널에 `-d`와 `-C`로 돌려 보았다: 날짜만, 분까지, 시간대까지 적은 값과 표에 찍힌 시각 그대로. 읽을 수 없는 값, 시각이 아닌 속성, 따옴표 없이 쓴 조건은 오류로 끝났다. 한국 시간대인 기계 한 대에서만 돌렸다.
- 상대 시각(`7d`)은 software-factory(그쪽 PR #18의 `stats-since` 브랜치)로 프로젝트 셋을 돌린 뒤 두 실행의 시각을 저널에서 10일 전과 5일 전으로 고친 저널에 돌려 보았다: `'started_at>=7d'`의 결과별 수가 같은 때 돌린 `factory stats -since 7d`와 같았고, `3d`로 줄이면 5일 전 실행이 빠졌다. `0d`, `7`, `7h`, `week`는 오류로 끝났다.
- `-sum`은 위의 프로젝트 셋 저널에 돌려 보았다: 프로젝트별로 published 2, escalated 1, published 1이던 것이 published 3, escalated 1로 나왔고 시각 조건과 `-json`을 함께 줘도 같은 식으로 합쳐졌다. `-d`와 `list`에 주면 오류로 끝났다.
- 숫자 조건은 같은 저널에 돌려 보았다: `'attempts>=2'`는 두 번 시도하고 멈춘 실행 하나, `'attempts<=1'`은 한 번에 올라간 셋을 골랐고 `abc`, `1.5`, `3d`와 `'bug>=1'`은 오류로 끝났다. `attempts`를 글자 열로 바꾼 저널에서는 `check`가 그 열을 알리고 종료 코드 1로 끝났다.
- 시각 속성의 열 선언 확인은 software-factory(`claude-subscription` 브랜치)로 프로젝트 셋을 돌린 저널에 돌려 보았다: 셋 모두 `check`를 통과했고, 한 저널을 복사해 `steps.started_at`을 글자 열로 바꾼 파일에서는 `check`가 단계 객체의 `started_at`을 알리고 종료 코드 1로 끝났다. 고치기 전에는 같은 파일이 `check`를 통과했고 `'started_at>=2030-01-01'`이 모든 단계를 골랐다.
- 날과 주로 묶어 세기는 software-factory(`claude-subscription` 브랜치)로 프로젝트 셋에서 실행 아홉을 돌린 뒤 여섯의 시각을 저널에서 2일 전부터 23일 전까지로 옮긴 저널에 돌려 보았다: `-sum count run started_at:week,outcome 'started_at>=28d'`가 위 「날, 주, 달로 묶어 세기」의 표를 냈고, 주별 수를 더하면 published 7, escalated 2로 같은 때 돌린 `factory stats -since 28d`의 프로젝트별 수를 더한 것과 같았다. `-C`만 주면 프로젝트마다 자기 값으로 다섯 주를 채웠고, `started_at:day`, 숫자 조건, `-json`과 함께 돌려도 같은 식이었다. `outcome:week`, `started_at:month`, 묶는 열 둘은 오류로 끝났다. 한국 시간대인 기계 한 대에서만 돌렸다.
- 주의 수(`4w`)는 software-factory(`claude-subscription` 브랜치)로 프로젝트 셋에서 실행 열을 돌린 뒤 일곱의 시각을 저널에서 2일 전부터 45일 전까지로 옮긴 저널에 2026-12-10 목요일에 돌려 보았다: `-sum count run started_at:week 'started_at>=4w'`가 11월 9일 주부터 다섯 줄(1, 1, 1, 2, 4)을 냈고 합 9는 같은 때 돌린 `factory stats -since 2026-11-09`의 프로젝트별 수를 더한 것과 같았다. 같은 때의 `28d`는 11월 10일 화요일의 실행이 빠져 첫 줄이 0이었다. `'started_at>=1w' 'started_at<0w'`는 지난주의 실행 둘을 골랐고 `1.5w`, `-1w`는 오류로 끝났다. 그 빌드의 `stats -since`는 `4w`를 아직 읽지 못해 같은 표기로는 견주지 못했다.
- 달로 묶어 세기는 위의 주의 수와 같은 저널에 돌려 보았다: `-sum count run started_at:month,outcome`이 10월(published 1), 11월(escalated 1, published 2), 12월(escalated 1, published 5)을 냈고 11월과 12월의 합 9는 같은 때 돌린 `factory stats -since 2026-11-01`의 프로젝트별 수를 더한 것과 같았다. 찍힌 `2026-11-01`을 조건에 쓴 `list run 'started_at>=2026-11-01' 'started_at<2026-12-01'`은 11월의 실행 셋을 골랐다. 실행이 없는 9월은 0으로 나왔고 `started_at:year`는 오류로 끝났다.
- 펼친 표(`-wide`)도 같은 저널에 돌려 보았다: `-sum -wide count run started_at:week,outcome 'started_at>=4w'`가 위 「값을 칸으로 펼친 표」의 다섯 줄을 냈고 칸마다 수가 `-wide`를 뺀 명령의 줄과 같았다. `-C`만 주면 프로젝트 셋이 저마다 다섯 줄을 같은 두 칸으로 냈고, 묶지 않은 `outcome,attempts`와 열 셋(`started_at:month,name,ok`)도 펼쳐졌다. 열 하나, `-json`, `list`에 주면 오류로 끝났다.
- `settled_at`은 software-factory의 요약 알림(그쪽 PR #21)이 들어간 빌드로 확인했다: 그 전 빌드가 만든 저널에서는 `check`가 열이 없다는 오류로 끝나고, 새 빌드로 저널을 한 번 연 뒤에는 통과한다. 결말이 나지 않은 실행은 빈 칸이고 `'settled_at>=7d'`에 잡히지 않았다. 병합 결말과 시각은 저널에 직접 적어 넣고 조회했다(실제로 병합된 GitHub PR의 저널은 아니다).
- `reminded_at`은 software-factory의 검토 대기 알림(그쪽 PR #13)이 들어간 빌드로 `poll`을 돌려 확인했다: 그 전 빌드가 만든 저널에서는 `check`와 실행 조회가 열이 없다는 오류로 끝나고, 새 빌드로 `poll`을 한 번 돌린 뒤에는 통과한다. 알리기 전에는 빈 칸, 알린 뒤에는 그 시각이 찍힌다.
- software-factory로 일감 두 개(하나는 올라감, 하나는 시도를 다 씀)를 돌려 만든 저널에 `check`, `list`, `show`를 실행: 일감에서 실행으로, 실행에서 단계로 링크가 양쪽으로 따라가짐. 없는 객체와 모르는 종류는 오류로 끝남.
- 비용, 턴 수, 사람 손 병합은 software-factory의 그쪽 PR #62, #64가 쌓인 빌드(PR #67의 head `e40431e`)로 확인했다: 프로젝트 셋을 `poll`한 저널에서 `check`가 셋 모두 통과했다. `origin/memory-cap`과 `origin/claude-subscription` 빌드가 만든 저널에서는 `check`가 실행과 단계의 `no such column: cost_micros`로 종료 코드 1로 끝났다. 그 옛 저널을 새 빌드의 `stats`로 한 번 연 뒤에는 통과했다. `pushed_sha`는 팩토리가 적었다. 결말, `merged_head`, 비용, 턴 수는 저널에 직접 적어 넣고 조회했다(로컬 검토 요청이라 병합과 에이전트 비용이 없다). `'merged_head>same'`과 `-stat merged_head`는 오류로 끝났다.
- 문맥 페이지는 software-factory PR #72의 커밋 `efa734c`로 빌드한 팩토리로 확인했다: 규범 셋(하나는 상한 `max_bytes: 2000`을 넘음)을 둔 문맥 폴더로 일감 셋을 돌린 저널에서 `check`가 통과했고, 실행 하나의 시각을 100일 전으로 옮긴 뒤 `count context page`와 `count context page dropped=0 'started_at>=90d'`가 위 「문맥 페이지」의 표를 냈다. 상한 때문에 빠진 페이지는 `dropped`가 1이었다.
- 「한 주에 한 번 보는 것」의 여덟 명령은 software-factory(`claude-subscription` 브랜치)로 프로젝트 셋에서 실행 열을 돌리고 넷에 결말을 적은 저널에 2026-12-10 목요일에 그대로 돌려 보았다(`~/projects` 대신 그 폴더). 여덟 모두 종료 코드 0이었고, 병합률은 결말이 난 셋이 든 주마다 한 줄, 기다린 시간은 5시간과 72시간, 지금 기다리는 검토 요청은 넷, 3일 넘게 기다린 것은 하나였다. 한국 시간대인 기계 한 대에서만 돌렸다.
