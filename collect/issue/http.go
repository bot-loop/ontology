package issue

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"ontology/collect/core"
)

// maxReply는 응답 하나의 상한. 본문 64KiB인 이슈 100개가 JSON에서 늘어난 크기보다 큼.
const maxReply = 64 << 20

// digest는 이슈 본문을 받는 자리. 읽는 순간 해시만 남겨 본문이 객체, 로그, Temporal 기록으로 갈 길이 없음.
type digest string

func (d *digest) UnmarshalJSON(data []byte) error {
	var body string
	if json.Unmarshal(data, &body) != nil {
		return errors.New("본문이 글이 아님")
	}
	*d = ""
	if body != "" {
		sum := sha256.Sum256([]byte(body))
		*d = digest(hex.EncodeToString(sum[:]))
	}
	return nil
}

// statusError는 2xx가 아닌 응답. 응답의 내용은 싣지 않음.
type statusError int

func (e statusError) Error() string { return fmt.Sprintf("HTTP %d", int(e)) }

// caller는 토큰을 붙여 출처의 API를 부름.
type caller struct {
	client    *http.Client
	authorize func(token string) string // Authorization 헤더의 값
	tokenFile string
}

func newCaller(tokenFile string, authorize func(string) string) (*caller, error) {
	c := &caller{
		client: &http.Client{
			Timeout: 25 * time.Second, // 활동의 제한 1분 안에 두 번 부를 수 있음
			// 로그인 화면으로 보내는 응답을 성공으로 읽지 않음
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		authorize: authorize,
		tokenFile: tokenFile,
	}
	_, err := c.token()
	return c, err
}

// token은 부를 때마다 파일을 읽음. 교체한 토큰을 재시작 없이 씀.
func (c *caller) token() (string, error) {
	data, err := os.ReadFile(c.tokenFile)
	if err != nil {
		return "", fmt.Errorf("토큰 파일: %w", err)
	}
	token := strings.TrimSpace(string(data))
	if token == "" {
		return "", fmt.Errorf("토큰 파일 %s가 비어 있음", c.tokenFile)
	}
	return token, nil
}

// call은 응답을 reply에 읽음. body가 nil이 아니면 JSON으로 보냄.
func (c *caller) call(ctx context.Context, method, url string, body []byte, reply any) (http.Header, error) {
	token, err := c.token()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", c.authorize(token))
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "ontology-collector")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		err := error(statusError(resp.StatusCode))
		if wait := retryAfter(resp.StatusCode, resp.Header); wait > 0 {
			err = &core.RetryAfterError{Wait: wait, Err: err}
		}
		return nil, err
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxReply)).Decode(reply); err != nil {
		return nil, fmt.Errorf("응답 읽기: %w", err)
	}
	return resp.Header, nil
}

// retryAfter는 출처가 정한 대기 시간. 정하지 않았으면 0.
// 403은 권한이 없을 때도 오므로 남은 횟수가 0일 때만 속도 제한으로 봄.
func retryAfter(status int, h http.Header) time.Duration {
	wait := time.Duration(0)
	if status == http.StatusTooManyRequests {
		wait = time.Minute
	}
	if seconds, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil && h.Get("X-RateLimit-Remaining") == "0" {
		wait = max(time.Until(time.Unix(seconds, 0)), time.Second)
	}
	if after := h.Get("Retry-After"); after != "" {
		if seconds, err := strconv.Atoi(after); err == nil {
			wait = max(time.Duration(seconds)*time.Second, time.Second)
		} else if at, err := http.ParseTime(after); err == nil {
			wait = max(time.Until(at), time.Second)
		}
	}
	return wait
}
