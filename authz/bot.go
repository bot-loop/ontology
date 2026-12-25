package authz

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	_ "embed"
	"encoding/base64"
	"encoding/json/v2"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	tokenAudience = "ontology"
	tokenType     = "wltoken.v1+jwt"
	tokenMaxBytes = 4096
	tokenLifetime = 24 * time.Hour
	tokenSkew     = 30 * time.Second // iat에만 적용함

	ScopeQuery   = "query"
	ScopePropose = "propose"
)

var (
	ErrTokenUntrusted = errors.New("믿는 키로 서명한 wltoken.v1이 아님")
	ErrTokenExpired   = errors.New("만료된 봇 토큰")
	ErrTokenAudience  = errors.New("다른 대상의 봇 토큰")
	ErrTokenInvalid   = errors.New("wltoken.v1 계약에 맞지 않는 봇 토큰")
	ErrOtherBot       = errors.New("다른 봇의 토큰")
	ErrBotScope       = errors.New("봇 정의에 없는 호출")
	ErrNoRequester    = errors.New("예약 실행이 아닌데 요청자가 없는 봇 토큰")
)

// botMarkings는 봇 정의의 data_scope가 허용하는 역할 표지. 여기 없는 표지(pii)와 모르는 data_scope는 통과하지 못함.
var botMarkings = map[string][]string{
	"internal": {"security"},
	"customer": {"data:customer", "security"},
}

// Claims는 검증한 wltoken.v1의 claim. 원본은 bot-runtime의 schema/wltoken.v1.json.
type Claims struct {
	Issuer     string   `json:"iss"`
	Audience   []string `json:"aud"`
	Subject    string   `json:"sub"` // bot:<id>
	IssuedAt   int64    `json:"iat"`
	ExpiresAt  int64    `json:"exp"`
	ID         string   `json:"jti"`
	BotVersion string   `json:"bot_version"`
	TraceID    string   `json:"trace_id"`
	Trigger    string   `json:"trigger"`
	OnBehalfOf string   `json:"on_behalf_of,omitempty"`
	ActChain   []string `json:"act_chain"`
	Owner      string   `json:"owner"`
	DataScope  string   `json:"data_scope"`
	Scope      string   `json:"scope"`
	Queries    []string `json:"queries,omitempty"`
	Actions    []string `json:"actions,omitempty"`
	ApprovalID string   `json:"approval_id,omitempty"` // 승인 뒤 실행에만 있음
}

// CheckBot은 botID의 실행에서 온 토큰인지 봄.
func (c Claims) CheckBot(botID string) error {
	if c.Subject != "bot:"+botID {
		return ErrOtherBot
	}
	return nil
}

// allows는 봇 정의가 허용한 저장된 질의나 액션인지 봄.
func (c Claims) allows(scope, name string) bool {
	switch {
	case scope == ScopeQuery && c.Scope == ScopeQuery:
		return slices.Contains(c.Queries, name)
	case scope == ScopePropose && c.Scope == ScopePropose:
		return slices.Contains(c.Actions, name)
	}
	return false
}

// Bots는 봇 토큰을 검증하고 봇 정의의 범위와 요청자 권한의 교집합으로 객체를 읽게 함.
type Bots struct {
	decider *Decider
	keys    map[string]*ecdsa.PublicKey // kid가 키
	sites   []string
	now     func() time.Time
}

// NewBots의 publicKeys는 PUBLIC KEY 블록을 이어 붙인 PEM. 키를 바꾸는 동안에는 둘을 적음.
// sites는 Person의 도구 ID가 가리키는 slack:<팀>과 jira:<사이트>. 다른 곳의 계정은 요청자로 받지 않음.
func NewBots(decider *Decider, publicKeys []byte, sites []string) (*Bots, error) {
	keys, err := readPublicKeys(publicKeys)
	if err != nil {
		return nil, err
	}
	for _, site := range sites {
		tool, name, _ := strings.Cut(site, ":")
		if (tool != "slack" && tool != "jira") || name == "" || strings.Contains(name, "/") {
			return nil, fmt.Errorf("slack:<팀>이나 jira:<사이트>가 아님: %q", site)
		}
	}
	return &Bots{decider, keys, slices.Clone(sites), time.Now}, nil
}

