//go:build integration

package botrun

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	otlp "go.opentelemetry.io/proto/otlp/trace/v1"

	"ontology/internal/pgtest"
)

func TestPostgres(t *testing.T) {
	pgtest.Deploy(t)
	config, err := pgxpool.ParseConfig("")
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.Database, config.ConnConfig.User, config.ConnConfig.Password = pgtest.Database, "ontology_sync", pgtest.Password
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	h := New(pool, logged(t))
	t.Run("재시도", func(t *testing.T) { testRetries(t, h) })
	t.Run("나뉘어_온_단계", func(t *testing.T) { testStepFirst(t, h) })
	t.Run("먼저_온_다른_봇", func(t *testing.T) { testOtherBotFirst(t, h) })
	t.Run("동시_수신", func(t *testing.T) { testConcurrent(t, h) })
	t.Run("겹친_수신", func(t *testing.T) { testOverlap(t, h) })
	t.Run("DB_장애", func(t *testing.T) {
		pool.Close()
		if w := post(t, h, body(t, received("a", 0, attributes(nil)))); w.Code != http.StatusServiceUnavailable {
			t.Errorf("응답 %d", w.Code)
		}
	})
}

// in은 span을 다른 trace로 옮김. 테스트마다 trace가 다름.
func in(trace byte, spans ...*otlp.Span) []*otlp.Span {
	for _, s := range spans {
		s.TraceId[0] = trace
	}
	return spans
}

func send(t *testing.T, h http.Handler, spans ...*otlp.Span) {
	t.Helper()
	if n := rejectedBy(t, post(t, h, body(t, spans...))); n != 0 {
		t.Fatalf("거부한 span %d개", n)
	}
}

// query는 superuser로 읽은 첫 열을 돌려줌.
func query(t *testing.T, sql string, args ...any) []string {
	t.Helper()
	config, err := pgx.ParseConfig("")
	if err != nil {
		t.Fatal(err)
	}
	config.Database = pgtest.Database
	conn, err := pgx.ConnectConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	rows, err := conn.Query(t.Context(), sql, args...)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// want는 trace의 BotRun이 하나이고 그 봇, 상태, 모델, 비용, 봇 링크가 맞는지 봄.
func want(t *testing.T, trace byte, state string) {
	t.Helper()
	got := query(t, `SELECT concat_ws(' ', bot, execution_status, coalesce(model, '-'), coalesce(cost_usd::text, '-'),
			(SELECT string_agg(to_id, ',') FROM link_run_of WHERE from_id = r.id))
		FROM obj_bot_run r WHERE id = 'bot_run:' || trace_id AND trace_id = $1`, id(trace))
	if !slices.Equal(got, []string{state}) {
		t.Errorf("BotRun %q, 기대값 %q", got, state)
	}
}

func id(trace byte) string { return strconv.FormatInt(int64(trace), 16) + traceID[2:] }

// 재시도가 요청마다 하나씩, 두 번씩 와도 BotRun은 하나이고 비용은 한 번씩만 더함.
func testRetries(t *testing.T, h http.Handler) {
	first := in(0x10, received("a", 0, attributes(map[string]any{"bot.execution_status": "failure", "bot.cost_usd": 0.25})))
	second := in(0x10, received("b", 60, attributes(map[string]any{"bot.cost_usd": 0.5})))
	send(t, h, first...)
	want(t, 0x10, "review-bot failure - 0.25 bot:review-bot")
	send(t, h, second...)
	want(t, 0x10, "review-bot success - 0.75 bot:review-bot")
	send(t, h, first...)
	send(t, h, second...)
	want(t, 0x10, "review-bot success - 0.75 bot:review-bot")
	if n := query(t, "SELECT count(*)::text FROM obj_bot_run_history WHERE state->>'trace_id' = $1", id(0x10)); n[0] != "1" {
		t.Errorf("이력 %s개. 다시 받은 span이 이력을 만듦", n[0])
	}
	// 뒤 시도가 먼저 옴
	send(t, h, in(0x11, second...)...)
	send(t, h, in(0x11, first...)...)
	want(t, 0x11, "review-bot success - 0.75 bot:review-bot")
}

func testStepFirst(t *testing.T, h http.Handler) {
	run := received("a", 0, attributes(nil))
	step := child(run, received("b", 1, map[string]any{"gen_ai.request.model": "m"}))
	send(t, h, in(0x20, step)...)
	if got := query(t, "SELECT id FROM obj_bot_run WHERE trace_id = $1", id(0x20)); len(got) != 0 {
		t.Errorf("실행 span이 오기 전에 %v를 만듦", got)
	}
	send(t, h, in(0x20, run)...)
	want(t, 0x20, "review-bot success m - bot:review-bot")
}

func testOtherBotFirst(t *testing.T, h http.Handler) {
	send(t, h, in(0x30, received("b", 5, attributes(map[string]any{"bot.id": "bot-approval"})))...)
	want(t, 0x30, "bot-approval success - - bot:bot-approval")
	send(t, h, in(0x30, received("a", 0, attributes(nil)))...)
	want(t, 0x30, "review-bot success - - bot:review-bot")
}

// 같은 trace의 시도 16개가 요청 16개로 함께 옴. 어느 쓰기가 나중에 끝나도 모두 합친 값이 남음.
func testConcurrent(t *testing.T, h http.Handler) {
	const hex = "0123456789abcdef"
	for trace := byte(0x40); trace < 0x48; trace++ {
		var requests sync.WaitGroup
		for i := range len(hex) {
			data := body(t, in(trace, received(hex[i:i+1], i*20, attributes(map[string]any{"bot.cost_usd": 0.5})))...)
			requests.Go(func() {
				if w := post(t, h, data); w.Code != http.StatusOK {
					t.Errorf("응답 %d", w.Code)
				}
			})
		}
		requests.Wait()
		want(t, trace, "review-bot success - 8 bot:review-bot")
	}
}

// 같은 span 여럿을 다른 순서로 담은 요청이 함께 와도 서로를 기다리다 실패하지 않음.
func testOverlap(t *testing.T, h http.Handler) {
	for trace := byte(0x50); trace < 0x58; trace++ {
		var spans []*otlp.Span
		for i := range 300 {
			s := received("a", i, attributes(map[string]any{"bot.cost_usd": 0.5}))
			s.SpanId[0], s.SpanId[1] = byte(i>>8), byte(i)
			spans = append(spans, in(trace, s)...)
		}
		forward := body(t, spans...)
		slices.Reverse(spans)
		backward := body(t, spans...)
		var requests sync.WaitGroup
		for i := range 8 {
			requests.Go(func() {
				if w := post(t, h, [][]byte{forward, backward}[i%2]); w.Code != http.StatusOK {
					t.Errorf("응답 %d", w.Code)
				}
			})
		}
		requests.Wait()
		want(t, trace, "review-bot success - 150 bot:review-bot")
	}
}
