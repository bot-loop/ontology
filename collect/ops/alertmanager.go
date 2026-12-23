package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"ontology/collect/core"
)

const maxAlertsBody = 64 << 20

// Alertmanager는 Prometheus Alertmanager API v2의 어댑터. 읽기만 함.
type Alertmanager struct {
	alerts             string // GET할 주소
	tokenFile          string
	secLabel, secValue string
	client             *http.Client
}

// NewAlertmanager의 security는 security 표지를 붙일 알림의 매처(라벨=값). tokenFile이 비면 인증 없이 부름.
func NewAlertmanager(base, tokenFile, security string) (*Alertmanager, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("알림 관리자의 주소는 https://<호스트>[:포트] 모양이어야 함")
	}
	if ip := net.ParseIP(u.Hostname()); tokenFile != "" && u.Scheme == "http" && (ip == nil || !ip.IsLoopback()) {
		return nil, errors.New("토큰은 https나 127.0.0.1로만 보냄")
	}
	label, value, _ := strings.Cut(security, "=")
	if label == "" || value == "" {
		return nil, errors.New("보안 알림의 매처는 <라벨>=<값>이어야 함")
	}
	return &Alertmanager{u.JoinPath("api/v2/alerts").String(), tokenFile, label, value, &http.Client{Timeout: 30 * time.Second}}, nil
}

// Changed는 웹훅 본문(version 4)에 든 알림. 울림과 해소가 같은 모양으로 옴.
func (a *Alertmanager) Changed(e core.Event) ([]string, error) {
	if e.Source != "alertmanager" {
		return nil, nil
	}
	var body struct {
		Alerts []struct {
			Fingerprint string    `json:"fingerprint"`
			StartsAt    time.Time `json:"startsAt"`
		} `json:"alerts"`
	}
	if err := json.Unmarshal(e.Body, &body); err != nil {
		return nil, fmt.Errorf("알림 관리자의 웹훅: %w", err)
	}
	if len(body.Alerts) == 0 {
		return nil, errors.New("알림 관리자의 웹훅에 알림이 없음")
	}
	keys := make([]string, len(body.Alerts))
	for i, alert := range body.Alerts {
		if alert.Fingerprint == "" || alert.StartsAt.IsZero() {
			return nil, errors.New("알림 관리자의 웹훅에 지문이나 울린 시각이 없음")
		}
		keys[i] = alertKey(alert.Fingerprint, alert.StartsAt)
	}
	return keys, nil
}

// Get은 목록에서 찾음. 하나만 읽는 API가 없음.
func (a *Alertmanager) Get(ctx context.Context, key string) (core.Snapshot, error) {
	alerts, err := a.List(ctx, time.Time{})
	if err != nil {
		return core.Snapshot{}, err
	}
	snap, ok := alerts[key]
	if !ok {
		return core.Snapshot{}, core.ErrGone
	}
	return snap, nil
}

// List는 울리는 알림 전부. 음소거하거나 억제한 알림도 들어 있음.
func (a *Alertmanager) List(ctx context.Context, _ time.Time) (map[string]core.Snapshot, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.alerts, nil)
	if err != nil {
		return nil, err
	}
	if a.tokenFile != "" {
		token, err := os.ReadFile(a.tokenFile)
		if err != nil {
			return nil, fmt.Errorf("알림 관리자의 토큰: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	}
	res, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		err := fmt.Errorf("알림 관리자의 응답 %d", res.StatusCode)
		if seconds, bad := strconv.Atoi(res.Header.Get("Retry-After")); bad == nil && seconds > 0 {
			return nil, &core.RetryAfterError{Wait: time.Duration(seconds) * time.Second, Err: err}
		}
		return nil, err
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxAlertsBody+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxAlertsBody {
		return nil, fmt.Errorf("알림 관리자의 응답이 %d바이트를 넘음", maxAlertsBody)
	}
	var listed []struct {
		Fingerprint string            `json:"fingerprint"`
		StartsAt    time.Time         `json:"startsAt"`
		Labels      map[string]string `json:"labels"`
	}
	if err := json.Unmarshal(body, &listed); err != nil {
		return nil, fmt.Errorf("알림 관리자의 응답: %w", err)
	}
	if listed == nil {
		return nil, errors.New("알림 관리자의 응답이 목록이 아님")
	}
	alerts := make(map[string]core.Snapshot, len(listed))
	for _, l := range listed {
		if l.Fingerprint == "" || l.StartsAt.IsZero() {
			return nil, errors.New("알림 관리자의 응답에 지문이나 울린 시각이 없음")
		}
		alert := Alert{
			Fingerprint: l.Fingerprint, FiredAt: l.StartsAt, Rule: l.Labels["alertname"], Severity: l.Labels["severity"],
			Service: l.Labels["service"], Method: l.Labels["method"], Route: l.Labels["route"], Markings: []string{},
		}
		if l.Labels[a.secLabel] == a.secValue {
			alert.Markings = []string{"security"}
		}
		alerts[alert.Key()] = alert.Snapshot()
	}
	return alerts, nil
}