// As는 토큰을 검증하고 주체를 정한 트랜잭션에서 f를 실행함. scope와 name은 봇이 부른 저장된 질의나 제안할 액션.
// 주체는 요청자가 있으면 그 Person, 예약 실행이면 소유 팀. 어느 오류든 f를 부르지 않음.
func (b *Bots) As(ctx context.Context, token, scope, name string, f func(pgx.Tx, Subject, Claims) error) error {
	c, err := verifyToken(b.keys, token, b.now())
	if err != nil {
		return err
	}
	if !c.allows(scope, name) {
		return ErrBotScope
	}
	subject, err := b.subject(ctx, c)
	if err != nil {
		return err
	}
	return b.decider.as(ctx, subject, botMarkings[c.DataScope], func(tx pgx.Tx, s Subject) error {
		s.bot = true
		return f(tx, s, c)
	})
}

// subject는 읽기 권한의 기준이 되는 사람이나 팀. 요청자가 없으면 예약 실행만 받음.
func (b *Bots) subject(ctx context.Context, c Claims) (string, error) {
	switch {
	case c.OnBehalfOf != "":
		return b.person(ctx, c.OnBehalfOf)
	case c.Trigger == "schedule":
		return "team:" + c.Owner, nil
	default:
		return "", ErrNoRequester
	}
}

// person은 slack:<팀>/<사용자>, github:<login>, jira:<사이트>/<accountId>의 Person. 없거나 둘 이상이면 ErrUnknownSubject.
func (b *Bots) person(ctx context.Context, account string) (string, error) {
	tool, id, _ := strings.Cut(account, ":")
	if tool == "github" {
		id = strings.ToLower(id)
	} else {
		site, user, _ := strings.Cut(account, "/")
		if !slices.Contains(b.sites, site) {
			return "", ErrUnknownSubject
		}
		id = user
	}
	var person string
	err := b.decider.db.QueryRow(ctx, "SELECT person FROM people_by_account($1, $2)", tool, []string{id}).Scan(&person)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrUnknownSubject
	}
	return person, err
}

// verifyToken은 토큰의 서명, 만료, 대상, 형식을 확인함. 오류에는 토큰의 글자와 claim 값을 넣지 않음.
func verifyToken(keys map[string]*ecdsa.PublicKey, token string, now time.Time) (Claims, error) {
	if len(token) > tokenMaxBytes {
		return Claims{}, fmt.Errorf("%w: %d바이트를 넘음", ErrTokenInvalid, tokenMaxBytes)
	}
	parser := jwt.NewParser(
		jwt.WithValidMethods([]string{jwt.SigningMethodES256.Alg()}),
		jwt.WithAudience(tokenAudience),
		jwt.WithTimeFunc(func() time.Time { return now }),
		jwt.WithStrictDecoding(),
	)
	_, err := parser.Parse(token, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		key, known := keys[kid]
		_, critical := t.Header["crit"] // 파서는 crit를 확인하지 않음
		if t.Header["typ"] != tokenType || critical || !known {
			return nil, ErrTokenUntrusted
		}
		return key, nil
	})
	switch {
	case err == nil:
	case errors.Is(err, jwt.ErrTokenUnverifiable), errors.Is(err, jwt.ErrTokenSignatureInvalid):
		return Claims{}, ErrTokenUntrusted
	case errors.Is(err, jwt.ErrTokenExpired):
		return Claims{}, ErrTokenExpired
	case errors.Is(err, jwt.ErrTokenInvalidAudience):
		return Claims{}, ErrTokenAudience
	default:
		return Claims{}, fmt.Errorf("%w: JWT로 읽을 수 없거나 시각과 대상 claim이 틀림", ErrTokenInvalid)
	}
	data, err := parser.DecodeSegment(strings.Split(token, ".")[1])
	if err != nil {
		return Claims{}, fmt.Errorf("%w: JWT로 읽을 수 없음", ErrTokenInvalid)
	}
	c, err := readClaims(data)
	if err != nil {
		return Claims{}, err
	}
	if time.Unix(c.IssuedAt, 0).After(now.Add(tokenSkew)) {
		return Claims{}, fmt.Errorf("%w: iat가 30초 넘게 늦음", ErrTokenInvalid)
	}
	return c, nil
}

