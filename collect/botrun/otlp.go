package botrun

import (
	"compress/gzip"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/bot-loop/bot-record/record"
	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	common "go.opentelemetry.io/proto/otlp/common/v1"
	trace "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/proto"

	"ontology/collect/core"
)

// maxBody는 압축을 푼 요청의 상한. bot-deploy의 Collector가 큐에서 꺼내 보내는 요청의 상한과 같음.
const maxBody = 64 << 20

// maxBotID는 bot.id의 상한(바이트). BotRun의 링크가 bot.id를 인덱스에 넣으므로 길면 DB가 거부함.
// bot-record가 bot.proposal.id에 두는 상한과 같음.
const maxBotID = 128

// schemaVersion은 bot-record가 스키마 버전을 적기 시작하면 쓸 속성.
// go.mod에 고정한 스키마에는 이 속성이 없으므로 적혀 있으면 모르는 버전임.
const schemaVersion = "bot.schema_version"

const contentType = "application/x-protobuf"

// handler는 OTLP/HTTP의 POST /v1/traces를 받음. save가 끝난 뒤에 받았다고 답함.
// Collector는 503은 다시 보내고 나머지 4xx는 버리므로, 다시 보내면 되는 실패만 503으로 답함.
func handler(save func(context.Context, []span) error, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/traces", func(w http.ResponseWriter, r *http.Request) {
		request, code, err := decode(w, r)
		if err != nil {
			log.Error("요청을 거부함", "status", code, "error", err)
			answer(w, code, &status.Status{Message: err.Error()})
			return
		}
		spans, rejected := parse(request)
		for _, err := range rejected {
			log.Error("span을 거부함", "error", err)
		}
		err = save(r.Context(), spans)
		invalid := errors.Is(err, core.ErrInvalid)
		if invalid {
			log.Error("값 때문에 BotRun에 반영하지 못함", "error", err)
		} else if err != nil {
			log.Error("span을 저장하지 못함", "error", err)
			answer(w, http.StatusServiceUnavailable, &status.Status{Message: "저장하지 못함"})
			return
		}
		response := &collector.ExportTraceServiceResponse{}
		if invalid {
			// span은 저장했으므로 거부한 수는 0. OTLP에서 0개와 문구는 알림임
			response.PartialSuccess = &collector.ExportTracePartialSuccess{ErrorMessage: "값 때문에 BotRun에 반영하지 못한 trace가 있음. 이유는 받는 쪽의 로그에 있음"}
		}
		if len(rejected) > 0 {
			response.PartialSuccess = &collector.ExportTracePartialSuccess{
				RejectedSpans: int64(len(rejected)),
				ErrorMessage:  "bot-record 스키마에 맞지 않는 span. 이유는 받는 쪽의 로그에 있음",
			}
		}
		answer(w, http.StatusOK, response)
	})
	return mux
}

func answer(w http.ResponseWriter, code int, message proto.Message) {
	body, err := proto.Marshal(message)
	if err != nil {
		code = http.StatusInternalServerError
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(code)
	_, _ = w.Write(body) // 받는 쪽이 끊었으면 다시 보내 옴
}

func decode(w http.ResponseWriter, r *http.Request) (*collector.ExportTraceServiceRequest, int, error) {
	if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != contentType {
		return nil, http.StatusUnsupportedMediaType, errors.New("Content-Type은 " + contentType + "만 받음")
	}
	var body io.Reader = http.MaxBytesReader(w, r.Body, maxBody)
	switch encoding := r.Header.Get("Content-Encoding"); encoding {
	case "":
	case "gzip":
		unzipped, err := gzip.NewReader(body)
		if err != nil {
			return nil, http.StatusBadRequest, fmt.Errorf("압축을 풀지 못함: %w", err)
		}
		body = http.MaxBytesReader(w, unzipped, maxBody)
	default:
		return nil, http.StatusUnsupportedMediaType, fmt.Errorf("모르는 Content-Encoding %q", encoding)
	}
	data, err := io.ReadAll(body)
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		return nil, http.StatusRequestEntityTooLarge, err
	}
	if err != nil {
		return nil, http.StatusBadRequest, fmt.Errorf("본문을 읽지 못함: %w", err)
	}
	request := &collector.ExportTraceServiceRequest{}
	if err := proto.Unmarshal(data, request); err != nil {
		return nil, http.StatusBadRequest, fmt.Errorf("본문을 해석하지 못함: %w", err)
	}
	return request, 0, nil
}

