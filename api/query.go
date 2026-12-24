package api

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bot-loop/bot-approval/reqauth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"ontology/authz"
	"ontology/defs"
)

const (
	maxQuery     = 64 << 10
	queryTimeout = 10 * time.Second
	queryCaller  = "ontology-ui"
)

// Subjects는 주체를 정한 트랜잭션을 여는 쪽. *authz.Decider가 구현함.
type Subjects interface {
	As(ctx context.Context, id string, f func(pgx.Tx, authz.Subject) error) error
}

// Query는 POST /v1/query. 규칙은 docs/design/query.md에 있음.
func Query(subjects Subjects, set defs.Set, keys map[string][]reqauth.Key, log *slog.Logger) http.Handler {
	return queryWithin(queryTimeout, subjects, set, keys, log)
}

func queryWithin(limit time.Duration, subjects Subjects, set defs.Set, keys map[string][]reqauth.Key, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := signedBody(w, r, keys, queryCaller, maxQuery)
		if !ok {
			return
		}
		var q ask
		if err := json.Unmarshal(body, &q, json.RejectUnknownMembers(true)); err != nil {
			refuse(w, http.StatusBadRequest, "bad_request")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), limit)
		defer cancel()
		answer, err := answer(ctx, subjects, set, q)
		if err == nil {
			reply(w, http.StatusOK, answer)
			return
		}
		refused := refusalOf(ctx, err)
		if refused.status >= http.StatusInternalServerError {
			log.ErrorContext(ctx, "질의하지 못함", "code", refused.code, "error", err)
		}
		reply(w, refused.status, struct {
			Code   string `json:"code"`
			Reason string `json:"reason,omitzero"`
		}{refused.code, refused.reason})
	})
}

// refusalOf는 오류를 응답으로 바꿈. DB의 오류 문구는 reason에 넣지 않음.
func refusalOf(ctx context.Context, err error) refusal {
	if r, ok := errors.AsType[refusal](err); ok {
		return r
	}
	state := ""
	if e, ok := errors.AsType[*pgconn.PgError](err); ok {
		state = e.Code
	}
	switch {
	case errors.Is(err, authz.ErrUnknownSubject):
		return refusal{status: http.StatusForbidden, code: "unknown_subject"}
	case errors.Is(ctx.Err(), context.DeadlineExceeded), state == "57014": // statement_timeout
		return refusal{status: http.StatusGatewayTimeout, code: "query_timeout"}
	case strings.HasPrefix(state, "22"): // 값이 형식에 맞지 않음
		return refusal{status: http.StatusBadRequest, code: "bad_request"}
	}
	return refusal{status: http.StatusServiceUnavailable, code: "query_unavailable"}
}

type object struct {
	Type       string         `json:"type"`
	ID         string         `json:"id"`
	ObservedAt time.Time      `json:"observed_at"`
	Stale      *bool          `json:"stale"`
	Properties jsontext.Value `json:"properties"`
}

type objects struct {
	Objects []object `json:"objects"`
	Next    string   `json:"next"` // 마지막 쪽이면 빈 글자
}

type count struct {
	Values     jsontext.Value `json:"values"`
	Count      int64          `json:"count"`
	ObservedAt *time.Time     `json:"observed_at"`
	Stale      *bool          `json:"stale"`
}

type counts struct {
	Counts []count `json:"counts"`
}

// answer는 objects나 counts를 돌려줌. 상한을 넘으면 읽은 것을 버리고 오류만 돌려줌.
func answer(ctx context.Context, subjects Subjects, set defs.Set, q ask) (result any, err error) {
	// As도 거부하지만 뒤에 As가 봇과 팀을 받게 돼도 자유 질의는 사람에게만 엶
	if !strings.HasPrefix(q.Subject, "person:") {
		return nil, authz.ErrUnknownSubject
	}
	p, err := newPlan(set, q, time.Now())
	if err != nil {
		return nil, err
	}
	// 틀린 질의와 단계 초과를 DB에 묻기 전에 거름
	if _, err := p.statement(authz.Subject{}); err != nil {
		return nil, err
	}
	err = subjects.As(ctx, q.Subject, func(tx pgx.Tx, s authz.Subject) error {
		if err := limitStatements(ctx, tx); err != nil {
			return err
		}
		st, err := p.statement(s)
		if err != nil {
			return err
		}
		// 문장이 요청마다 달라 연결의 문장 캐시에 남기지 않음
		rows, err := tx.Query(ctx, st.sql, append([]any{pgx.QueryExecModeDescribeExec}, st.args...)...)
		if err != nil {
			return err
		}
		if q.Count != nil {
			result, err = readCounts(rows)
		} else {
			result, err = p.readObjects(rows, st.typ)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// limitStatements는 남은 시간을 DB에도 걺. API가 죽거나 취소 요청이 닿지 않아도 DB가 질의를 멈춤.
func limitStatements(ctx context.Context, tx pgx.Tx) error {
	deadline, ok := ctx.Deadline()
	if !ok {
		return errors.New("질의에 기한이 없음")
	}
	left := max(1, time.Until(deadline).Milliseconds()) // 0은 제한이 없다는 뜻임
	_, err := tx.Exec(ctx, "SELECT set_config('statement_timeout', $1, true), set_config('TimeZone', 'UTC', true), set_config('jit', 'off', true)",
		strconv.FormatInt(left, 10))
	return err
}

func (p plan) readObjects(rows pgx.Rows, typ string) (objects, error) {
	out := objects{Objects: []object{}}
	last := cursor{Query: p.hash, At: p.at}
	defer rows.Close()
	for rows.Next() {
		var total int
		var id, properties, key *string
		var observed *time.Time
		var stale *bool
		if err := rows.Scan(&total, &id, &observed, &stale, &properties, &key); err != nil {
			return objects{}, err
		}
		if total > maxObjects {
			return objects{}, errTooManyObjects
		}
		if id == nil {
			break
		}
		if observed == nil || properties == nil {
			return objects{}, errors.New("쪽을 고른 뒤 객체가 보이지 않음")
		}
		if len(out.Objects) == p.limit { // limit보다 하나 더 읽은 것. 다음 쪽이 있음
			next, err := last.encode()
			if err != nil {
				return objects{}, err
			}
			out.Next = next
			break
		}
		out.Objects = append(out.Objects, object{typ, *id, observed.UTC(), stale, jsontext.Value(*properties)})
		last.Key, last.ID = key, *id
	}
	rows.Close()
	return out, rows.Err()
}

func readCounts(rows pgx.Rows) (counts, error) {
	out := counts{Counts: []count{}}
	defer rows.Close()
	for rows.Next() {
		var c count
		var values string
		if err := rows.Scan(&values, &c.Count, &c.ObservedAt, &c.Stale); err != nil {
			return counts{}, err
		}
		if len(out.Counts) == maxObjects {
			return counts{}, errTooManyObjects
		}
		if c.ObservedAt != nil {
			*c.ObservedAt = c.ObservedAt.UTC()
		}
		c.Values = jsontext.Value(values)
		out.Counts = append(out.Counts, c)
	}
	return out, rows.Err()
}
