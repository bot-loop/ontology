package github

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"ontology/collect/core"
)

const (
	maxBody       = 16 << 20
	secondaryWait = time.Minute // 2차 제한에 Retry-After가 없을 때 GitHub 문서가 정한 최소 시간
)

// GitHub은 자원마다 한도를 따로 셈.
const (
	resourceApp     = "app"     // 설치 토큰 발급
	resourceREST    = "core"    // REST
	resourceGraphQL = "graphql" // GraphQL
	resourceAll     = ""        // 2차 제한은 자원을 가리지 않음
)

// required는 수집에 쓰는 권한. 하나라도 없으면 일부 값이 빈 채로 저장될 수 있어 읽기를 시작하지 않음.
var required = []string{"actions", "checks", "contents", "issues", "metadata", "pull_requests"}

// client는 GitHub App 설치의 읽기 전용 토큰으로 API를 부름.
type client struct {
	http         *http.Client
	api          string
	appID        string
	installation string
	key          *rsa.PrivateKey

	tokens  sync.Mutex // 토큰을 한 번에 하나만 발급함
	token   string
	expires time.Time

	limits  sync.Mutex
	blocked map[string]time.Time // 자원마다 다시 부를 수 있는 시각
}

// statusError는 속도 제한이 아닌 실패 응답. 응답의 문구에는 저장소 이름이 들어갈 수 있어 옮기지 않음.
type statusError struct {
	code    int
	request string // GitHub 지원에 물을 때 쓰는 요청 ID
}

func (e *statusError) Error() string {
	return fmt.Sprintf("GitHub 응답 %d, 요청 %s", e.code, e.request)
}

func hasStatus(err error, code int) bool {
	var status *statusError
	return errors.As(err, &status) && status.code == code
}

func parseKey(data []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("GitHub App 개인 키가 PEM이 아님")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("GitHub App 개인 키를 읽지 못함")
	}
	private, ok := key.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("GitHub App 개인 키가 RSA가 아님")
	}
	return private, nil
}

