package botrun

import (
	"errors"
	"math"
	"reflect"
	"slices"
	"testing"
	"time"

	otlp "go.opentelemetry.io/proto/otlp/trace/v1"

	"ontology/collect/core"
)

func parsed(t *testing.T, spans ...*otlp.Span) []span {
	t.Helper()
	var got memory
	if n := rejectedBy(t, post(t, handler(got.save, logged(t)), body(t, spans...))); n != 0 {
		t.Fatalf("거부한 span %d개", n)
	}
	return got.spans
}

func merged(t *testing.T, spans ...*otlp.Span) core.Snapshot {
	t.Helper()
	snap, err := merge(parsed(t, spans...))
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

// 어느 순서로 받아도 실행 둘이 하나로 합쳐짐. 비용과 시간은 더하고 나머지는 마지막 시도를 따름.
func TestMerge_Retries(t *testing.T) {
	first := received("a", 0, attributes(map[string]any{
		"bot.execution_status": "timeout", "bot.cost_usd": 0.25, "bot.latency_ms": 9000, "bot.verified": 1, "bot.prompt_version": "p1"}))
	second := received("b", 60, attributes(map[string]any{"bot.cost_usd": 1, "bot.verified": 4, "bot.unverified": 2, "bot.prompt_version": "p2"}))
	spans := parsed(t, first, second,
		child(first, received("c", 1, map[string]any{"gen_ai.request.model": "old"})),
		child(second, received("d", 61, map[string]any{"gen_ai.request.model": "m", "gen_ai.response.model": "m-1"})),
		child(second, received("e", 62, map[string]any{"gen_ai.request.model": "judge"})))
	for range len(spans) {
		snap, err := merge(spans)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]any{
			"trace_id": traceID, "bot": "review-bot", "trigger": "interject", "task_key": "PROJ-1", "execution_status": "success",
			"model": new("m-1"), "prompt_version": new("p2"), "cost_usd": new(1.25), "latency_ms": int64(19000), // 둘째는 span의 길이
			"verified": new(int64(4)), "unverified": new(int64(2)),
		}
		if !reflect.DeepEqual(snap.Properties, want) || !snap.Version.Equal(t0.Add(70*time.Second)) {
			t.Errorf("합친 결과 %+v, 버전 %s", snap.Properties, snap.Version)
		}
		spans = append(spans[1:], spans[0])
	}
}

// 걸린 시간의 합이 int64를 넘으면 모르는 값으로 비움. 딱 맞는 합은 그대로 둠.
func TestMerge_LatencyOverflow(t *testing.T) {
	run := func(id string, start, latency int) *otlp.Span {
		return received(id, start, attributes(map[string]any{"bot.latency_ms": latency}))
	}
	for name, c := range map[string]struct {
		spans []*otlp.Span
		want  any
	}{
		"상한과 같음":     {[]*otlp.Span{run("a", 0, math.MaxInt64-5), run("b", 20, 5)}, int64(math.MaxInt64)},
		"상한을 넘음":     {[]*otlp.Span{run("a", 0, math.MaxInt64), run("b", 20, 5)}, nil},
		"넘친 뒤의 재시도":  {[]*otlp.Span{run("a", 0, math.MaxInt64), run("b", 20, 5), run("c", 40, 7)}, nil},
		"두 번 넘쳐 양수임": {[]*otlp.Span{run("a", 0, math.MaxInt64), run("b", 20, math.MaxInt64), run("c", 40, 7)}, nil},
	} {
		if got := merged(t, c.spans...).Properties["latency_ms"]; got != c.want {
			t.Errorf("%s: 걸린 시간 %v, 기대값 %v", name, got, c.want)
		}
	}
}

func TestMerge_Cost(t *testing.T) {
	run := func(id string, start int, more map[string]any) *otlp.Span {
		return received(id, start, attributes(more))
	}
	paid := run("a", 0, map[string]any{"bot.cost_usd": 0.5})
	for name, c := range map[string]struct {
		spans []*otlp.Span
		want  *float64
	}{
		"적지 않음":           {[]*otlp.Span{run("b", 20, nil)}, nil},
		"모델을 부르지 않은 재시도":  {[]*otlp.Span{paid, run("b", 20, nil)}, new(0.5)},
		"비용을 모르는 재시도":     {[]*otlp.Span{paid, run("b", 20, map[string]any{"gen_ai.request.model": "m"})}, nil},
		"단계에서 모델을 부른 재시도": {[]*otlp.Span{paid, run("b", 20, nil), child(run("b", 20, nil), received("c", 21, map[string]any{"gen_ai.request.model": "m"}))}, nil},
	} {
		if got := merged(t, c.spans...).Properties["cost_usd"]; !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: 비용 %v, 기대값 %v", name, got, c.want)
		}
	}
}

// 승인 게이트의 사건은 제안한 봇의 trace에 붙음. 먼저 도착해도 봇의 실행이 오면 그 실행의 값이 남음.
func TestMerge_OtherBotInTrace(t *testing.T) {
	approval := received("b", 5, attributes(map[string]any{"bot.id": "bot-approval", "bot.task_key": "prop-1", "bot.cost_usd": 9.0, "bot.data_scope": "customer"}))
	alone := merged(t, approval)
	if alone.Properties["bot"] != "bot-approval" {
		t.Errorf("승인 사건만 있을 때 %v", alone.Properties)
	}
	both := merged(t, approval, received("a", 0, attributes(map[string]any{"bot.cost_usd": 0.5})))
	if both.Properties["bot"] != "review-bot" || both.Properties["task_key"] != "PROJ-1" || !reflect.DeepEqual(both.Properties["cost_usd"], new(0.5)) ||
		len(both.Markings) != 0 || both.Links[0].Ends[0].ID != "bot:review-bot" {
		t.Errorf("봇의 실행이 온 뒤 %+v", both)
	}
	if both.Version.Before(alone.Version) {
		t.Errorf("버전이 %s에서 %s로 작아져 고쳐 쓰지 못함", alone.Version, both.Version)
	}
}

func TestMerge_CustomerMarking(t *testing.T) {
	snap := merged(t, received("a", 0, attributes(map[string]any{"bot.data_scope": "customer"})), received("b", 20, attributes(nil)))
	if !slices.Equal(snap.Markings, []string{"data:customer"}) {
		t.Errorf("표지 %v", snap.Markings)
	}
}

func TestMerge_StepOnly(t *testing.T) {
	if _, err := merge(parsed(t, received("a", 0, map[string]any{"gen_ai.request.model": "m"}))); !errors.Is(err, errNoRun) {
		t.Errorf("오류 %v", err)
	}
}
