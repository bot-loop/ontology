package authz

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"encoding/pem"
	"errors"
	"maps"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
)

const vectorsPath = "testdata/wltoken.vectors.json"

type tokenVectors struct {
	Audience string `json:"audience"`
	Keys     []struct {
		Name       string `json:"name"`
		KID        string `json:"kid"`
		PublicKey  string `json:"public_key"`
		PrivateKey string `json:"private_key"` // RFC에 실린 시험 키
	} `json:"keys"`
	Vectors []struct {
		Name    string         `json:"name"`
		Token   string         `json:"token"`
		Now     int64          `json:"now"`
		Trusted []string       `json:"trusted"`
		Bot     string         `json:"bot"`
		Expect  string         `json:"expect"`
		Claims  map[string]any `json:"claims"`
	} `json:"vectors"`
}

func readVectors(t *testing.T) tokenVectors {
	t.Helper()
	data, err := os.ReadFile(vectorsPath)
	if err != nil {
		t.Fatal(err)
	}
	var file tokenVectors
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Keys) == 0 || len(file.Vectors) == 0 {
		t.Fatal("벡터가 비어 있음")
	}
	return file
}

// 두 파일은 bot-runtime의 커밋 cb3790a8b68aa2cbeb216df9159743666bb5a5db에서 그대로 복사함.
func TestBotTokenContractIsPinned(t *testing.T) {
	for path, want := range map[string]string{
		"wltoken.v1.json": "4720eccf02232a3bdf7135c01383247e598bbb3871c7a9e2d5e3ad2144be46f6",
		vectorsPath:       "6b3e03ed1851066cfe10444be748bc9bf1aeba1a16e25bbc665df5c3758bab96",
	} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != want {
			t.Errorf("%s의 SHA-256 %x, 기대값 %s", path, sum, want)
		}
	}
}

func TestBotTokenVectors(t *testing.T) {
	file := readVectors(t)
	if file.Audience != tokenAudience {
		t.Fatalf("벡터의 대상 %q", file.Audience)
	}
	public := map[string]string{}
	for _, key := range file.Keys {
		public[key.Name] = key.PublicKey
		if keys, err := readPublicKeys([]byte(key.PublicKey)); err != nil || keys[key.KID] == nil {
			t.Errorf("%s: kid %s가 없음, 오류 %v", key.Name, key.KID, err)
		}
	}
	outcomes := map[string]error{"ok": nil, "untrusted": ErrTokenUntrusted, "expired": ErrTokenExpired,
		"audience": ErrTokenAudience, "other_bot": ErrOtherBot, "invalid": ErrTokenInvalid}
	for _, v := range file.Vectors {
		t.Run(v.Name, func(t *testing.T) {
			want, known := outcomes[v.Expect]
			if !known {
				t.Fatalf("모르는 expect %q", v.Expect)
			}
			var trusted strings.Builder
			for _, name := range v.Trusted {
				trusted.WriteString(public[name])
			}
			keys, err := readPublicKeys([]byte(trusted.String()))
			if err != nil {
				t.Fatal(err)
			}
			c, err := verifyToken(keys, v.Token, time.Unix(v.Now, 0))
			if err != nil && !reflect.DeepEqual(c, Claims{}) {
				t.Errorf("오류인데 claim이 있음: %+v", c)
			}
			if err == nil && v.Bot != "" {
				err = c.CheckBot(v.Bot)
			}
			if !errors.Is(err, want) {
				t.Fatalf("오류 %v, 기대값 %v", err, want)
			}
			if want != nil {
				return
			}
			data, err := json.Marshal(c)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, v.Claims) {
				t.Errorf("claim %v, 기대값 %v", got, v.Claims)
			}
		})
	}
}

// issued는 signToken이 만든 토큰의 iat. 30초 뒤를 지금으로 봄.
var issued = time.Unix(1_798_000_400, 0)

// signToken은 사람 요청의 질의 토큰에서 change의 claim을 바꾸고 첫째 시험 키로 서명함. nil이면 그 claim을 뺌.
func signToken(t *testing.T, change map[string]any) string {
	t.Helper()
	claims := jwt.MapClaims{
		"iss": "bot-runtime", "aud": []string{tokenAudience}, "sub": "bot:doc-answer",
		"iat": issued.Unix(), "exp": issued.Unix() + 120, "jti": "EXAMPLEEXAMPLEEXAMPLEEXAMP",
		"bot_version": "0123456789abcdef", "trace_id": "0af7651916cd43dd8448eb211c80319c",
		"trigger": "human", "on_behalf_of": "slack:T1/U1", "act_chain": []string{"slack:T1/U1", "bot:doc-answer"},
		"owner": "docs-team", "data_scope": "internal", "scope": ScopeQuery, "queries": []string{"open_issues"},
	}
	maps.Copy(claims, change)
	maps.DeleteFunc(claims, func(_ string, value any) bool { return value == nil })
	key := readVectors(t).Keys[0]
	der, err := base64.StdEncoding.DecodeString(key.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		t.Fatal(err)
	}
	token := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	token.Header["typ"], token.Header["kid"] = tokenType, key.KID
	compact, err := token.SignedString(private.(*ecdsa.PrivateKey))
	if err != nil {
		t.Fatal(err)
	}
	return compact
}

func newBots(t *testing.T, d *Decider) *Bots {
	t.Helper()
	b, err := NewBots(d, []byte(readVectors(t).Keys[0].PublicKey), []string{"slack:T1", "jira:example.atlassian.net"})
	if err != nil {
		t.Fatal(err)
	}
	b.now = func() time.Time { return issued.Add(30 * time.Second) }
	return b
}

