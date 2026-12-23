package ops

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"ontology/collect/core"
	"ontology/defs"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// serve는 응답 하나를 돌려주는 가짜 Alertmanager와 그 어댑터.
func serve(t *testing.T, status int, header http.Header, body []byte) *Alertmanager {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/am/api/v2/alerts" || r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("요청 %s %s", r.Method, r.URL.Path)
		}
		maps.Copy(w.Header(), header)
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := NewAlertmanager(server.URL+"/am", token, "team=security")
	if err != nil {
		t.Fatal(err)
	}
	return a
}

const (
	sloKey   = "7eebe8cecd1e5486/1798045096370"
	loginKey = "f5c3c869cc7442f6/1798045096370"
)

// testdata의 응답은 Alertmanager 0.35.1에서 받음. 웹훅은 나노초, 조회는 밀리초로 와도 같은 객체여야 함.
func TestAlertmanager(t *testing.T) {
	a := serve(t, http.StatusOK, nil, fixture(t, "alerts.json"))
	for _, name := range []string{"webhook_firing.json", "webhook_resolved.json"} {
		refs, err := Alerts(a, nil).Refs(core.Event{Source: "alertmanager", Body: fixture(t, name)})
		if want := []core.Ref{{Type: "Alert", ID: "alert:" + sloKey}}; err != nil || !slices.Equal(refs, want) {
			t.Errorf("%s: %v, %v", name, refs, err)
		}
	}
	got, err := a.List(t.Context(), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, []string{sloKey, loginKey}) {
		t.Fatalf("알림 %v", keys)
	}
	slo, login := got[sloKey], got[loginKey]
	if p := slo.Properties; p["rule"] != "slo-burn" || p["severity"] != "page" || p["fingerprint"] != "7eebe8cecd1e5486" || p["resolved_at"] != nil {
		t.Errorf("속성 %v", p)
	}
	if fired := time.Date(2026, 12, 23, 16, 58, 16, 370e6, time.UTC); !slo.Version.Equal(fired) || !slo.Properties["fired_at"].(time.Time).Equal(fired) {
		t.Errorf("버전 %v, 울린 시각 %v", slo.Version, slo.Properties["fired_at"])
	}
	if ends := slo.Links[0].Ends; len(ends) != 1 || ends[0].ID != "service:demo-shop" {
		t.Errorf("가리키는 대상 %v", ends)
	}
	if slo.Markings == nil || len(slo.Markings) > 0 || !slices.Equal(login.Markings, []string{"security"}) {
		t.Errorf("표지 %v, %v", slo.Markings, login.Markings)
	}
	if one, err := a.Get(t.Context(), loginKey); err != nil || one.Properties["rule"] != "login-flood" {
		t.Errorf("하나 읽기 %v, %v", one, err)
	}
	if _, err := a.Get(t.Context(), "f5c3c869cc7442f6/1"); !errors.Is(err, core.ErrGone) {
		t.Errorf("없는 알림: %v", err)
	}
}