// jwt는 토큰 발급에만 쓰는 App의 서명. 시계가 조금 달라도 받도록 발급 시각을 1분 앞당김.
func (c *client) jwt(now time.Time) (string, error) {
	claims, err := json.Marshal(map[string]any{"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(9 * time.Minute).Unix(), "iss": c.appID})
	if err != nil {
		return "", err
	}
	encode := base64.RawURLEncoding.EncodeToString
	body := encode([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + encode(claims)
	digest := sha256.Sum256([]byte(body))
	signature, err := rsa.SignPKCS1v15(rand.Reader, c.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return body + "." + encode(signature), nil
}

// bearer는 설치 토큰. 발급할 때마다 설치의 권한이 모두 읽기인지 봄.
func (c *client) bearer(ctx context.Context) (string, error) {
	c.tokens.Lock()
	defer c.tokens.Unlock()
	if time.Until(c.expires) > 5*time.Minute {
		return c.token, nil
	}
	jwt, err := c.jwt(time.Now())
	if err != nil {
		return "", err
	}
	var minted struct {
		Token       string            `json:"token"`
		ExpiresAt   time.Time         `json:"expires_at"`
		Permissions map[string]string `json:"permissions"`
	}
	// permissions를 줄여서 요청하면 App에 쓰기 권한이 있어도 응답에 나오지 않아 그대로 받음
	if _, err := c.send(ctx, resourceApp, http.MethodPost, c.api+"/app/installations/"+c.installation+"/access_tokens", jwt, nil, &minted); err != nil {
		return "", fmt.Errorf("설치 토큰 발급: %w", err)
	}
	if err := readOnly(minted.Permissions); err != nil {
		return "", err
	}
	c.token, c.expires = minted.Token, minted.ExpiresAt
	return c.token, nil
}

// readOnly는 읽기 말고 다른 권한이 있거나 필요한 권한이 없는 설치를 거부함.
func readOnly(permissions map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(permissions)) {
		if permissions[name] != "read" {
			return fmt.Errorf("GitHub App 설치에 읽기가 아닌 권한이 있음: %s=%s. 수집기에는 읽기 전용 App을 씀", name, permissions[name])
		}
	}
	for _, name := range required {
		if permissions[name] == "" {
			return fmt.Errorf("GitHub App 설치에 %s 읽기 권한이 없음", name)
		}
	}
	return nil
}

// call은 설치 토큰으로 부름.
func (c *client) call(ctx context.Context, resource, method, url string, body, out any) (http.Header, error) {
	token, err := c.bearer(ctx)
	if err != nil {
		return nil, err
	}
	header, err := c.send(ctx, resource, method, url, token, body, out)
	if hasStatus(err, http.StatusUnauthorized) { // 만료 전에 폐기된 토큰. 다음 시도에서 새로 발급함
		c.tokens.Lock()
		if c.token == token {
			c.expires = time.Time{}
		}
		c.tokens.Unlock()
	}
	return header, err
}

func (c *client) send(ctx context.Context, resource, method, url, bearer string, body, out any) (http.Header, error) {
	if err := c.waiting(resource); err != nil {
		return nil, err
	}
	var content io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		content = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, content)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("User-Agent", "ontology-collector")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxBody {
		return nil, fmt.Errorf("GitHub 응답이 %d바이트를 넘음", maxBody)
	}
	if err := c.limited(resource, resp, data); err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, &statusError{resp.StatusCode, resp.Header.Get("X-GitHub-Request-Id")}
	}
	if err := json.Unmarshal(data, out); err != nil {
		return nil, fmt.Errorf("GitHub 응답 읽기: %w", err)
	}
	return resp.Header, nil
}

// waiting은 제한이 풀리기 전이면 GitHub을 부르지 않고 기다릴 시간을 돌려줌.
// 제한 중에 계속 부르면 GitHub이 App을 막을 수 있음.
func (c *client) waiting(resource string) error {
	c.limits.Lock()
	defer c.limits.Unlock()
	wait := max(time.Until(c.blocked[resourceAll]), time.Until(c.blocked[resource]))
	if wait <= 0 {
		return nil
	}
	return &core.RetryAfterError{Wait: wait, Err: errors.New("GitHub 속도 제한이 풀리기를 기다림")}
}

// limited는 응답에서 속도 제한을 읽어 적어 두고, 제한 때문에 실패한 응답이면 오류를 돌려줌.
// GraphQL은 제한에 걸려도 200으로 답하고 본문의 errors에 적음.
func (c *client) limited(resource string, resp *http.Response, data []byte) error {
	var body struct {
		Message string
		Errors  []struct{ Type, Message string }
	}
	_ = json.Unmarshal(data, &body) // 프록시의 HTML 응답 등. 상태 코드와 헤더로 판단함
	refused := resp.StatusCode == http.StatusTooManyRequests ||
		resp.StatusCode == http.StatusForbidden && limitMessage(body.Message)
	for _, e := range body.Errors {
		refused = refused || strings.HasPrefix(e.Type, "RATE_LIMIT") || limitMessage(e.Message)
	}

	scope, wait := resourceAll, secondaryWait
	seconds, err := strconv.Atoi(resp.Header.Get("Retry-After"))
	switch {
	case err == nil && (refused || resp.StatusCode/100 != 2): // 점검 중인 503도 이 헤더로 때를 알림
		refused, wait = true, time.Duration(seconds)*time.Second
	case resp.Header.Get("X-RateLimit-Remaining") == "0":
		refused = refused || resp.StatusCode == http.StatusForbidden
		scope, wait = resource, untilReset(resp.Header)
	case !refused:
		return nil
	}

	c.limits.Lock()
	defer c.limits.Unlock()
	if until := time.Now().Add(wait); until.After(c.blocked[scope]) {
		c.blocked[scope] = until
	}
	if !refused {
		return nil // 마지막 한 번이 성공함. 다음 호출부터 기다림
	}
	return &core.RetryAfterError{Wait: wait, Err: fmt.Errorf("GitHub 속도 제한: 응답 %d", resp.StatusCode)}
}

func limitMessage(message string) bool {
	return strings.Contains(strings.ToLower(message), "rate limit")
}

// untilReset은 한도가 다시 차기까지의 시간. 이 서버의 시계가 틀려도 되도록 응답의 Date와 비교함.
func untilReset(h http.Header) time.Duration {
	reset, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64)
	if err != nil {
		return secondaryWait
	}
	now, err := http.ParseTime(h.Get("Date"))
	if err != nil {
		now = time.Now()
	}
	return max(time.Unix(reset, 0).Sub(now), 0) + time.Second
}

// graphql은 질의 하나를 부름. 대상이 없으면 core.ErrGone.
func (c *client) graphql(ctx context.Context, query string, variables map[string]any, out any) error {
	var answer struct {
		Data   json.RawMessage
		Errors []struct {
			Type string
			Path []any
		}
	}
	_, err := c.call(ctx, resourceGraphQL, http.MethodPost, c.api+"/graphql", map[string]any{"query": query, "variables": variables}, &answer)
	if err != nil {
		return err
	}
	for _, e := range answer.Errors {
		if e.Type == "NOT_FOUND" && (slices.Equal(e.Path, []any{"node"}) || slices.Equal(e.Path, []any{"node", "pullRequest"})) {
			return core.ErrGone
		}
	}
	if len(answer.Errors) > 0 {
		return fmt.Errorf("GitHub GraphQL 오류 %q, 자리 %v", answer.Errors[0].Type, answer.Errors[0].Path)
	}
	return json.Unmarshal(answer.Data, out)
}

var nextLink = regexp.MustCompile(`<([^>]+)>; rel="next"`)

// pages는 REST 목록을 끝까지 읽음. 오류가 나면 그 자리에서 멈춤.
func pages[T any](ctx context.Context, c *client, path string, visit func(T) error) error {
	for url := c.api + path; url != ""; {
		if !strings.HasPrefix(url, c.api+"/") { // 토큰을 다른 서버로 보내지 않음
			return errors.New("GitHub 목록의 다음 쪽이 다른 주소를 가리킴")
		}
		var page T
		header, err := c.call(ctx, resourceREST, http.MethodGet, url, nil, &page)
		if err != nil {
			return err
		}
		if err := visit(page); err != nil {
			return err
		}
		url = ""
		if next := nextLink.FindStringSubmatch(header.Get("Link")); next != nil {
			url = next[1]
		}
	}
	return nil
}
