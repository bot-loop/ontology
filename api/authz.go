// Package api는 온톨로지 API의 HTTP 처리. 경로와 응답은 openapi.yaml에 있음.
package api

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/bot-loop/bot-approval/reqauth"

	"ontology/authz"
)

const (
	maxRoleCheck     = 4 << 10
	roleCheckTimeout = time.Second
	roleCheckCaller  = "bot-approval"
)

// Roles는 역할을 판단하는 쪽. *authz.Decider가 구현함.
type Roles interface {
	Role(ctx context.Context, subject string, roles []string, team string) (string, error)
}

// RoleCheck는 POST /v1/authz/role-check.
func RoleCheck(roles Roles, keys map[string][]reqauth.Key, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := signedBody(w, r, keys, roleCheckCaller, maxRoleCheck)
		if !ok {
			return
		}
		var ask struct {
			Subject string   `json:"subject"`
			Roles   []string `json:"roles"`
			Team    string   `json:"team"`
		}
		if err := json.Unmarshal(body, &ask, json.RejectUnknownMembers(true)); err != nil || ask.Subject == "" || !authz.ValidRoles(ask.Roles, ask.Team) {
			refuse(w, http.StatusBadRequest, "bad_request")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), roleCheckTimeout)
		defer cancel()
		role, err := roles.Role(ctx, ask.Subject, ask.Roles, ask.Team)
		if err != nil {
			log.ErrorContext(ctx, "역할을 확인하지 못함", "error", err)
			refuse(w, http.StatusServiceUnavailable, "role_unavailable")
			return
		}
		reply(w, http.StatusOK, struct {
			Allowed bool   `json:"allowed"`
			Role    string `json:"role"`
		}{role != "", role})
	})
}

// signedBody는 caller가 서명한 본문을 읽음. 받지 못하면 거부하는 응답을 보내고 거짓.
func signedBody(w http.ResponseWriter, r *http.Request, keys map[string][]reqauth.Key, caller string, limit int64) ([]byte, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if tooLarge := (*http.MaxBytesError)(nil); errors.As(err, &tooLarge) {
		refuse(w, http.StatusRequestEntityTooLarge, "too_large")
		return nil, false
	}
	if err != nil {
		refuse(w, http.StatusBadRequest, "bad_request")
		return nil, false
	}
	signer, err := reqauth.Verify(keys, r, body, time.Now())
	if err != nil {
		refuse(w, http.StatusUnauthorized, "unauthorized")
		return nil, false
	}
	if signer != caller {
		refuse(w, http.StatusForbidden, "wrong_caller")
		return nil, false
	}
	return body, true
}

func refuse(w http.ResponseWriter, status int, code string) {
	reply(w, status, struct {
		Code string `json:"code"`
	}{code})
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.MarshalWrite(w, body) // 상태를 보낸 뒤라 끊긴 연결에 할 일이 없음
}
