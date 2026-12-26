package endpoint

import (
	"time"

	"ontology/collect/core"
)

// 느린 시간의 기준. 원본은 ops-board rules/slow.yaml이고 go.mod의 버전과 같은지 TestOpsBoardRules가 봄.
const (
	period          = 14 * 24 * time.Hour // lookback_days
	slowMS          = 300                 // levels_ms의 첫 값
	minSlowRequests = 10                  // min_requests_per_hour
)

// maxRevision까지는 version이 다음 창의 끝보다 작음.
const maxRevision = int64(time.Hour)

// derived는 최근 14일의 창에서 계산한 속성. 키는 창의 시작 시각이고 요청이 없던 시간은 키가 없음.
type derived struct {
	P50, P99  map[string]float64
	SlowHours int
}

func properties(windows []Window) derived {
	d := derived{P50: map[string]float64{}, P99: map[string]float64{}}
	for _, w := range windows {
		hour := w.Start.UTC().Format(time.RFC3339)
		d.P50[hour], d.P99[hour] = w.P50, w.P99
		if w.P50 >= slowMS && w.Requests >= minSlowRequests {
			d.SlowHours++
		}
	}
	return d
}

// ref의 ID는 ops-board의 rules.EndpointID와 같음.
func ref(w Window) core.Ref {
	return core.Ref{Type: "Endpoint", ID: "endpoint:" + w.Service + "/" + w.Method + " " + w.Route}
}

// version은 창의 끝에 revision - 1을 나노초로 더한 값. 창의 끝만 쓰면 as_of가 같은 정정본을 이미 반영한 것으로 보고 버림.
func version(w Window) time.Time {
	return w.Start.Add(time.Hour + time.Duration(w.Revision-1))
}

// snapshot은 요청이 있던 마지막 창의 상태.
func snapshot(last Window) core.Snapshot {
	return core.Snapshot{
		System:   "ops_board",
		Version:  version(last),
		Markings: []string{},
		Properties: map[string]any{
			"service":    last.Service,
			"method":     last.Method,
			"route":      last.Route,
			"req_per_h":  float64(last.Requests),
			"error_rate": float64(last.Errors) / float64(last.Requests),
		},
		Links: []core.LinkSet{{Link: "endpoint_of", Ends: []core.LinkEnd{{ID: "service:" + last.Service}}}},
	}
}