// 요청자가 없는 실행. schedule만 소유 팀의 권한을 가짐.
func withoutRequester(trigger string) map[string]any {
	return map[string]any{"trigger": trigger, "on_behalf_of": nil, "act_chain": []string{"bot:doc-answer"}}
}

// DB에 닿기 전에 거부하므로 Decider가 없어도 됨.
func TestBotRefusedBeforeDatabase(t *testing.T) {
	propose := map[string]any{"scope": ScopePropose, "queries": nil, "actions": []string{"create_issue"}}
	for name, c := range map[string]struct {
		change      map[string]any
		scope, call string
		want        error
	}{
		"요청자 없는 사람 트리거":     {withoutRequester("human"), ScopeQuery, "open_issues", ErrTokenInvalid},
		"요청자 없는 끼어들기":       {withoutRequester("interject"), ScopeQuery, "open_issues", ErrNoRequester},
		"요청자 없이 봇이 부름":      {withoutRequester("bot"), ScopeQuery, "open_issues", ErrNoRequester},
		"정의에 없는 질의":         {nil, ScopeQuery, "all_people", ErrBotScope},
		"빈 질의 이름":           {nil, ScopeQuery, "", ErrBotScope},
		"질의 토큰으로 제안":        {nil, ScopePropose, "open_issues", ErrBotScope},
		"제안 토큰으로 질의":        {propose, ScopeQuery, "create_issue", ErrBotScope},
		"정의에 없는 액션":         {propose, ScopePropose, "block_ip", ErrBotScope},
		"모르는 범위":            {nil, "approve", "open_issues", ErrBotScope},
		"다른 Slack 팀의 사용자":   {map[string]any{"on_behalf_of": "slack:T2/U1", "act_chain": []string{"slack:T2/U1", "bot:doc-answer"}}, ScopeQuery, "open_issues", ErrUnknownSubject},
		"팀이 없는 Slack 계정":    {map[string]any{"on_behalf_of": "slack:U1", "act_chain": []string{"slack:U1", "bot:doc-answer"}}, ScopeQuery, "open_issues", ErrUnknownSubject},
		"다른 Jira 사이트의 사용자":  {map[string]any{"on_behalf_of": "jira:other.example/1", "act_chain": []string{"jira:other.example/1", "bot:doc-answer"}}, ScopeQuery, "open_issues", ErrUnknownSubject},
		"만료":                {map[string]any{"iat": issued.Unix() - 200, "exp": issued.Unix() + 30}, ScopeQuery, "open_issues", ErrTokenExpired},
		"24시간을 한참 넘는 유효 시간": {map[string]any{"exp": 253402300799}, ScopeQuery, "open_issues", ErrTokenInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			err := newBots(t, nil).As(t.Context(), signToken(t, c.change), c.scope, c.call, func(pgx.Tx, Subject, Claims) error {
				t.Error("거부할 요청을 실행함")
				return nil
			})
			if !errors.Is(err, c.want) {
				t.Errorf("오류 %v, 기대값 %v", err, c.want)
			}
		})
	}
}

// 오류는 로그에 남으므로 토큰의 글자와 claim 값이 없어야 함.
func TestBotTokenErrorHidesValue(t *testing.T) {
	for name, token := range map[string]string{
		"JWT가 아님":  "secret-value",
		"JSON이 아님": base64.RawURLEncoding.EncodeToString([]byte("secret-value")) + ".e30.AA",
		"형식 위반":    signToken(t, map[string]any{"owner": "secret-value!"}),
		"다른 형":     signToken(t, map[string]any{"act_chain": "secret-value"}),
		"사슬 위반":    signToken(t, map[string]any{"act_chain": []string{"slack:T1/secret-value", "bot:doc-answer"}}),
	} {
		_, err := verifyToken(newBots(t, nil).keys, token, issued)
		if !errors.Is(err, ErrTokenInvalid) || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "'s'") {
			t.Errorf("%s: 오류 %v", name, err)
		}
	}
}

func TestNewBotsRejectsBadSettings(t *testing.T) {
	file := readVectors(t)
	good, other := file.Keys[0].PublicKey, file.Keys[1].PublicKey
	wide, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&wide.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	p384 := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	for name, keys := range map[string]string{
		"빈 파일":        " \n",
		"블록 앞의 글자":    "x\n" + good,
		"블록 뒤의 글자":    good + "x",
		"깨진 블록이 앞에":   strings.Replace(good, "END", "EMD", 1) + other,
		"깨진 블록이 뒤에":   good + strings.Replace(other, "END", "EMD", 1),
		"다른 종류의 블록":   strings.ReplaceAll(good, "PUBLIC KEY", "CERTIFICATE"),
		"P-256이 아닌 키": good + p384,
	} {
		if b, err := NewBots(nil, []byte(keys), nil); err == nil || b != nil {
			t.Errorf("%s: 오류 %v", name, err)
		}
	}
	if b, err := NewBots(nil, []byte(good+"\n"+other), nil); err != nil || len(b.keys) != 2 {
		t.Errorf("키 둘: 오류 %v", err)
	}
	for _, site := range []string{"", "T1", "slack:", "github:x", "slack:T1/U1"} {
		if _, err := NewBots(nil, []byte(good), []string{site}); err == nil {
			t.Errorf("sites %q를 받음", site)
		}
	}
}
