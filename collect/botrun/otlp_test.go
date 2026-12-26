package botrun

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bot-loop/bot-record/otelrecord"
	"github.com/bot-loop/bot-record/record"
	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	common "go.opentelemetry.io/proto/otlp/common/v1"
	otlp "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"ontology/collect/core"
)

const traceID = "0af7651916cd43dd8448eb211c80319c"

var t0 = time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)

// attributes는 bot-record의 필수 속성에 more를 더함. 값이 nil이면 그 속성을 뺌.
func attributes(more map[string]any) map[string]any {
	attrs := map[string]any{
		"bot.id": "review-bot", "bot.version": "1", "bot.trigger": "interject", "bot.task_key": "PROJ-1",
		"bot.execution_status": "success", "bot.data_scope": "internal",
	}
	for key, value := range more {
		attrs[key] = value
		if value == nil {
			delete(attrs, key)
		}
	}
	return attrs
}

// received는 t0에서 start초 뒤에 시작해 10초 걸린 span. id는 16진수 한 자.
func received(id string, start int, attrs map[string]any) *otlp.Span {
	trace, _ := hex.DecodeString(traceID)
	begin := t0.Add(time.Duration(start) * time.Second)
	s := &otlp.Span{
		TraceId: trace, SpanId: bytes.Repeat([]byte(id), 8),
		StartTimeUnixNano: uint64(begin.UnixNano()), EndTimeUnixNano: uint64(begin.Add(10 * time.Second).UnixNano()),
	}
	for key, value := range attrs {
		any := &common.AnyValue{}
		switch v := value.(type) {
		case string:
			any.Value = &common.AnyValue_StringValue{StringValue: v}
		case int:
			any.Value = &common.AnyValue_IntValue{IntValue: int64(v)}
		case float64:
			any.Value = &common.AnyValue_DoubleValue{DoubleValue: v}
		case bool:
			any.Value = &common.AnyValue_BoolValue{BoolValue: v}
		case []string:
			any.Value = &common.AnyValue_ArrayValue{ArrayValue: &common.ArrayValue{}}
		}
		s.Attributes = append(s.Attributes, &common.KeyValue{Key: key, Value: any})
	}
	return s
}

func child(parent *otlp.Span, s *otlp.Span) *otlp.Span {
	s.ParentSpanId = parent.SpanId
	return s
}

