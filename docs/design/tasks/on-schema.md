# `ontology.v1` 객체·링크 유형 정의 계약

이슈 #4의 구현 계약임. 구현 작업은 이 문서의 이름, 형식, 오류 코드를 그대로 따름.
배경은 `docs/decisions/`의 ADR-0003과 `docs/design/domain-ontology.md` 「표기 규칙」에 있음.

## 목표

- 객체 유형과 링크 유형을 파일 하나씩으로 적는 형식 `ontology.v1`을 JSON Schema로 고정함
- 공통 속성 여섯(`id`, `source_system`, `source_version`, `observed_at`, `deleted_at`, `markings`)이 모든 객체 유형에 들어감
- 속성과 링크마다 쓰는 쪽을 하나만 적을 수 있음
- 잘못된 정의 예시 모음을 두고 예시가 전부 정해진 오류로 실패하는지 테스트함

## 범위 밖

- 실제 업무 유형 파일(`types/`, `links/`) 작성: 이슈 #5
- 액션 유형 형식과 `ontology lint` 명령: 이슈 #6
- 표와 권한 SQL 생성: 이슈 #8, #9
- 객체 값(행) 검사. 이 계약은 정의 파일만 봄
- 지금의 `schema.yaml`, `schema.go`, CLI 동작 변경. `main` 패키지는 이번 구현에서 `defs`를 불러오지 않음

## 정한 것