// 읽지 못한 목록을 빈 목록으로 보면 모든 알림이 해소로 적힘.
func TestAlertmanager_FailureIsNotEmpty(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		body   string
	}{
		"장애":    {http.StatusServiceUnavailable, `[]`},
		"인증 실패": {http.StatusUnauthorized, `[]`},
		"없는 경로": {http.StatusNotFound, `[]`},
		"잘린 응답": {http.StatusOK, `[{"fingerprint": "a"`},
		"null":  {http.StatusOK, `null`},
		"다른 모양": {http.StatusOK, `{"status": "error"}`},
		"지문 없음": {http.StatusOK, `[{"startsAt": "2026-12-23T00:00:00Z"}]`},
		"시각 없음": {http.StatusOK, `[{"fingerprint": "a"}]`},
	} {
		_, err := serve(t, c.status, nil, []byte(c.body)).Get(t.Context(), sloKey)
		if err == nil || errors.Is(err, core.ErrGone) || errors.Is(err, core.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, err := serve(t, http.StatusTooManyRequests, http.Header{"Retry-After": {"7"}}, nil).Get(t.Context(), sloKey)
	var later *core.RetryAfterError
	if !errors.As(err, &later) || later.Wait != 7*time.Second {
		t.Errorf("요청이 많음: %v", err)
	}
}

func TestNewAlertmanager_RejectsBadSetup(t *testing.T) {
	for _, c := range [][3]string{
		{"alertmanager:9093", "", "team=security"},
		{"https://user:pw@alertmanager.example", "", "team=security"},
		{"http://alertmanager.example", "/token", "team=security"}, // 토큰이 평문으로 나감
		{"https://alertmanager.example", "", ""},
		{"https://alertmanager.example", "", "team="},
	} {
		if _, err := NewAlertmanager(c[0], c[1], c[2]); err == nil || strings.Contains(err.Error(), "pw") {
			t.Errorf("%q: %v", c, err)
		}
	}
	for _, c := range [][2]string{{"http://alertmanager.example:9093", ""}, {"http://127.0.0.1:9093", "/token"}, {"https://alertmanager.example", "/token"}} {
		if _, err := NewAlertmanager(c[0], c[1], "team=security"); err != nil {
			t.Errorf("%q: %v", c, err)
		}
	}
}

func TestRefs(t *testing.T) {
	alerts, incidents := Alerts(&Alertmanager{}, nil), Incidents(File[Incident]{Source: "incident"})
	if refs, err := incidents.Refs(core.Event{Source: "incident", Body: []byte(`{"id": "INC-1", "title": "본문의 제목"}`)}); err != nil ||
		!slices.Equal(refs, []core.Ref{{Type: "Incident", ID: "incident:INC-1"}}) {
		t.Errorf("장애 이벤트: %v, %v", refs, err)
	}
	for _, source := range []*Source{alerts, incidents} {
		if refs, err := source.Refs(core.Event{Source: "github", Body: []byte(`{"id": "1"}`)}); err != nil || len(refs) > 0 {
			t.Errorf("%s가 다른 출처의 이벤트를 읽음: %v, %v", source.Name(), refs, err)
		}
	}
	for source, bodies := range map[*Source][]string{
		alerts:    {`[]`, `{"alerts": []}`, `{"alerts": [{"fingerprint": "a"}]}`, `{"alerts": [{"startsAt": "2026-12-23T00:00:00Z"}]}`},
		incidents: {`[]`, `{}`},
	} {
		for _, body := range bodies {
			e := core.Event{Source: map[string]string{"alert": "alertmanager", "incident": "incident"}[source.Name()], Body: []byte(body)}
			if refs, err := source.Refs(e); err == nil {
				t.Errorf("%s의 %s: %v", source.Name(), body, refs)
			}
		}
	}
}

func TestAlert_On(t *testing.T) {
	for want, a := range map[string]Alert{
		"":                              {Route: "/orders", Method: "GET"},
		"service:api":                   {Service: "api", Route: "/orders"},
		"endpoint:api/GET /orders/{id}": {Service: "api", Method: "GET", Route: "/orders/{id}"},
	} {
		got := ""
		for _, end := range a.Snapshot().Links[0].Ends {
			got += end.ID
		}
		if got != want {
			t.Errorf("%+v가 가리키는 대상 %q, 기대값 %q", a, got, want)
		}
	}
}

func validator(t *testing.T, name string) *defs.Validator {
	t.Helper()
	schema, err := os.ReadFile("../../schema/" + name)
	if err != nil {
		t.Fatal(err)
	}
	v, err := defs.NewValidator(schema)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func definitions(t *testing.T) defs.Set {
	t.Helper()
	set, err := validator(t, "ontology.v1.json").LoadSet(os.DirFS("../.."))
	if err != nil {
		t.Fatal(err)
	}
	return set
}

// 수집기는 정의가 맡긴 속성과 링크를 빠짐없이 쓰고 다른 것은 쓰지 않음.
func TestSnapshot_MatchesDefinitions(t *testing.T) {
	set := definitions(t)
	for _, c := range []struct {
		source *Source
		snap   core.Snapshot
		absent []string // 도구에 없어 아직 채우지 않는 속성
	}{
		{Alerts(nil, nil), Alert{}.Snapshot(), []string{"noise_votes", "reactions"}},
		{Incidents(nil), Incident{Alerts: []string{}}.Snapshot(), nil},
		{Deploys(nil), Deploy{Commits: []string{}}.Snapshot(), nil},
	} {
		var props, links []string
		writer := defs.Writer("source:" + c.source.Name())
		for _, o := range set.Objects {
			for name, p := range o.Properties {
				if o.Name == c.source.kind && p.Writer == writer && !slices.Contains([]string{"id", "source_system", "source_version", "observed_at", "deleted_at", "markings"}, name) {
					props = append(props, name)
				}
			}
			if o.Name == c.source.kind && o.IDPrefix+":" != c.source.prefix {
				t.Errorf("%s의 ID 앞머리 %q, 기대값 %q", o.Name, c.source.prefix, o.IDPrefix)
			}
		}
		for _, l := range set.Links {
			if l.Writer == writer {
				links = append(links, l.Name)
			}
		}
		written := append(slices.Collect(maps.Keys(c.snap.Properties)), c.absent...)
		var linked []string
		for _, l := range c.snap.Links {
			linked = append(linked, l.Link)
		}
		slices.Sort(props)
		slices.Sort(written)
		slices.Sort(links)
		slices.Sort(linked)
		if !slices.Equal(props, written) || !slices.Equal(links, linked) {
			t.Errorf("%s: 속성 %v, 정의 %v. 링크 %v, 정의 %v", c.source.Name(), written, props, linked, links)
		}
	}
}

func TestFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "deploys.json")
	source := Deploys(File[Deploy]{Source: "deploy", Path: path})
	fetch := func(content, id string) (core.Snapshot, error) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return source.Fetch(context.Background(), core.Ref{Type: "Deploy", ID: "deploy:" + id})
	}
	const one = `[{"id": "7", "updated_at": "2026-12-23T00:00:00Z", "service": "api", "env": "dev", "started_at": "2026-12-23T00:00:00Z", "markings": []}]`
	snap, err := fetch(one, "7")
	if err != nil || snap.Properties["env"] != "dev" || snap.Properties["result"] != nil || len(snap.Links) != 1 || snap.Links[0].Ends[0].ID != "service:api" {
		t.Errorf("배포 %+v, %v", snap, err)
	}
	if _, err := fetch(one, "8"); !errors.Is(err, core.ErrGone) {
		t.Errorf("없는 배포: %v", err)
	}
	for _, broken := range []string{"", "null", `{}`, one[:40], `[{"env": "dev"}]`} {
		if _, err := fetch(broken, "7"); err == nil || errors.Is(err, core.ErrGone) {
			t.Errorf("%q: %v", broken, err)
		}
	}
}