func body(t *testing.T, spans ...*otlp.Span) []byte {
	t.Helper()
	request := &collector.ExportTraceServiceRequest{ResourceSpans: []*otlp.ResourceSpans{{ScopeSpans: []*otlp.ScopeSpans{{Spans: spans}}}}}
	data, err := proto.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func post(t *testing.T, h http.Handler, data []byte, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/traces", bytes.NewReader(data))
	r.Header.Set("Content-Type", contentType)
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// rejectedBy는 받은 쪽이 거부했다고 답한 span의 수.
func rejectedBy(t *testing.T, w *httptest.ResponseRecorder) int64 {
	t.Helper()
	var response collector.ExportTraceServiceResponse
	if err := proto.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != http.StatusOK {
		t.Fatalf("응답 %d, %v", w.Code, err)
	}
	return response.GetPartialSuccess().GetRejectedSpans()
}

// noticeOf는 답에 붙은 문구.
func noticeOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var response collector.ExportTraceServiceResponse
	if err := proto.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	return response.GetPartialSuccess().GetErrorMessage()
}

// logged는 실패한 테스트에서만 보이는 로그.
func logged(t *testing.T) *slog.Logger { return slog.New(slog.NewTextHandler(t.Output(), nil)) }

// memory는 저장한 span을 모음.
type memory struct{ spans []span }

func (m *memory) save(_ context.Context, spans []span) error {
	m.spans = append(m.spans, spans...)
	return nil
}

// bot-record의 송신기가 보낸 것을 그대로 받음. 재시도는 앞 시도의 traceparent로 같은 trace에 붙음.
func TestHandler_ReceivesBotRecord(t *testing.T) {
	var got memory
	server := httptest.NewServer(handler(got.save, logged(t)))
	defer server.Close()
	provider, err := otelrecord.NewProvider(t.Context(), otelrecord.ExportConfig{EndpointURL: server.URL + "/v1/traces", ServiceName: "review-bot"})
	if err != nil {
		t.Fatal(err)
	}
	attempt := func(start int, status string, cost float64) record.Run {
		begin := t0.Add(time.Duration(start) * time.Second)
		return record.Run{
			Start: begin, End: begin.Add(10 * time.Second),
			Attrs: record.Span{
				record.BotID: "review-bot", record.BotVersion: "1", record.Trigger: "interject", record.TaskKey: "PROJ-1",
				record.ExecutionStatus: status, record.DataScope: "internal", record.ProviderName: "anthropic",
				record.PromptVersion: "p1", record.CostUSD: cost, record.LatencyMs: int64(9000), record.Verified: int64(3), record.Unverified: int64(0),
			},
			Steps: []record.Step{
				{Name: "read", Start: begin, End: begin, Attrs: record.Span{
					record.ToolName: "read_file", record.ToolReadonly: true, record.ToolResultStatus: "ok", record.RequestModel: "tool-model"}},
				{Name: "find", Start: begin.Add(time.Second), End: begin.Add(time.Second), Attrs: record.Span{
					record.ProviderName: "anthropic", record.RequestModel: "m", record.ResponseModel: "m-20261201"}},
			},
		}
	}
	ctx := t.Context()
	for i, run := range []record.Run{attempt(0, "failure", 0.25), attempt(60, "success", 0.5)} {
		sc, err := otelrecord.Emit(ctx, provider.Tracer("test"), run, otelrecord.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if ctx, err = otelrecord.ContextWithTraceParent(ctx, otelrecord.TraceParent(sc)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := provider.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(got.spans) != 4 {
		t.Fatalf("저장한 span %d개, 기대값은 실행 둘과 모델 단계 둘", len(got.spans))
	}
	snap, err := merge(got.spans)
	if err != nil {
		t.Fatal(err)
	}
	id := got.spans[0].TraceID
	want := core.Snapshot{
		System: "otel", Version: t0.Add(70 * time.Second), Markings: []string{},
		Properties: map[string]any{
			"trace_id": id, "bot": "review-bot", "trigger": "interject", "task_key": "PROJ-1", "execution_status": "success",
			"model": new("m-20261201"), "prompt_version": new("p1"), "cost_usd": new(0.75), "latency_ms": int64(18000),
			"verified": new(int64(3)), "unverified": new(int64(0)),
		},
		Links: []core.LinkSet{{Link: "run_of", Ends: []core.LinkEnd{{ID: "bot:review-bot"}}}},
	}
	if len(id) != 32 || !reflect.DeepEqual(snap, want) {
		t.Errorf("합친 결과 %+v\n기대값 %+v", snap, want)
	}
}

// 스키마에 맞지 않는 span만 거부하고 같은 요청의 나머지는 저장함.
func TestHandler_RejectsSpan(t *testing.T) {
	change := func(do func(*otlp.Span)) *otlp.Span {
		s := received("b", 0, attributes(nil))
		do(s)
		return s
	}
	for name, bad := range map[string]*otlp.Span{
		"모르는 스키마 버전":     received("b", 0, attributes(map[string]any{schemaVersion: "v2"})),
		"단계의 모르는 스키마 버전": received("b", 0, map[string]any{"gen_ai.request.model": "m", schemaVersion: "v2"}),
		"필수 속성 없음":       received("b", 0, attributes(map[string]any{"bot.task_key": nil})),
		"모르는 열거값":        received("b", 0, attributes(map[string]any{"bot.execution_status": "cancelled"})),
		"틀린 형식":          received("b", 0, attributes(map[string]any{"bot.latency_ms": "빠름"})),
		"배열":             received("b", 0, attributes(map[string]any{"bot.tags": []string{}})),
		"원문":             received("b", 0, attributes(map[string]any{"gen_ai.input.messages": "질문"})),
		"무한대 비용":         received("b", 0, attributes(map[string]any{"bot.cost_usd": math.Inf(1)})),
		"NUL":            received("b", 0, attributes(map[string]any{"bot.task_key": "a\x00b"})),
		"긴 bot.id":       received("b", 0, attributes(map[string]any{"bot.id": strings.Repeat("b", 129)})),
		"0뿐인 trace ID":   change(func(s *otlp.Span) { s.TraceId = make([]byte, 16) }),
		"짧은 span ID":     change(func(s *otlp.Span) { s.SpanId = s.SpanId[:7] }),
		"시작 시각 없음":       change(func(s *otlp.Span) { s.StartTimeUnixNano = 0 }),
		"시작보다 이른 끝":      change(func(s *otlp.Span) { s.EndTimeUnixNano = s.StartTimeUnixNano - 1 }),
	} {
		t.Run(name, func(t *testing.T) {
			var got memory
			w := post(t, handler(got.save, logged(t)), body(t, bad, received("a", 0, attributes(nil))))
			if n := rejectedBy(t, w); n != 1 || len(got.spans) != 1 || got.spans[0].SpanID != "6161616161616161" {
				t.Errorf("거부 %d개, 저장 %+v", n, got.spans)
			}
		})
	}
}

// 상한과 같은 길이의 bot.id는 받음. 거부한 이유에는 길이만 남고 값은 남지 않음.
func TestHandler_BotIDLimit(t *testing.T) {
	if got := parsed(t, received("a", 0, attributes(map[string]any{"bot.id": strings.Repeat("b", 128)}))); len(got) != 1 {
		t.Errorf("저장 %+v", got)
	}
	var log bytes.Buffer
	h := handler((&memory{}).save, slog.New(slog.NewTextHandler(&log, nil)))
	long := strings.Repeat("b", 129)
	if n := rejectedBy(t, post(t, h, body(t, received("a", 0, attributes(map[string]any{"bot.id": long}))))); n != 1 {
		t.Errorf("거부 %d개", n)
	}
	if !strings.Contains(log.String(), "129바이트") || strings.Contains(log.String(), long) {
		t.Errorf("로그 %s", log.String())
	}
}

// 값 때문에 반영하지 못한 것은 다시 받아도 같으므로 200으로 답하고 알림만 붙임.
func TestHandler_InvalidValueIsNotRetried(t *testing.T) {
	h := handler(func(context.Context, []span) error { return fmt.Errorf("안쪽 이유: %w", core.ErrInvalid) }, logged(t))
	w := post(t, h, body(t, received("a", 0, attributes(nil))))
	if n := rejectedBy(t, w); n != 0 {
		t.Errorf("저장한 span을 거부했다고 답함: %d개", n)
	}
	if message := noticeOf(t, w); message == "" || strings.Contains(message, "안쪽 이유") {
		t.Errorf("알림 %q", message)
	}
}

// 봇의 기록이 아닌 span은 거부하지도 저장하지도 않음.
func TestHandler_IgnoresOtherSpans(t *testing.T) {
	var got memory
	w := post(t, handler(got.save, logged(t)), body(t,
		received("a", 0, map[string]any{"http.route": "/orders"}),
		received("b", 0, map[string]any{"bot.tool.name": "read_file", "gen_ai.request.model": "m"}),
		received("c", 0, attributes(map[string]any{"langfuse.trace.name": "review-bot", "error.type": "timeout", "bot.event": "proposed"}))))
	if n := rejectedBy(t, w); n != 0 || len(got.spans) != 1 {
		t.Errorf("거부 %d개, 저장 %+v", n, got.spans)
	}
}

func TestHandler_Status(t *testing.T) {
	zip := func(data []byte) []byte {
		var b bytes.Buffer
		w := gzip.NewWriter(&b)
		_, _ = w.Write(data)
		_ = w.Close()
		return b.Bytes()
	}
	good := body(t, received("a", 0, attributes(nil)))
	large := make([]byte, maxBody+1)
	for name, c := range map[string]struct {
		data    []byte
		headers []string
		fail    error
		code    int
	}{
		"압축":      {zip(good), []string{"Content-Encoding", "gzip"}, nil, http.StatusOK},
		"JSON":    {[]byte("{}"), []string{"Content-Type", "application/json"}, nil, http.StatusUnsupportedMediaType},
		"모르는 압축":  {good, []string{"Content-Encoding", "zstd"}, nil, http.StatusUnsupportedMediaType},
		"깨진 압축":   {good, []string{"Content-Encoding", "gzip"}, nil, http.StatusBadRequest},
		"깨진 본문":   {[]byte("본문"), nil, nil, http.StatusBadRequest},
		"큰 본문":    {large, nil, nil, http.StatusRequestEntityTooLarge},
		"풀면 큰 본문": {zip(large), []string{"Content-Encoding", "gzip"}, nil, http.StatusRequestEntityTooLarge},
		"저장하지 못함": {good, nil, errors.New("DB가 멈춤"), http.StatusServiceUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			saved := 0
			h := handler(func(_ context.Context, spans []span) error { saved += len(spans); return c.fail }, logged(t))
			w := post(t, h, c.data, c.headers...)
			if w.Code != c.code || w.Header().Get("Content-Type") != contentType {
				t.Errorf("응답 %d %s, 기대값 %d", w.Code, w.Header().Get("Content-Type"), c.code)
			}
			if want := c.code == http.StatusOK || c.fail != nil; (saved == 1) != want {
				t.Errorf("저장한 span %d개", saved)
			}
			if strings.Contains(w.Body.String(), "DB가 멈춤") {
				t.Error("안쪽 오류가 응답에 있음")
			}
		})
	}
}

// 고정한 스키마에 버전 속성이 생기면 실패함. 그때 schemaVersion의 이름과 아는 버전을 맞춤.
func TestPinnedSchemaHasNoVersion(t *testing.T) {
	dir, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/bot-loop/bot-record").Output()
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(filepath.Join(strings.TrimSpace(string(dir)), "schema", "bot-record.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	schema, err := io.ReadAll(file)
	if err != nil || !bytes.Contains(schema, []byte("- bot.task_key")) {
		t.Fatalf("스키마를 읽지 못함: %v", err)
	}
	if bytes.Contains(schema, []byte("schema_version")) {
		t.Error("스키마에 버전 속성이 생김")
	}
}