| 항목 | 정한 것 | 이유 |
|---|---|---|
| 쓰는 쪽 표기 | 문자열 하나 `writer`. 값은 `source:<수집기>`, `action`, `derived` | 값 자리가 하나라 둘을 적으면 형식 오류가 남. `owner`와 `source`를 따로 두면 서로 맞는지 보는 규칙이 더 필요함 |
| `source:` 뒤의 이름 | 출처 제품이 아닌 수집기 이름(`github`, `issue`, `idp`) | `Issue.title`은 GitHub와 Jira 두 출처에서 오지만 쓰는 프로세스는 `issue` 수집기 하나임. 행마다의 출처는 `source_system` 값으로 구별 |
| 공통 속성 | 파일에는 `common.writer`만 적고 여섯 속성은 읽을 때 채움 | 여섯을 유형마다 적으면 일부를 빠뜨리거나 쓰는 쪽이 갈라질 수 있음 |
| 공통 속성의 쓰는 쪽 | 여섯이 같은 쪽. `derived`는 불가 | `source_version` 비교와 `observed_at` 갱신이 한 쓰기에서 일어나야 함. 행을 만드는 쪽이기도 함 |
| 속성 목록 | 이름이 키인 매핑 | YAML은 매핑 키의 유일성을 요구하고 `yaml.v3`가 중복을 오류로 냄 |
| 빈 값 | 공통 속성에서 `deleted_at`만 비울 수 있음. 나머지 공통 속성은 필수이고 유형 고유 속성은 모두 비울 수 있음 | 행을 만드는 쪽과 고유 속성을 쓰는 쪽이 다를 수 있고, 새 속성은 백필이 끝날 때까지 비어 있음 |
| `derived` | 저장하는 열이며 계산 작업이 덮어씀 | 저장하지 않는 계산은 저장된 질의(이슈 #28)에 둠 |
| 스키마 전달 | `NewValidator`가 스키마 바이트를 인자로 받음 | Go `embed` 패턴에는 `..`를 쓸 수 없어 `defs/`에서 `schema/`를 넣지 못함. 이슈 #6의 CLI는 저장소 루트의 `main` 패키지에서 `//go:embed schema/ontology.v1.json`으로 넣어 넘김 |

## 파일 형식

### 위치와 이름

- 정의 집합은 폴더 하나임. 그 아래 `types/`에 객체 유형, `links/`에 링크 유형을 둠
- 파일 하나에 YAML 문서 하나, 정의 하나
- 객체 유형 이름은 `PullRequest`처럼 쓰고 파일 이름은 `pull_request.yaml`임
  - 변환: 첫 글자를 뺀 대문자 앞에 `_`를 넣고 모두 소문자로 바꿈
  - 연속한 대문자(`IPBlock`)는 받지 않음
- 링크 파일 이름은 링크 이름 그대로임(`pr_in.yaml`)
- 두 폴더에는 `*.yaml` 일반 파일만 둠. `.yml`, 하위 폴더, 다른 파일은 오류임. 조용히 건너뛰면 정의가 빠진 채 통과하기 때문

### 객체 유형

`types/finding.yaml` 예시(`label`의 값은 자리 표시이고 실제 분류는 이슈 #5에서 정함):

```yaml
api_version: ontology.v1
kind: object
name: Finding
description: 리뷰 봇이 PR에 남긴 지적 하나
id_prefix: finding
common: {writer: source:botrun}
freshness: {event_p95: 1m, reconcile: 1d}
properties:
  rule_id: {type: string, writer: source:botrun}
  line: {type: int, writer: source:botrun}
  label:
    type: enum
    values: [correct, wrong]
    writer: action
    description: 사람이 붙인 판정
  outdated_7d: {type: bool, writer: derived}
```

| 필드 | 필수 | 뜻 |
|---|---|---|
| `api_version` | 예 | `ontology.v1` |
| `kind` | 예 | `object`. `types/` 아래에만 둠 |
| `name` | 예 | 대문자로 시작하는 낱말을 이은 이름. 32자 이하 |
| `description` | 예 | 비어 있지 않은 한 줄 |
| `id_prefix` | 예 | 객체 ID `<id_prefix>:<출처 자연 키>`의 앞부분. 정의 집합 안에서 유일 |
| `common.writer` | 예 | 공통 속성 여섯을 쓰는 쪽. `source:<수집기>` 또는 `action` |
| `deprecated` | 아니오 | 이 배포부터 읽지도 쓰지도 않으면 `true`. `false`는 적지 않음. 다음 배포에서 정의를 지울 수 있음(`docs/design/migration-gen.md`) |
| `freshness` | 아니오 | `event_p95`는 필수, `reconcile`은 선택. `m`, `h`, `d` 단위의 1 이상 정수. `freshness`가 없으면 `stale` 판정 대상이 아님. `reconcile`이 없으면 이벤트로만 받는 유형 |
| `properties` | 예 | 고유 속성 하나 이상. 공통 속성 이름은 쓸 수 없음 |

속성의 필드:

| 필드 | 필수 | 뜻 |
|---|---|---|
| `type` | 예 | 아래 값 형식 표 |
| `writer` | 예 | `source:<수집기>`, `action`, `derived` 중 하나 |
| `list` | 아니오 | 목록이면 `true`. `false`는 적지 않음. `json`에는 쓸 수 없음 |
| `values` | `enum`만 | 허용 값. 비어 있지 않은 문자열 하나 이상, 중복 없음. 다른 형식에는 쓸 수 없음 |
| `markings` | 아니오 | 속성 단위 가림 표지. `security`, `data:customer`, `pii`. 객체마다 달라지는 `repo:`와 `team:` 표지는 공통 속성 `markings`의 값으로 둠 |
| `deprecated` | 아니오 | 객체 유형의 `deprecated`와 같음 |
| `description` | 아니오 | 비어 있지 않은 한 줄 |

값 형식과 이슈 #8 생성기가 쓸 Postgres 형식:

| `type` | Postgres |
|---|---|
| `string` | `text` |
| `int` | `bigint` |
| `float` | `double precision` |
| `bool` | `boolean` |
| `timestamp` | `timestamptz` |
| `date` | `date` |
| `enum` | `text`와 `CHECK` |
| `json` | `jsonb` |
| `list: true` | 위 형식의 배열 |

### 읽을 때 채우는 공통 속성

| 이름 | `type` | `list` | 빈 값 |
|---|---|---|---|
| `id` | `string` | | 불가 |
| `source_system` | `string` | | 불가 |
| `source_version` | `string` | | 불가 |
| `observed_at` | `timestamp` | | 불가 |
| `deleted_at` | `timestamp` | | 허용 |
| `markings` | `string` | `true` | 불가. 표지가 없으면 빈 목록 |

- 여섯 모두 `writer`는 그 유형의 `common.writer` 값임
- `source_version`은 출처마다 모양이 달라 문자열로 둠. 크기 비교 방법은 `docs/design/collector.md` 「쓰기 규칙」에 있음

### 링크 유형

`links/member_of.yaml` 예시:

```yaml
api_version: ontology.v1
kind: link
name: member_of
description: 사람은 팀에, 팀은 조직 단위에 속함
writer: source:idp
ends:
  - {from: [Person], to: [Team], cardinality: many_to_many}
  - {from: [Team], to: [Unit], cardinality: many_to_one}
```

| 필드 | 필수 | 뜻 |
|---|---|---|
| `api_version`, `kind` | 예 | `ontology.v1`, `link`. `links/` 아래에만 둠 |
| `name` | 예 | 소문자, 숫자, `_`. 40자 이하 |
| `description` | 예 | 비어 있지 않은 한 줄 |
| `writer` | 예 | 링크 행 전체를 쓰는 쪽 하나. 값은 속성의 `writer`와 같음 |
| `deprecated` | 아니오 | 객체 유형의 `deprecated`와 같음 |
| `ends` | 예 | 끝 조합 하나 이상 |
| `properties` | 아니오 | 링크 속성. 객체 속성에서 `writer`, `markings`, `deprecated`를 뺀 모양이고 링크의 `writer`가 함께 씀 |

- `ends` 항목의 `from`과 `to`는 객체 유형 이름의 목록, `cardinality`는 `one_to_one`, `one_to_many`, `many_to_one`, `many_to_many` 중 하나임
- `cardinality`는 항목의 유형을 모두 합쳐서 셈
  - `{from: [Alert], to: [Endpoint, Service], cardinality: many_to_one}`은 알림 하나가 엔드포인트와 서비스를 통틀어 하나만 가리킨다는 뜻
- 같은 `from`, `to` 짝은 링크 하나에서 한 번만 나옴
- 링크 표의 `from_id`, `to_id`, `source_version`, `observed_at`은 생성기(이슈 #8)가 넣으므로 정의 파일에 적지 않음

### 이름 길이

- Postgres 식별자는 기본 63바이트까지이고 넘으면 잘림: https://www.postgresql.org/docs/current/sql-syntax-lexical.html
- 가장 긴 조합이 이 안에 들도록 길이를 정함

| 이름 | 가장 긴 길이 |
|---|---|
| `obj_<유형>_history` | 4 + 47 + 8 = 59 |
| `link_<링크>_history` | 5 + 40 + 8 = 53 |
| `ontology_sync_<수집기>` | 14 + 48 = 62 |
| 속성 열 | 63 |

- 유형 이름 32자는 `Ab`가 16번 이어질 때 `_` 15개가 붙어 47자가 됨

## `schema/ontology.v1.json`

아래 내용을 그대로 파일로 둠. 프로토타입에서 컴파일하고 뒤의 예시로 검사한 본문임.

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "https://github.com/bot-loop/ontology/schema/ontology.v1.json",
  "title": "ontology.v1 객체·링크 유형 정의",
  "type": "object",
  "required": ["api_version", "kind"],
  "properties": {
    "api_version": {"const": "ontology.v1"},
    "kind": {"enum": ["object", "link"]}
  },
  "allOf": [
    {
      "if": {"required": ["kind"], "properties": {"kind": {"const": "object"}}},
      "then": {"$ref": "#/$defs/object"}
    },
    {
      "if": {"required": ["kind"], "properties": {"kind": {"const": "link"}}},
      "then": {"$ref": "#/$defs/link"}
    }
  ],
  "$defs": {
    "object": {
      "type": "object",
      "required": ["name", "description", "id_prefix", "common", "properties"],
      "additionalProperties": false,
      "properties": {
        "api_version": true,
        "kind": true,
        "name": {"$ref": "#/$defs/type_name"},
        "description": {"$ref": "#/$defs/line"},
        "deprecated": {"const": true},
        "id_prefix": {"type": "string", "pattern": "^[a-z][a-z0-9_]{0,31}$"},
        "common": {
          "type": "object",
          "required": ["writer"],
          "additionalProperties": false,
          "properties": {
            "writer": {"type": "string", "pattern": "^(source:[a-z][a-z0-9_]{0,47}|action)$"}
          }
        },
        "freshness": {
          "type": "object",
          "required": ["event_p95"],
          "additionalProperties": false,
          "properties": {
            "event_p95": {"$ref": "#/$defs/duration"},
            "reconcile": {"$ref": "#/$defs/duration"}
          }
        },
        "properties": {
          "type": "object",
          "minProperties": 1,
          "properties": {
            "id": false,
            "source_system": false,
            "source_version": false,
            "observed_at": false,
            "deleted_at": false,
            "markings": false
          },
          "patternProperties": {"^[a-z][a-z0-9_]{0,62}$": {"$ref": "#/$defs/object_property"}},
          "additionalProperties": false
        }
      }
    },
    "link": {
      "type": "object",
      "required": ["name", "description", "writer", "ends"],
      "additionalProperties": false,
      "properties": {
        "api_version": true,
        "kind": true,
        "name": {"type": "string", "pattern": "^[a-z][a-z0-9_]{0,39}$"},
        "description": {"$ref": "#/$defs/line"},
        "deprecated": {"const": true},
        "writer": {"$ref": "#/$defs/writer"},
        "ends": {
          "type": "array",
          "minItems": 1,
          "items": {
            "type": "object",
            "required": ["from", "to", "cardinality"],
            "additionalProperties": false,
            "properties": {
              "from": {"$ref": "#/$defs/type_names"},
              "to": {"$ref": "#/$defs/type_names"},
              "cardinality": {"enum": ["one_to_one", "one_to_many", "many_to_one", "many_to_many"]}
            }
          }
        },
        "properties": {
          "type": "object",
          "minProperties": 1,
          "patternProperties": {"^[a-z][a-z0-9_]{0,62}$": {"$ref": "#/$defs/link_property"}},
          "additionalProperties": false
        }
      }
    },
    "object_property": {
      "type": "object",
      "required": ["type", "writer"],
      "additionalProperties": false,
      "properties": {
        "type": {"$ref": "#/$defs/value_type"},
        "list": {"const": true},
        "values": {"$ref": "#/$defs/enum_values"},
        "description": {"$ref": "#/$defs/line"},
        "deprecated": {"const": true},
        "writer": {"$ref": "#/$defs/writer"},
        "markings": {
          "type": "array",
          "minItems": 1,
          "uniqueItems": true,
          "items": {"enum": ["security", "data:customer", "pii"]}
        }
      },
      "allOf": [{"$ref": "#/$defs/value_rules"}]
    },
    "link_property": {
      "type": "object",
      "required": ["type"],
      "additionalProperties": false,
      "properties": {
        "type": {"$ref": "#/$defs/value_type"},
        "list": {"const": true},
        "values": {"$ref": "#/$defs/enum_values"},
        "description": {"$ref": "#/$defs/line"}
      },
      "allOf": [{"$ref": "#/$defs/value_rules"}]
    },
    "value_rules": {
      "if": {"required": ["type"], "properties": {"type": {"const": "enum"}}},
      "then": {"required": ["values"]},
      "dependentSchemas": {
        "values": {"properties": {"type": {"const": "enum"}}},
        "list": {"properties": {"type": {"enum": ["string", "int", "float", "bool", "timestamp", "date", "enum"]}}}
      }
    },
    "writer": {"type": "string", "pattern": "^(source:[a-z][a-z0-9_]{0,47}|action|derived)$"},
    "type_name": {"type": "string", "maxLength": 32, "pattern": "^([A-Z][a-z0-9]+)+$"},
    "type_names": {
      "type": "array",
      "minItems": 1,
      "uniqueItems": true,
      "items": {"$ref": "#/$defs/type_name"}
    },
    "value_type": {"enum": ["string", "int", "float", "bool", "timestamp", "date", "enum", "json"]},
    "enum_values": {
      "type": "array",
      "minItems": 1,
      "uniqueItems": true,
      "items": {"type": "string", "minLength": 1}
    },
    "duration": {"type": "string", "pattern": "^[1-9][0-9]*[mhd]$"},
    "line": {"type": "string", "pattern": "^[^\\r\\n]*[^\\s][^\\r\\n]*$"}
  }
}
```

- `propertyNames`는 쓰지 않음. `jsonschema/v6` v6.0.3은 이 키워드의 오류에 복사하지 않은 위치 슬라이스를 넣어(`validator.go`의 `verr.InstanceLocation = vd.vloc`) 다른 필드 위치가 찍힘. 프로토타입에서 `/properties` 오류가 `/kind`로 나오는 것을 확인함
- 공통 속성 이름은 값이 `false`인 스키마로 막음. 불리언 스키마 규격: https://json-schema.org/draft/2020-12/json-schema-core
- `$id`는 식별자일 뿐이고 내려받지 않음

## Go 공개 인터페이스

패키지 `ontology/defs`, 파일 `defs/schema.go`.

```go
const APIVersion = "ontology.v1"

type Writer string    // "source:<수집기>", "action", "derived"
type ValueType string // "string", "int", "float", "bool", "timestamp", "date", "enum", "json"

type Common struct {
	Writer Writer `yaml:"writer"`
}

type Freshness struct {
	EventP95  string `yaml:"event_p95"`
	Reconcile string `yaml:"reconcile"` // 없으면 빈 글자
}

// Deprecated는 이 배포부터 읽지도 쓰지도 않는다는 표시. 링크 속성에서는 Deprecated, Writer, Markings가 비어 있음.
type Property struct {
	Type        ValueType `yaml:"type"`
	List        bool      `yaml:"list"`
	Values      []string  `yaml:"values"`
	Description string    `yaml:"description"`
	Writer      Writer    `yaml:"writer"`
	Markings    []string  `yaml:"markings"`
	Deprecated  bool      `yaml:"deprecated"`
}

type Object struct {
	Name        string              `yaml:"name"`
	Description string              `yaml:"description"`
	IDPrefix    string              `yaml:"id_prefix"`
	Common      Common              `yaml:"common"`
	Deprecated  bool                `yaml:"deprecated"`
	Freshness   *Freshness          `yaml:"freshness"` // 없으면 nil
	Properties  map[string]Property `yaml:"properties"` // LoadSet 뒤에는 공통 속성 여섯을 포함
}

type End struct {
	From        []string `yaml:"from"`
	To          []string `yaml:"to"`
	Cardinality string   `yaml:"cardinality"`
}

type Link struct {
	Name        string              `yaml:"name"`
	Description string              `yaml:"description"`
	Writer      Writer              `yaml:"writer"`
	Deprecated  bool                `yaml:"deprecated"`
	Ends        []End               `yaml:"ends"`
	Properties  map[string]Property `yaml:"properties"`
}

type Set struct {
	Objects map[string]Object // 키는 유형 이름
	Links   map[string]Link   // 키는 링크 이름
}

type Problem struct {
	File    string // 정의 집합 폴더 기준 경로. 예: types/finding.yaml
	Pointer string // 파일 안 위치(JSON Pointer). 파일 전체면 빈 글자
	Code    string // 「오류 코드」 표의 값
	Message string
}

func (p Problem) String() string // "<File>#<Pointer>: <Code>: <Message>"

type Problems []Problem

func (ps Problems) Error() string // 한 줄에 하나

type Validator struct{ /* 비공개 */ }

func NewValidator(schema []byte) (*Validator, error)
func (v *Validator) LoadSet(fsys fs.FS) (Set, error)

// TableName은 PullRequest를 pull_request로 바꿈. 파일 이름과 표 이름이 함께 씀.
func TableName(objectName string) string
```

### `NewValidator`

- `github.com/santhosh-tekuri/jsonschema/v6` v6.0.3으로 컴파일함: https://pkg.go.dev/github.com/santhosh-tekuri/jsonschema/v6@v6.0.3
- 로더는 어떤 주소든 오류를 돌려주는 것으로 바꿈. 라이브러리 기본 로더는 `file` 주소를 읽기 때문에 스키마가 바깥 파일에 기대는 일을 막음
- JSON이 깨졌거나 컴파일이 안 되거나 바깥 `$ref`가 있으면 오류

### `LoadSet`

1. `types/`, `links/`의 항목을 이름순으로 읽음
2. 파일마다 `yaml.v3`로 노드에 풀고, 두 번째 문서가 `io.EOF`인지 확인. 노드에서 `merge_key` 대상 키와 UTF-8이 아닌 `!!binary` 값을 거부한 뒤 `any`에 풂
3. 푼 값을 JSON으로 바꾸지 않고 스키마에 넘김. 따옴표 없는 날짜(`time.Time`)와 문자열이 아닌 키가 다른 값으로 바뀌지 않고 오류가 됨
4. 통과한 파일만 `yaml.v3`로 구조체에 풀고 폴더와 `kind`, 파일 이름과 `name`을 견줌
5. 객체 유형에 공통 속성 여섯을 채움
6. 여기까지 오류가 없을 때만 집합 검사(`duplicate_id_prefix`, `unknown_type`, `duplicate_end`)를 함. 파일 오류로 빠진 유형 때문에 `unknown_type`이 덧붙는 일을 막음

## 오류와 실패 때 동작

### 오류 코드

| 코드 | 때 | `Pointer` |
|---|---|---|
| `yaml` | YAML 문법 오류, 빈 파일, 중복 키, 문서 둘 이상 | 빈 글자 |
| `merge_key` | YAML 병합 키(`<<`)와 `!!merge` 태그를 붙인 키. 병합 키는 풀면 어느 값이 이겼는지 남지 않음. `!!merge type`처럼 태그만 붙은 키는 보통 키로 풀리지만 함께 거부함. 따옴표를 친 `"<<"`는 보통 키라서 해당하지 않음. 값에 붙인 태그는 보지 않음 | 그 키 |
| `schema/<키워드>` | JSON Schema 위반. 키워드는 라이브러리 `ErrorKind.KeywordPath()`의 첫 값(`required`, `pattern`, `type`, `enum`, `const`, `additionalProperties` 등) | 위반한 값. `required`와 `additionalProperties`는 그 객체 |
| `schema/false` | `properties`에 공통 속성 이름을 적음(`kind.FalseSchema`) | `/properties/<이름>` |
| `schema/value` | JSON에 없는 값. 따옴표 없는 날짜, 문자열이 아닌 키(`kind.InvalidJsonValue`), `.nan`과 `.inf`, UTF-8이 아닌 `!!binary` 값 | 그 값. `!!binary` 키는 문자열이 아닌 키라서 그 키를 가진 매핑 |
| `kind_mismatch` | `types/`에 `link`, `links/`에 `object` | `/kind` |
| `name_mismatch` | 파일 이름과 `name`이 다름 | `/name` |
| `unexpected_file` | `*.yaml` 일반 파일이 아닌 항목 | 빈 글자 |
| `no_types` | `types/`가 없거나 비어 있음. `File`은 `types` | 빈 글자 |
| `duplicate_id_prefix` | 앞선 유형과 `id_prefix`가 같음. 유형 이름순에서 뒤의 것에 보고 | `/id_prefix` |
| `unknown_type` | 링크 끝이 집합에 없는 유형 | `/ends/<i>/from/<j>` 또는 `/ends/<i>/to/<j>` |
| `duplicate_end` | 같은 `from`, `to` 짝이 다시 나옴 | `/ends/<i>` |

### 동작

- 정의가 잘못됐으면 `Problems`를 돌려주고 `errors.As`로 꺼낼 수 있음. 이때 `Set`은 빈 값이라 일부만 읽은 정의를 쓸 수 없음
- 첫 오류에서 멈추지 않고 파일 전체의 오류를 모음
- 스키마 오류는 `Causes`가 없는 끝 오류만 펼쳐서 보고함
- 결과는 `File`, `Pointer`, `Code`, `Message` 순으로 정렬함. 라이브러리와 Go 매핑의 순회 순서가 매번 다르기 때문
- 메시지는 한국어로 시작함. `schema/<키워드>`는 뒤에 라이브러리의 영어 설명을 붙이고, `schema/false`는 「공통 속성은 `common.writer`로만 정함」을 적음
- 파일 읽기 실패는 `Problems`에 넣지 않고 경로를 감싼 보통 오류로 바로 돌려줌
- `links/`가 없으면 링크가 없는 집합으로 봄. 경로를 잘못 준 경우는 `no_types`가 잡음

## 고칠 파일

| 파일 | 바꾸는 것 |
|---|---|
| `schema/ontology.v1.json` | 새 파일. 위 본문 그대로 |
| `defs/schema.go` | 새 파일. 위 공개 인터페이스 |
| `defs/schema_test.go` | 새 파일. 아래 테스트 |
| `testdata/defs/valid/{types,links}/*.yaml` | 통과하는 집합 하나. `finding`, `person`, `team`, `unit`, `member_of`를 포함하고 값 형식 여덟, `list`, `markings`, `freshness`, 링크 속성을 한 번 이상 씀 |
| `testdata/defs/invalid/<사례>/{types,links}/*` | 잘못된 예시. 사례마다 폴더 하나, 오류 하나 |
| `go.mod`, `go.sum` | `github.com/santhosh-tekuri/jsonschema/v6` v6.0.3과 `golang.org/x/text` 추가. 뒤의 것은 `ErrorKind.LocalizedString`이 `message.Printer`를 받아서 필요 |

- `schema.yaml`, 저장소 루트의 `*.go`, `.github/workflows/ci.yml`은 고치지 않음. CI의 `go test ./...`가 `defs`를 함께 돌림

## 테스트

### 테스트 함수

| 이름 | 확인하는 것 |
|---|---|
| `TestLoadSetValid` | `testdata/defs/valid`가 통과하고 이름, `writer`, `ends`, `freshness` 값이 파일과 같음 |
| `TestInvalidDefinitions/<사례>` | 사례마다 `Problems`가 정확히 하나이고 `File`, `Pointer`, `Code`가 표와 같음. `Set`은 빈 값 |
| `TestInvalidDefinitionsCoverFixtures` | `testdata/defs/invalid`의 폴더 이름 집합과 테스트 표의 사례 이름 집합이 같음 |
| `TestCommonPropertiesAdded` | `valid`의 객체 유형마다 공통 속성 여섯의 형식, `list`, `writer`가 맞음 |
| `TestCommonNamesReserved/<이름>` | 공통 속성 여섯을 하나씩 `properties`에 적으면 `/properties/<이름>`의 `schema/false` 하나만 나옴 |
| `TestProblemsCollectedAndSorted` | 파일 둘에 오류를 두면 모두 나오고 여러 번 돌려도 순서가 같음 |
| `TestSetChecksWaitForFiles` | 깨진 유형을 링크가 가리켜도 `unknown_type`은 나오지 않음 |
| `TestNewValidatorRejects` | 깨진 JSON, 바깥 `$ref`를 가진 스키마가 오류 |
| `TestTableName` | `Repo`→`repo`, `PullRequest`→`pull_request`, `IpBlock`→`ip_block` |

- `TestCommonPropertiesAdded`와 `TestCommonNamesReserved`는 여섯 이름을 테스트 안에 글자로 적음. 구현의 목록을 돌면 구현에서 하나를 빼도 통과함(프로토타입에서 `markings`를 빼고 확인)

### 잘못된 예시

기준 파일은 `types/repo.yaml`(`full_name` 속성 하나)이고, 링크 사례에는 `Repo`에서 `Repo`로 가는 `links/self.yaml`을 더함. `P`는 `/properties/full_name`임.

| 사례 | 잘못된 점 | 기대 위치 | 기대 코드 |
|---|---|---|---|
| `writer_missing` | 속성에 `writer` 없음 | `P` | `schema/required` |
| `writer_list` | `writer: [source:github, action]` | `P/writer` | `schema/type` |
| `writer_two_values` | `writer: 'source:github,action'` | `P/writer` | `schema/pattern` |
| `writer_unknown` | `writer: human` | `P/writer` | `schema/pattern` |
| `writer_source_unnamed` | `writer: source` | `P/writer` | `schema/pattern` |
| `writer_key_twice` | 한 속성에 `writer` 키가 두 번 | 빈 글자 | `yaml` |
| `property_twice` | `full_name`을 다른 `writer`로 두 번 적음 | 빈 글자 | `yaml` |
| `common_missing` | `common` 없음 | 빈 글자 | `schema/required` |
| `common_writer_missing` | `common: {}` | `/common` | `schema/required` |
| `common_writer_derived` | `common: {writer: derived}` | `/common/writer` | `schema/pattern` |
| `common_redeclared` | `properties`에 `id`를 적음 | `/properties/id` | `schema/false` |
| `api_version_missing` | `api_version` 없음 | 빈 글자 | `schema/required` |
| `api_version_unknown` | `ontology.v2` | `/api_version` | `schema/const` |
| `kind_missing` | `kind` 없음 | 빈 글자 | `schema/required` |
| `kind_unknown` | `kind: thing` | `/kind` | `schema/enum` |
| `kind_in_wrong_dir` | `links/repo.yaml`에 객체 정의 | `/kind` | `kind_mismatch` |
| `name_shape` | `name: repo_x` | `/name` | `schema/pattern` |
| `name_file_differs` | `types/repo.yaml`에 `name: Repos` | `/name` | `name_mismatch` |
| `field_unknown` | 최상위에 `table` | 빈 글자 | `schema/additionalProperties` |
| `property_name_shape` | `fullName` | `/properties` | `schema/additionalProperties` |
| `type_missing` | 속성에 `type` 없음 | `P` | `schema/required` |
| `type_unknown` | `type: uuid` | `P/type` | `schema/enum` |
| `enum_without_values` | `type: enum`만 있음 | `P` | `schema/required` |
| `values_without_enum` | `type: string`에 `values` | `P/type` | `schema/const` |
| `enum_value_date` | `values: [2026-01-01]` | `P/values/0` | `schema/value` |
| `json_list` | `type: json`에 `list: true` | `P/type` | `schema/enum` |
| `deprecated_false` | `deprecated: false` | `P/deprecated` | `schema/const` |
| `link_property_deprecated` | 링크 속성 `a`에 `deprecated` | `/properties/a` | `schema/additionalProperties` |
| `marking_unknown` | `markings: [secret]` | `P/markings/0` | `schema/enum` |
| `freshness_zero` | `event_p95: 0m` | `/freshness/event_p95` | `schema/pattern` |
| `merge_key` | `full_name: {<<: [{writer: action}, {writer: derived}], type: string}` | `P/<<` | `merge_key` |
| `string_not_utf8` | `values: [!!binary /w==]` | `P/values/0` | `schema/value` |
| `file_empty` | 빈 파일 | 빈 글자 | `yaml` |
| `file_two_documents` | `---`로 나눈 문서 둘 | 빈 글자 | `yaml` |
| `file_extension` | `types/x.yml` 추가 | 빈 글자 | `unexpected_file` |
| `types_missing` | `types/` 없이 `links/self.yaml`만 있음 | 빈 글자 | `no_types` |
| `id_prefix_twice` | `Other`와 `Repo`가 같은 `id_prefix` | `/id_prefix` | `duplicate_id_prefix` |
| `link_writer_missing` | 링크에 `writer` 없음 | 빈 글자 | `schema/required` |
| `link_property_writer` | 링크 속성 `a`에 `writer` | `/properties/a` | `schema/additionalProperties` |
| `link_cardinality_unknown` | `cardinality: n_to_1` | `/ends/0/cardinality` | `schema/enum` |
| `link_from_unknown` | `from: [Ghost]` | `/ends/0/from/0` | `unknown_type` |
| `link_to_unknown` | `to: [Ghost]` | `/ends/0/to/0` | `unknown_type` |
| `link_end_twice` | 같은 짝을 다른 `cardinality`로 두 번 | `/ends/1` | `duplicate_end` |

### 안전장치를 빼면 실패해야 하는 테스트

| 안전장치 | 빼는 것 | 실패해야 하는 테스트 |
|---|---|---|
| 속성마다 쓰는 쪽 하나 | `object_property`의 `required`에서 `writer` | `TestInvalidDefinitions/writer_missing` |
| 속성마다 쓰는 쪽 하나 | `$defs/writer`의 `type`과 `pattern` | `TestInvalidDefinitions/writer_list`, `writer_two_values`, `writer_unknown`, `writer_source_unnamed` |
| 속성마다 쓰는 쪽 하나 | `link`의 `required`에서 `writer` | `TestInvalidDefinitions/link_writer_missing` |
| 속성마다 쓰는 쪽 하나 | YAML 중복 키 거부(중복을 받는 파서로 바꿈) | `TestInvalidDefinitions/writer_key_twice`, `property_twice` |
| 속성마다 쓰는 쪽 하나 | `properties`의 공통 이름 `false` 여섯 | `TestCommonNamesReserved`의 여섯 전부, `TestInvalidDefinitions/common_redeclared` |
| 속성마다 쓰는 쪽 하나 | 병합 키 거부 | `TestInvalidDefinitions/merge_key`, `TestMergeKeyAndNonUTF8Forms` |
| 문자열은 UTF-8 | UTF-8 검사 | `TestInvalidDefinitions/string_not_utf8`, `TestMergeKeyAndNonUTF8Forms` |
| 공통 속성 누락 거부 | `object`의 `required`에서 `common` | `TestInvalidDefinitions/common_missing` |
| 공통 속성 누락 거부 | `common`의 `required`에서 `writer` | `TestInvalidDefinitions/common_writer_missing` |
| 공통 속성 누락 거부 | `LoadSet`이 채우는 여섯 중 하나 | `TestCommonPropertiesAdded` |

## 검증 명령

```sh
go mod tidy
test -z "$(gofmt -l .)" && go vet ./... && golangci-lint run ./...
go test ./defs/...
go test ./...                       # 기존 CLI 회귀
git diff --exit-code origin/main -- schema.yaml '*.go' ':!defs'   # 기존 코드와 스키마가 그대로인지
```

- `go test -v ./defs/...` 출력에 `SKIP`이 없어야 함

## 형식을 바꿀 때

- `ontology.v1`로 통과하던 파일은 다음 커밋의 스키마에서도 통과해야 함. 선택 필드 추가와 허용 값 추가만 `v1` 안에서 함
- 필수 필드 추가, 이름 변경, 허용 값 삭제는 `schema/ontology.v2.json`을 새로 만듦

## 기존 문서와 다른 점

| 문서 | 적힌 내용 | 이 계약 |
|---|---|---|
| `architecture.md` 「DB 역할」 | `ontology_sync_<출처>` | `<출처>` 자리에 수집기 이름을 씀. `github`, `idp`처럼 수집기와 출처가 같은 경우는 그대로임 |
| `domain-ontology.md` 「표기 규칙」 | 파생 속성은 저장하지 않거나 덮어씀 | 저장해서 덮어쓰는 것만 `derived`로 적음 |
| `architecture.md` 「경로 둘」과 `action-types.md`의 `block_ip` | 앞은 차단 항목을 수집기가 반영한다고 적고, 뒤는 액션이 `IpBlock`을 만들며 `readback_ok`까지 씀 | 속성 하나를 둘이 쓰는 정의는 이 형식으로 적을 수 없음. 이슈 #5에서 `IpBlock`과 `Mute`의 `common.writer`와 속성별 `writer`를 하나로 고르고, 이슈 #6의 검사기는 `ontology_edits`가 `writer: action`인 속성만 쓰는지 확인해야 함 |

## 확인한 것

- 위 스키마와 같은 규칙의 Go 프로토타입으로 잘못된 예시가 표의 위치와 코드로 하나씩 실패함을 확인함(Go 1.27.5, `jsonschema/v6` v6.0.3, `yaml.v3` v3.0.1). 프로토타입은 저장소에 넣지 않음
- `domain-ontology.md`의 객체 유형 24개와 링크 유형 27개를 이 형식으로 옮겨 이름, 끝, 카디널리티가 모두 받아들여짐을 확인함. 값 형식과 `writer`는 임시 값이었음
- 안전장치 표에서 YAML 파서 교체를 뺀 나머지를 프로토타입에서 하나씩 제거해 대응하는 단언이 실패함을 확인함. 공통 속성 채우기는 구현 목록을 도는 테스트로는 통과했으므로 여섯 이름을 테스트에 적도록 정함
- YAML 매핑 키의 유일성: https://yaml.org/spec/1.2.2/
- Go `embed` 패턴의 `..` 금지: https://pkg.go.dev/embed

## 확인하지 못한 것

- 유형별 `writer` 배정이 실제 출처와 맞는지. 이슈 #5와 수집기 작업에서 정함
- 이 정의로 만든 SQL이 Postgres에서 적용되는지. 이슈 #8, #9에서 확인함
- 다른 JSON Schema 구현(편집기 확장 등)이 같은 판정을 내는지 [미확인]
