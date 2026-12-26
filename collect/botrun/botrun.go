// Package botrun은 OTel Collector가 보내는 bot-record span을 받아 trace마다 BotRun 하나로 합침.
// 규칙은 docs/design/collect-botrun.md에 있음.
package botrun

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"ontology/collect/core"
)

// span은 bot_run_span의 행 하나. 봇의 실행이거나 그 실행이 모델을 부른 단계임.
type span struct {
	TraceID   string    `json:"trace_id"`
	SpanID    string    `json:"span_id"`
	ParentID  string    `json:"parent_id"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
	Bot       string    `json:"bot"`   // 비면 모델 단계. 아래에서는 Model만 있음
	Model     string    `json:"model"` // 응답한 모델. 없으면 요청한 모델

	Trigger         string   `json:"trigger"`
	TaskKey         string   `json:"task_key"`
	ExecutionStatus string   `json:"execution_status"`
	DataScope       string   `json:"data_scope"`
	PromptVersion   string   `json:"prompt_version"`
	CostUSD         *float64 `json:"cost_usd"` // 없으면 모르는 것
	LatencyMs       int64    `json:"latency_ms"`
	Verified        *int64   `json:"verified"`
	Unverified      *int64   `json:"unverified"`
}

const columns = `trace_id, span_id, parent_id, started_at, ended_at, bot, model, trigger, task_key,
	execution_status, data_scope, prompt_version, cost_usd, latency_ms, verified, unverified`

const idPrefix = "bot_run:"

// errNoRun은 실행 span이 아직 오지 않은 trace.
var errNoRun = errors.New("실행 span이 없는 trace")

// New는 받은 span을 pool에 쓰는 OTLP/HTTP 수신기를 만듦. pool은 ontology_sync로 접속함.
func New(pool *pgxpool.Pool, log *slog.Logger) http.Handler {
	return handler(source{pool}.save, log)
}

// source는 받아 둔 span을 출처로 읽는 수집기.
type source struct{ pool *pgxpool.Pool }

var _ core.Source = source{}

func (source) Name() string { return "botrun" }

// Refs는 비어 있음. inbox의 이벤트로는 읽지 않음.
func (source) Refs(core.Event) ([]core.Ref, error) { return nil, nil }

// save는 span을 저장한 뒤 그 trace의 BotRun을 다시 씀.
// 저장을 먼저 커밋하므로 같은 trace의 span이 여러 요청에 나뉘어 함께 와도 나중에 읽은 쪽이 모두 보고 씀.
// 값 때문에 쓰지 못한 trace는 건너뛰고 나머지를 씀. core.ErrInvalid인 오류는 span을 모두 저장했고 다시 받아도 같다는 뜻임.
func (s source) save(ctx context.Context, spans []span) error {
	if len(spans) == 0 {
		return nil
	}
	body, err := json.Marshal(spans)
	if err != nil {
		return err
	}
	err = s.begin(ctx, func(tx pgx.Tx) error {
		// 순서를 맞춰 같은 span을 함께 넣는 두 요청이 서로를 기다리지 않게 함
		_, err := tx.Exec(ctx, "INSERT INTO bot_run_span ("+columns+") SELECT "+columns+` FROM jsonb_populate_recordset(NULL::bot_run_span, $1)
			ORDER BY trace_id, span_id ON CONFLICT DO NOTHING`, string(body))
		return err
	})
	if err != nil {
		return fmt.Errorf("span 저장: %w", err)
	}
	var invalid []error
	traces := map[string]bool{}
	for _, received := range spans {
		if traces[received.TraceID] {
			continue
		}
		traces[received.TraceID] = true
		ref := core.Ref{Type: "BotRun", ID: idPrefix + received.TraceID}
		_, err := core.NewStore(s.pool).Sync(ctx, s, ref)
		switch {
		case errors.Is(err, core.ErrInvalid):
			invalid = append(invalid, fmt.Errorf("%s: %w", ref.ID, err))
		case err != nil && !errors.Is(err, errNoRun):
			return fmt.Errorf("%s: %w", ref.ID, err)
		}
	}
	return errors.Join(invalid...)
}

// Fetch는 받아 둔 span을 합침.
func (s source) Fetch(ctx context.Context, ref core.Ref) (core.Snapshot, error) {
	var spans []span
	err := s.begin(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "SELECT to_jsonb(s) FROM bot_run_span s WHERE trace_id = $1", strings.TrimPrefix(ref.ID, idPrefix))
		if err != nil {
			return err
		}
		spans, err = pgx.CollectRows(rows, pgx.RowTo[span])
		return err
	})
	if err != nil {
		return core.Snapshot{}, fmt.Errorf("span 읽기: %w", err)
	}
	return merge(spans)
}

func (s source) begin(ctx context.Context, do func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE ontology_sync_"+s.Name()); err != nil {
			return err
		}
		return do(tx)
	})
}

// merge는 trace 하나의 span을 BotRun 하나로 합침. span이 온 순서와 관계없이 결과가 같음.
// 가장 먼저 시작한 실행의 봇이 trace의 봇이고 그 봇의 나머지 실행은 재시도임.
// 비용과 걸린 시간은 모든 시도의 합, 나머지는 마지막 시도의 값.
// 걸린 시간의 합이 int64를 넘으면 비움.
func merge(spans []span) (core.Snapshot, error) {
	spans = slices.SortedFunc(slices.Values(spans), func(a, b span) int {
		return cmp.Or(a.StartedAt.Compare(b.StartedAt), cmp.Compare(a.SpanID, b.SpanID))
	})
	var attempts []span
	var version time.Time
	models := map[string]string{} // 실행의 span ID → 처음 부른 모델
	for _, s := range spans {
		if s.Bot == "" {
			if models[s.ParentID] == "" {
				models[s.ParentID] = s.Model
			}
			continue
		}
		// 다른 봇의 실행도 셈. 그 실행만 먼저 와서 쓴 BotRun을 나중에 온 진짜 실행이 고칠 수 있음
		if s.EndedAt.After(version) {
			version = s.EndedAt
		}
		if len(attempts) == 0 || s.Bot == attempts[0].Bot {
			attempts = append(attempts, s)
		}
	}
	if len(attempts) == 0 {
		return core.Snapshot{}, errNoRun
	}

	var latency int64
	overflow := false // 걸린 시간의 합이 int64를 넘음
	var cost *float64
	unknown := false // 모델을 부르고 비용을 적지 않은 시도가 있음
	markings := []string{}
	for i, a := range attempts {
		if a.Model == "" {
			attempts[i].Model = models[a.SpanID]
		}
		// 시도 하나의 값은 read가 음수를 거부하므로 위로만 넘침
		if a.LatencyMs > math.MaxInt64-latency {
			overflow = true
		} else {
			latency += a.LatencyMs
		}
		switch {
		case a.CostUSD != nil && cost == nil:
			cost = new(*a.CostUSD)
		case a.CostUSD != nil:
			*cost += *a.CostUSD
		case attempts[i].Model != "":
			unknown = true
		}
	}
	if slices.ContainsFunc(attempts, func(a span) bool { return a.DataScope == "customer" }) {
		markings = append(markings, "data:customer")
	}
	if unknown {
		cost = nil
	}
	last := attempts[len(attempts)-1]
	snap := core.Snapshot{
		System: "otel", Version: version, Markings: markings,
		Properties: map[string]any{
			"trace_id": last.TraceID, "bot": last.Bot, "trigger": last.Trigger, "task_key": last.TaskKey,
			"execution_status": last.ExecutionStatus, "model": optional(last.Model), "prompt_version": optional(last.PromptVersion),
			"cost_usd": cost, "latency_ms": latency, "verified": last.Verified, "unverified": last.Unverified,
		},
		Links: []core.LinkSet{{Link: "run_of", Ends: []core.LinkEnd{{ID: "bot:" + last.Bot}}}},
	}
	if overflow {
		snap.Properties["latency_ms"] = nil
	}
	return snap, nil
}

func optional(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}
