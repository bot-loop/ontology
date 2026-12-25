package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"github.com/bot-loop/bot-approval/reqauth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"ontology/defs"
)

const (
	maxIssueBody = 4 << 10 // 본문은 없어도 서명이 본문을 덮어 읽음
	issueTimeout = time.Second
	issueCaller  = "approval"
)

var issueID = regexp.MustCompile(`^issue:[A-Za-z0-9_=-]+$`)

type issueOwner struct {
	ID      string `json:"id"`
	Tracker string `json:"tracker"`
	Key     string `json:"key"`
	Repo    string `json:"repo"`
	Stale   bool   `json:"stale"`
}

// IssueOwner는 GET /v1/issues/{id}. db는 ontology_api로 접속한 풀.
// 비공개 저장소의 이슈에도 답하므로 issue_owner()가 주는 값 말고는 돌려주지 않음.
func IssueOwner(db *pgxpool.Pool, set defs.Set, keys map[string][]reqauth.Key, log *slog.Logger) http.Handler {
	query := "SELECT o.tracker, o.key, o.repo, " + stale(set.Objects["Issue"]) + " FROM issue_owner($1) o"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := signedBody(w, r, keys, issueCaller, maxIssueBody); !ok {
			return
		}
		id := r.PathValue("id")
		if !issueID.MatchString(id) {
			refuse(w, http.StatusNotFound, "unknown_issue")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), issueTimeout)
		defer cancel()
		found, err := findIssues(ctx, db, query, id)
		if err == nil && len(found) > 1 {
			err = errors.New("issue_in이 둘 이상이라 저장소를 정하지 못함")
		}
		if err != nil {
			log.ErrorContext(ctx, "이슈를 읽지 못함", "error", err)
			refuse(w, http.StatusServiceUnavailable, "issue_unavailable")
			return
		}
		if len(found) == 0 {
			refuse(w, http.StatusNotFound, "unknown_issue")
			return
		}
		reply(w, http.StatusOK, found[0])
	})
}

func findIssues(ctx context.Context, db *pgxpool.Pool, query, id string) ([]issueOwner, error) {
	rows, err := db.Query(ctx, query, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (issueOwner, error) {
		o := issueOwner{ID: id}
		err := row.Scan(&o.Tracker, &o.Key, &o.Repo, &o.Stale)
		return o, err
	})
}