//go:embed wltoken.v1.json
var tokenSchema []byte

var compiledToken = sync.OnceValues(func() (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(tokenSchema))
	if err != nil {
		return nil, err
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource("wltoken.v1.json", doc); err != nil {
		return nil, err
	}
	return compiler.Compile("wltoken.v1.json")
})

func readClaims(data []byte) (Claims, error) {
	schema, err := compiledToken()
	if err != nil {
		return Claims{}, err
	}
	var c Claims
	if err := json.Unmarshal(data, &c); err != nil {
		return Claims{}, fmt.Errorf("%w: claim을 읽을 수 없음", ErrTokenInvalid)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil || schema.Validate(doc) != nil {
		return Claims{}, fmt.Errorf("%w: 스키마 위반", ErrTokenInvalid)
	}
	if err := c.check(); err != nil {
		return Claims{}, err
	}
	return c, nil
}

// check는 스키마로 볼 수 없는 것을 봄. act_chain은 요청자, 부른 봇들, 이 봇의 순서.
func (c Claims) check() error {
	isPerson := func(actor string) bool { return !strings.HasPrefix(actor, "bot:") }
	first, rest := c.ActChain[0], c.ActChain[1:]
	lifetime := c.ExpiresAt - c.IssuedAt // Duration으로 바꾸면 먼 exp가 넘침
	switch {
	case c.ActChain[len(rest)] != c.Subject:
		return fmt.Errorf("%w: act_chain의 끝이 sub와 다름", ErrTokenInvalid)
	case c.OnBehalfOf != "" && first != c.OnBehalfOf, c.OnBehalfOf == "" && isPerson(first):
		return fmt.Errorf("%w: act_chain의 처음이 on_behalf_of와 맞지 않음", ErrTokenInvalid)
	case slices.ContainsFunc(rest, isPerson):
		return fmt.Errorf("%w: act_chain의 중간에 사람이 있음", ErrTokenInvalid)
	case lifetime <= 0 || lifetime > int64(tokenLifetime/time.Second):
		return fmt.Errorf("%w: 유효 시간이 0초 이하이거나 24시간을 넘음", ErrTokenInvalid)
	}
	return nil
}

// readPublicKeys는 PUBLIC KEY 블록을 이어 붙인 PEM을 kid별 키로 읽음.
func readPublicKeys(data []byte) (map[string]*ecdsa.PublicKey, error) {
	const begin = "-----BEGIN "
	keys := map[string]*ecdsa.PublicKey{}
	for rest := bytes.TrimSpace(data); len(rest) > 0; {
		// pem.Decode는 블록 밖의 글자와 깨진 블록을 말없이 건너뜀
		block, after := pem.Decode(rest)
		if block == nil || !bytes.HasPrefix(rest, []byte(begin)) || bytes.Count(rest[:len(rest)-len(after)], []byte(begin)) != 1 {
			return nil, errors.New("봇 토큰의 공개 키 파일에 깨진 블록이나 PEM이 아닌 글자가 있음")
		}
		var key *ecdsa.PublicKey
		if parsed, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil && block.Type == "PUBLIC KEY" {
			key, _ = parsed.(*ecdsa.PublicKey)
		}
		if key == nil || key.Curve != elliptic.P256() {
			return nil, errors.New("봇 토큰의 공개 키 파일에 P-256의 PUBLIC KEY가 아닌 블록이 있음")
		}
		kid, err := keyID(key)
		if err != nil {
			return nil, err
		}
		keys[kid] = key
		rest = bytes.TrimSpace(after)
	}
	if len(keys) == 0 {
		return nil, errors.New("봇 토큰의 공개 키가 없음")
	}
	return keys, nil
}

// keyID는 P-256 공개 키의 RFC 7638 지문.
func keyID(key *ecdsa.PublicKey) (string, error) {
	point, err := key.Bytes() // 0x04, x 32바이트, y 32바이트
	if err != nil {
		return "", fmt.Errorf("봇 토큰의 공개 키: %w", err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	sum := sha256.Sum256([]byte(`{"crv":"P-256","kty":"EC","x":"` + encode(point[1:33]) + `","y":"` + encode(point[33:]) + `"}`))
	return encode(sum[:]), nil
}