// parse는 저장할 span과 거부한 이유를 돌려줌. 실행도 모델 단계도 아닌 span은 어느 쪽에도 없음.
func parse(request *collector.ExportTraceServiceRequest) (spans []span, rejected []error) {
	for _, resource := range request.GetResourceSpans() {
		for _, scope := range resource.GetScopeSpans() {
			for _, received := range scope.GetSpans() {
				s, err := read(received)
				if err != nil {
					rejected = append(rejected, fmt.Errorf("trace %x span %x: %w", received.GetTraceId(), received.GetSpanId(), err))
				} else if s != nil {
					spans = append(spans, *s)
				}
			}
		}
	}
	return spans, rejected
}

// read는 bot.id가 있는 span을 실행으로, 도구 이름 없이 모델 이름만 있는 span을 모델 단계로 읽음.
func read(received *trace.Span) (*span, error) {
	attrs := record.Span{}
	for _, attr := range received.GetAttributes() {
		if key := attr.GetKey(); strings.HasPrefix(key, "bot.") || strings.HasPrefix(key, "gen_ai.") {
			attrs[key] = scalar(attr.GetValue())
		}
	}
	if version, ok := attrs[schemaVersion]; ok {
		return nil, fmt.Errorf("모르는 스키마 버전 %v", version)
	}
	text := func(key string) string { s, _ := attrs[key].(string); return s }
	_, run := attrs[record.BotID]
	_, tool := attrs[record.ToolName]
	model := text(record.ResponseModel)
	if model == "" {
		model = text(record.RequestModel)
	}
	if !run && (tool || model == "") {
		return nil, nil
	}
	if !identifies(received.GetTraceId(), 16) || !identifies(received.GetSpanId(), 8) {
		return nil, errors.New("trace ID나 span ID가 없음")
	}
	start, end := received.GetStartTimeUnixNano(), received.GetEndTimeUnixNano()
	if start == 0 || end < start {
		return nil, errors.New("시작 시각이 없거나 끝이 시작보다 이름")
	}
	for key, value := range attrs {
		if s, ok := value.(string); ok && strings.ContainsRune(s, 0) {
			return nil, fmt.Errorf("%s에 DB가 저장하지 못하는 NUL이 있음", key)
		}
	}
	s := &span{
		TraceID: hex.EncodeToString(received.GetTraceId()), SpanID: hex.EncodeToString(received.GetSpanId()),
		ParentID: hex.EncodeToString(received.GetParentSpanId()), StartedAt: at(start), EndedAt: at(end), Model: model,
	}
	if !run {
		return s, nil
	}
	if err := attrs.Validate(nil); err != nil {
		return nil, err
	}
	if id := text(record.BotID); len(id) > maxBotID {
		return nil, fmt.Errorf("%s가 %d바이트를 넘음: %d바이트", record.BotID, maxBotID, len(id))
	}
	s.Bot, s.Trigger, s.TaskKey = text(record.BotID), text(record.Trigger), text(record.TaskKey)
	s.ExecutionStatus, s.DataScope, s.PromptVersion = text(record.ExecutionStatus), text(record.DataScope), text(record.PromptVersion)
	switch cost := attrs[record.CostUSD].(type) {
	case float64:
		if math.IsInf(cost, 0) {
			return nil, errors.New(record.CostUSD + "가 무한대임")
		}
		s.CostUSD = &cost
	case int64:
		s.CostUSD = new(float64(cost))
	}
	s.LatencyMs = s.EndedAt.Sub(s.StartedAt).Milliseconds()
	if latency, ok := attrs[record.LatencyMs].(int64); ok {
		s.LatencyMs = latency
	}
	if verified, ok := attrs[record.Verified].(int64); ok {
		s.Verified = &verified
	}
	if unverified, ok := attrs[record.Unverified].(int64); ok {
		s.Unverified = &unverified
	}
	return s, nil
}

// scalar는 배열이나 맵이면 OTLP의 값을 그대로 돌려줌. 실행의 속성이면 bot-record의 형식 검사가 거부함.
func scalar(value *common.AnyValue) any {
	switch v := value.GetValue().(type) {
	case *common.AnyValue_StringValue:
		return v.StringValue
	case *common.AnyValue_BoolValue:
		return v.BoolValue
	case *common.AnyValue_IntValue:
		return v.IntValue
	case *common.AnyValue_DoubleValue:
		return v.DoubleValue
	default:
		return v
	}
}

func identifies(id []byte, size int) bool {
	return len(id) == size && strings.Trim(string(id), "\x00") != ""
}

func at(nanos uint64) time.Time {
	return time.Unix(int64(nanos/1e9), int64(nanos%1e9)).UTC()
}
