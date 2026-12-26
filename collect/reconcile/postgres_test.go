//go:build integration

package reconcile

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"

	"ontology/collect/core"
	"ontology/collect/github"
	"ontology/internal/pgtest"
)

const temporalCLI = "v1.11.0" // collect/core와 같은 판

var quiet = slog.New(slog.DiscardHandler)

func TestPostgres(t *testing.T) {
	pgtest.Deploy(t)
	w := &world{admin: connect(t, ""), sync: connect(t, "ontology_sync")}
	for name, test := range map[string]func(*testing.T, *world){
		"놓친_웹훅":       testMissedWebhooks,
		"예약":          testSchedule,
		"일부만_읽은_목록":   testPartialList,
		"목록에_없는_객체":   testAbsent,
		"저장소의_표지":     testRepoMarkings,
		"저장소와_함께_지우기": testRepoGone,
		"다시_읽는_상한":    testRereadLimit,
		"속도_제한":       testRateLimit,
		"객체의_실패":      testFailures,
	} {
		t.Run(name, func(t *testing.T) {
			w.exec(t, "TRUNCATE obj_repo, obj_pull_request, obj_commit, obj_check_run, link_check_for, link_pr_in, link_pr_contains")
			test(t, w)
		})
	}
}

type world struct{ admin, sync *pgxpool.Pool }

// connect는 그 역할로 접속한 풀. user가 비면 PG* 환경 변수의 superuser임.
func connect(t *testing.T, user string) *pgxpool.Pool {
	t.Helper()
	c, err := pgxpool.ParseConfig("")
	if err != nil {
		t.Fatal(err)
	}
	c.ConnConfig.Database = pgtest.Database
	if user != "" {
		c.ConnConfig.User, c.ConnConfig.Password = user, pgtest.Password
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func (w *world) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := w.admin.Exec(t.Context(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// want는 sql의 첫 열을 비교함.
func (w *world) want(t *testing.T, sql string, want ...string) {
	t.Helper()
	rows, err := w.admin.Query(t.Context(), sql)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Errorf("%s\n받은 값 %q\n기대값 %q", sql, got, want)
	}
}

const (
	pulls  = "SELECT concat_ws(' ', id, state, markings, CASE WHEN deleted_at IS NOT NULL THEN 'deleted' END) FROM obj_pull_request ORDER BY id"
	checks = "SELECT concat_ws(' ', id, status, markings, CASE WHEN deleted_at IS NOT NULL THEN 'deleted' END) FROM obj_check_run ORDER BY id"
	repos  = "SELECT concat_ws(' ', id, full_name, CASE WHEN deleted_at IS NOT NULL THEN 'deleted' END) FROM obj_repo ORDER BY id"
)

// fake는 유형마다의 목록과 객체의 상태를 들고 있는 출처.
type fake struct {
	list  map[string][]string // 유형마다 목록에 나오는 ID
	cut   error               // 목록을 다 넘긴 뒤에 나는 오류
	state map[string]func() (core.Snapshot, error)
	reads map[string]int
}

func newFake() *fake {
	return &fake{list: map[string][]string{}, state: map[string]func() (core.Snapshot, error){}, reads: map[string]int{}}
}

func (f *fake) Name() string                        { return "github" }
func (f *fake) Refs(core.Event) ([]core.Ref, error) { return nil, nil }
func (f *fake) set(id string, snap core.Snapshot) {
	f.state[id] = func() (core.Snapshot, error) { return snap, nil }
}
func (f *fake) fail(id string, err error) {
	f.state[id] = func() (core.Snapshot, error) { return core.Snapshot{}, err }
}
func (f *fake) job(w *world, typ string) Job { return f.jobs(w)[slices.Index(kinds, typ)] }
func (f *fake) jobs(w *world) []Job          { return GitHub(f, w.sync, quiet) }
func (f *fake) run(t *testing.T, w *world, typ string) (Report, error) {
	return f.job(w, typ).Run(t.Context())
}

var kinds = []string{"Repo", "PullRequest", "Commit", "CheckRun"}

func (f *fake) Fetch(_ context.Context, ref core.Ref) (core.Snapshot, error) {
	f.reads[ref.ID]++
	if get := f.state[ref.ID]; get != nil {
		return get()
	}
	return core.Snapshot{}, core.ErrGone
}

func (f *fake) List(_ context.Context, typ string, _ time.Time, visit func(core.Ref) error) error {
	for _, id := range f.list[typ] {
		if err := visit(core.Ref{Type: typ, ID: id}); err != nil {
			return err
		}
	}
	return f.cut
}

func (f *fake) wants(t *testing.T, w *world, typ string, want Report) {
	t.Helper()
	if got, err := f.run(t, w, typ); err != nil || got != want {
		t.Errorf("%s 재대조 %+v, %v, 기대값 %+v", typ, got, err, want)
	}
}

var updated = time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)

func snapshot(markings []string, properties map[string]any, links ...core.LinkSet) core.Snapshot {
	return core.Snapshot{System: "github", Version: updated, Markings: markings, Properties: properties, Links: links}
}

func pull(state string, markings ...string) core.Snapshot {
	return snapshot(append([]string{}, markings...), map[string]any{"state": state})
}

func repo(name string, markings ...string) core.Snapshot {
	return snapshot(append([]string{}, markings...), map[string]any{"full_name": name})
}

func check(status string, markings ...string) core.Snapshot {
	return snapshot(append([]string{}, markings...), map[string]any{"status": status},
		core.LinkSet{Link: "check_for", Ends: []core.LinkEnd{{ID: "commit:R_1@aa"}}})
}

// 목록의 앞부분만 읽고 실패하면 뒤에 있었을 객체를 확인하지도 지우지도 않음.
func testPartialList(t *testing.T, w *world) {
	f := newFake()
	f.list["Repo"] = []string{"repo:R_1", "repo:R_2"}
	f.set("repo:R_1", repo("acme/one"))
	f.set("repo:R_2", repo("acme/two"))
	f.wants(t, w, "Repo", Report{Listed: 2, Drift: 2})

	broken := errors.New("503")
	f.list["Repo"], f.cut = []string{"repo:R_1"}, broken
	f.fail("repo:R_2", core.ErrGone)
	clear(f.reads)
	if got, err := f.run(t, w, "Repo"); !errors.Is(err, broken) || got != (Report{}) {
		t.Errorf("일부만 읽은 목록의 재대조 %+v, %v", got, err)
	}
	if f.reads["repo:R_2"] > 0 {
		t.Error("목록을 끝까지 읽지 못했는데 없는 객체를 확인함")
	}
	w.want(t, repos, "repo:R_1 acme/one", "repo:R_2 acme/two")
	f.cut = nil
	f.wants(t, w, "Repo", Report{Listed: 1, Drift: 1})
	w.want(t, repos, "repo:R_1 acme/one", "repo:R_2 acme/two deleted")
}

// 목록에서 빠진 객체는 다시 읽어 출처가 없다고 할 때만 지움.
func testAbsent(t *testing.T, w *world) {
	f := newFake()
	f.list["PullRequest"] = []string{"pr:R_1#1", "pr:R_1#2", "pr:R_1#3"}
	f.list["CheckRun"] = []string{"check_run:1", "check_run:2", "check_run:2"} // 한 커밋이 두 PR의 head
	for _, id := range f.list["PullRequest"] {
		f.set(id, pull("open"))
	}
	f.set("check_run:1", check("in_progress"))
	f.set("check_run:2", check("completed"))
	f.wants(t, w, "PullRequest", Report{Listed: 3, Drift: 3})
	f.wants(t, w, "CheckRun", Report{Listed: 2, Drift: 2})

	f.list = map[string][]string{"PullRequest": {"pr:R_1#3"}}
	f.set("pr:R_1#1", pull("merged"))
	f.fail("pr:R_1#2", core.ErrGone)
	f.set("check_run:1", check("completed"))
	clear(f.reads)
	f.wants(t, w, "PullRequest", Report{Listed: 1, Drift: 2})
	f.wants(t, w, "CheckRun", Report{Drift: 1})
	w.want(t, pulls, "pr:R_1#1 merged {}", "pr:R_1#2 open {} deleted", "pr:R_1#3 open {}")
	w.want(t, checks, "check_run:1 completed {}", "check_run:2 completed {}")
	if f.reads["check_run:2"] > 0 {
		t.Error("끝난 체크를 다시 읽음")
	}
	clear(f.reads)
	f.wants(t, w, "PullRequest", Report{Listed: 1})
	if len(f.reads) != 1 {
		t.Errorf("끝난 PR을 다시 읽음: %v", f.reads)
	}
}

// 저장소의 공개 범위가 바뀌면 목록에 없는 닫힌 PR, 옛 커밋, 끝난 체크도 표지를 맞춤.
func testRepoMarkings(t *testing.T, w *world) {
	f := newFake()
	const commit = "commit:R_1@aa"
	f.list = map[string][]string{"Repo": {"repo:R_1"}, "PullRequest": {"pr:R_1#1"}, "Commit": {commit}, "CheckRun": {"check_run:1"}}
	put := func(state string, markings ...string) {
		f.set("repo:R_1", repo("acme/api", markings...))
		f.set("pr:R_1#1", pull(state, markings...))
		f.set(commit, snapshot(append([]string{}, markings...), map[string]any{"sha": "aa"}))
		f.set("check_run:1", check("completed", markings...))
	}
	put("merged", "repo:R_1")
	for _, typ := range kinds {
		f.wants(t, w, typ, Report{Listed: 1, Drift: 1})
	}
	put("merged") // 공개로 바꿈
	f.list = map[string][]string{"Repo": {"repo:R_1"}}
	f.wants(t, w, "Repo", Report{Listed: 1, Drift: 1})
	for _, typ := range kinds[1:] {
		f.wants(t, w, typ, Report{Drift: 1})
		f.wants(t, w, typ, Report{})
	}
	w.want(t, pulls, "pr:R_1#1 merged {}")
	w.want(t, checks, "check_run:1 completed {}")
	w.want(t, "SELECT markings::text FROM obj_commit", "{}")
}

// 저장소가 사라지면 딸린 객체도 지우고, 다시 보이면 되살림.
func testRepoGone(t *testing.T, w *world) {
	f := newFake()
	f.list = map[string][]string{"Repo": {"repo:R_1"}, "PullRequest": {"pr:R_1#1", "pr:R_1#2"}}
	f.set("repo:R_1", repo("acme/api"))
	f.set("pr:R_1#1", pull("merged"))
	f.set("pr:R_1#2", pull("closed"))
	f.wants(t, w, "Repo", Report{Listed: 1, Drift: 1})
	f.wants(t, w, "PullRequest", Report{Listed: 2, Drift: 2})

	visible := f.state
	f.list, f.state = map[string][]string{}, map[string]func() (core.Snapshot, error){}
	f.wants(t, w, "Repo", Report{Drift: 1})
	f.wants(t, w, "PullRequest", Report{Drift: 2})
	w.want(t, pulls, "pr:R_1#1 merged {} deleted", "pr:R_1#2 closed {} deleted")
	f.wants(t, w, "PullRequest", Report{})

	f.list, f.state = map[string][]string{"Repo": {"repo:R_1"}}, visible
	delete(f.state, "pr:R_1#2") // 저장소는 돌아왔지만 이 PR은 없음
	f.wants(t, w, "Repo", Report{Listed: 1, Drift: 1})
	f.wants(t, w, "PullRequest", Report{Drift: 1})
	w.want(t, pulls, "pr:R_1#1 merged {}", "pr:R_1#2 closed {} deleted")
	clear(f.reads)
	f.wants(t, w, "PullRequest", Report{})
	if len(f.reads) > 0 {
		t.Errorf("없는 것을 확인한 객체를 또 읽음: %v", f.reads)
	}
}

func testRereadLimit(t *testing.T, w *world) {
	const extra = 3
	w.exec(t, `INSERT INTO obj_repo (id, source_system, source_version, observed_at, markings) VALUES ('repo:R_1', 'github', '1', now(), '{}')`)
	w.exec(t, `INSERT INTO obj_pull_request (id, source_system, source_version, observed_at, markings, state)
		SELECT 'pr:R_1#' || n, 'github', '1', now(), '{repo:R_1}', 'closed' FROM generate_series(1, $1::int) n`, rereadLimit+extra)
	f := newFake()
	for n := range rereadLimit + extra {
		f.set(fmt.Sprintf("pr:R_1#%d", n+1), pull("closed"))
	}
	f.wants(t, w, "PullRequest", Report{Drift: rereadLimit, Left: extra})
	f.wants(t, w, "PullRequest", Report{Drift: extra})
}

// 속도 제한은 실패로 세지 않고 출처가 정한 시간 뒤에 이어 감.
func testRateLimit(t *testing.T, w *world) {
	f := newFake()
	f.list["Repo"] = []string{"repo:R_1"}
	limited := true
	f.state["repo:R_1"] = func() (core.Snapshot, error) {
		if limited {
			limited = false
			return core.Snapshot{}, &core.RetryAfterError{Wait: time.Millisecond, Err: errors.New("요청이 많음")}
		}
		return repo("acme/api"), nil
	}
	f.wants(t, w, "Repo", Report{Listed: 1, Drift: 1})

	limited = true
	f.state["repo:R_1"] = func() (core.Snapshot, error) {
		return core.Snapshot{}, &core.RetryAfterError{Wait: time.Hour, Err: errors.New("요청이 많음")}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, err := f.job(w, "Repo").Run(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("기다리는 중에 멈춘 재대조: %v", err)
	}
}

func testFailures(t *testing.T, w *world) {
	f := newFake()
	f.list["Repo"] = []string{"repo:R_1", "repo:R_2", "repo:R_3"}
	for _, id := range f.list["Repo"] {
		f.set(id, repo("before"))
	}
	f.wants(t, w, "Repo", Report{Listed: 3, Drift: 3})
	f.fail("repo:R_1", errors.New("502"))
	f.fail("repo:R_2", core.ErrInvalid)
	f.set("repo:R_3", repo("after"))
	f.wants(t, w, "Repo", Report{Listed: 3, Drift: 1, Invalid: 1, Failed: 1}) // 쓰지 못한 객체를 없는 객체로 또 세지 않음
	w.want(t, repos, "repo:R_1 before", "repo:R_2 before", "repo:R_3 after")

	f.list["Repo"] = nil
	for n := range giveUpAfter + 1 {
		id := fmt.Sprintf("repo:D_%02d", n)
		f.list["Repo"] = append(f.list["Repo"], id)
		f.fail(id, errors.New("503"))
	}
	clear(f.reads)
	got, err := f.run(t, w, "Repo")
	if err == nil || got.Failed != giveUpAfter || len(f.reads) != giveUpAfter {
		t.Errorf("출처 장애의 재대조 %+v, %v, 읽은 객체 %d개", got, err, len(f.reads))
	}
	w.want(t, repos, "repo:R_1 before", "repo:R_2 before", "repo:R_3 after")
}

// gitHubAPI는 재대조가 부르는 GitHub의 REST 목록과 GraphQL에 지금 상태를 돌려주는 전송.
type gitHubAPI struct {
	mu    sync.Mutex
	repo  string            // 저장소의 이름
	pulls map[int]string    // 번호마다의 상태
	runs  map[string]string // 체크의 node_id마다의 상태
}

func (g *gitHubAPI) change(do func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	do()
}

const (
	head  = "6511e82e41550706ca2ec89448304448cbd2a9d7"
	stamp = "2026-12-24T00:00:00Z"
)

type object = map[string]any

func (g *gitHubAPI) RoundTrip(req *http.Request) (*http.Response, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	var body any
	switch path := req.URL.Path; {
	case strings.HasSuffix(path, "/access_tokens"):
		permissions := object{}
		for _, name := range []string{"actions", "checks", "contents", "issues", "metadata", "pull_requests"} {
			permissions[name] = "read"
		}
		body = object{"token": "t", "expires_at": time.Now().Add(time.Hour), "permissions": permissions}
	case path == "/installation/repositories":
		body = object{"repositories": []object{{"node_id": "R_1", "full_name": g.repo}}}
	case strings.HasSuffix(path, "/pulls"):
		open := []object{}
		for number, state := range g.pulls {
			if state == "OPEN" {
				open = append(open, object{"number": number, "head": object{"sha": head}})
			}
		}
		body = open
	case strings.HasSuffix(path, "/commits"):
		body = []object{{"sha": head}}
	case strings.HasSuffix(path, "/check-runs"):
		runs := []object{}
		for id := range g.runs {
			runs = append(runs, object{"node_id": id})
		}
		body = object{"check_runs": runs}
	case path == "/graphql":
		var ask struct {
			Query     string
			Variables struct {
				ID, SHA string
				Number  int
			}
		}
		if err := json.NewDecoder(req.Body).Decode(&ask); err != nil {
			return nil, err
		}
		repository := object{"id": "R_1", "nameWithOwner": g.repo, "visibility": "PUBLIC", "updatedAt": stamp}
		body = object{"data": object{"node": repository}}
		switch v := ask.Variables; {
		case strings.Contains(ask.Query, "...on CheckRun"):
			body = object{"data": object{"node": object{"databaseId": 1, "name": "verify", "status": g.runs[v.ID], "repository": repository,
				"checkSuite": object{"createdAt": stamp, "commit": object{"oid": head}}}}}
		case v.SHA != "":
			repository["object"] = object{"message": "제목", "committedDate": stamp}
		case v.Number > 0 && g.pulls[v.Number] == "":
			body = object{"data": object{"node": nil}, "errors": []object{{"type": "NOT_FOUND", "path": []string{"node", "pullRequest"}}}}
		case v.Number > 0:
			repository["pullRequest"] = object{"title": "제목", "state": g.pulls[v.Number], "updatedAt": stamp, "headRefOid": head}
		}
	default:
		return nil, fmt.Errorf("모르는 요청 %s", req.URL)
	}
	data, err := json.Marshal(body)
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(data)), Request: req}, err
}

func newGitHub(t *testing.T, api http.RoundTripper) *github.Source {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	source, err := github.New(github.Config{AppID: "1", InstallationID: "2", HTTP: api,
		PrivateKey: pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})})
	if err != nil {
		t.Fatal(err)
	}
	source.Person = func(context.Context, string) (string, error) { return "", nil }
	return source
}

// startTemporal은 이 테스트만 쓰는 개발 서버.
func startTemporal(t *testing.T) client.Client {
	t.Helper()
	server, err := testsuite.StartDevServer(t.Context(), testsuite.DevServerOptions{
		CachedDownload: testsuite.CachedDownload{Version: temporalCLI},
		ClientOptions:  &client.Options{},
		LogLevel:       "error",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.Stop(); err != nil {
			t.Error(err)
		}
	})
	return server.Client()
}

// start는 Run을 띄우고, 멈추는 함수를 돌려줌.
func start(t *testing.T, c client.Client, meters *sdkmetric.MeterProvider, jobs []Job) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, c, client.DefaultNamespace, meters, jobs, quiet) }()
	return sync.OnceFunc(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run: %v", err)
		}
	})
}

// result는 예약이 n번째로 시작한 실행이 끝나기를 기다려 결과를 돌려줌.
func result(t *testing.T, c client.Client, id string, n int) (report Report) {
	t.Helper()
	for range 1200 {
		about, err := c.ScheduleClient().GetHandle(t.Context(), id).Describe(t.Context())
		if err == nil && about.Info.NumActions >= n {
			last := about.Info.RecentActions[len(about.Info.RecentActions)-1].StartWorkflowResult
			if err := c.GetWorkflow(t.Context(), last.WorkflowID, last.FirstExecutionRunID).Get(t.Context(), &report); err != nil {
				t.Fatalf("%s: %v", id, err)
			}
			return report
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("120초 안에 %s가 %d번 실행되지 않음", id, n)
	return report
}

// drifts는 유형마다의 ontology_reconcile_drift_total.
func drifts(t *testing.T, reader sdkmetric.Reader) map[string]int64 {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if m.Name != "ontology_reconcile_drift_total" || !ok || !sum.IsMonotonic {
				t.Fatalf("모르는 지표 %+v", m)
			}
			for _, point := range sum.DataPoints {
				source, _ := point.Attributes.Value("source")
				typ, _ := point.Attributes.Value("type")
				got[source.AsString()+" "+typ.AsString()] = point.Value
			}
		}
	}
	return got
}

// 이벤트가 하나도 오지 않은 변경을 예약된 재대조가 고치고 그 수가 지표로 나옴. 실제 GitHub 수집기와 Temporal 서버를 씀.
func testMissedWebhooks(t *testing.T, w *world) {
	c := startTemporal(t)
	api := &gitHubAPI{repo: "acme/api", pulls: map[int]string{1: "OPEN", 2: "OPEN", 3: "OPEN"}, runs: map[string]string{"CR_1": "IN_PROGRESS"}}
	reader := sdkmetric.NewManualReader()
	jobs := GitHub(newGitHub(t, api), w.sync, quiet)
	defer start(t, c, sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)), jobs)()

	runs := 0
	all := func(want map[string]Report) {
		t.Helper()
		runs++
		for _, job := range jobs {
			if runs > 1 {
				if err := c.ScheduleClient().GetHandle(t.Context(), job.ID()).Trigger(t.Context(), client.ScheduleTriggerOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			if got := result(t, c, job.ID(), runs); got != want[job.Type] {
				t.Errorf("%d번째 %s %+v, 기대값 %+v", runs, job.Type, got, want[job.Type])
			}
		}
	}
	all(map[string]Report{"Repo": {Listed: 1, Drift: 1}, "PullRequest": {Listed: 3, Drift: 3}, "Commit": {Listed: 1, Drift: 1}, "CheckRun": {Listed: 1, Drift: 1}})
	w.want(t, repos, "repo:R_1 acme/api")

	api.change(func() { // 웹훅이 모두 유실됨
		api.repo = "acme/renamed"
		api.pulls[1] = "MERGED"
		delete(api.pulls, 2)
		api.pulls[4] = "OPEN"
		api.runs["CR_1"] = "COMPLETED"
	})
	all(map[string]Report{"Repo": {Listed: 1, Drift: 1}, "PullRequest": {Listed: 2, Drift: 4}, "Commit": {Listed: 1, Drift: 1}, "CheckRun": {Listed: 1, Drift: 1}})
	w.want(t, repos, "repo:R_1 acme/renamed")
	w.want(t, pulls, "pr:R_1#1 merged {}", "pr:R_1#2 open {} deleted", "pr:R_1#3 open {}", "pr:R_1#4 open {}")
	w.want(t, checks, "check_run:CR_1 completed {}")

	all(map[string]Report{"Repo": {Listed: 1}, "PullRequest": {Listed: 2}, "Commit": {Listed: 1}, "CheckRun": {Listed: 1}}) // 고칠 것이 없으면 늘지 않음
	want := map[string]int64{"github Repo": 2, "github PullRequest": 7, "github Commit": 2, "github CheckRun": 2}
	if got := drifts(t, reader); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("지표 %v, 기대값 %v", got, want)
	}
}

// 다시 배포해도 사람이 멈춘 예약은 멈춰 있고 주기는 코드의 값으로 돌아옴. 실패한 실행이 고친 수도 지표에 남음.
func testSchedule(t *testing.T, _ *world) {
	c := startTemporal(t)
	reader := sdkmetric.NewManualReader()
	meters := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	ran := make(chan struct{}, 10)
	job := Job{Source: "gateway:edge-1", Type: "IpBlock", Run: func(context.Context) (Report, error) {
		ran <- struct{}{}
		return Report{Drift: 2}, errors.New("목록이 잘림")
	}}
	stop := start(t, c, meters, []Job{job})
	<-ran
	for range 100 {
		if drifts(t, reader)["gateway:edge-1 IpBlock"] == 2 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if got := drifts(t, reader); got["gateway:edge-1 IpBlock"] != 2 {
		t.Errorf("지표 %v", got)
	}
	stop()

	handle := c.ScheduleClient().GetHandle(t.Context(), "reconcile-gateway:edge-1-IpBlock")
	if err := ensureSchedule(t.Context(), c, client.DefaultNamespace, job); err != nil {
		t.Fatal(err)
	}
	if about, err := handle.Describe(t.Context()); err != nil || about.Info.LastUpdateAt.Unix() > 0 {
		t.Fatalf("같은 정의인데 고침 %+v, %v", about, err)
	}
	if err := handle.Pause(t.Context(), client.SchedulePauseOptions{Note: "점검"}); err != nil {
		t.Fatal(err)
	}
	err := handle.Update(t.Context(), client.ScheduleUpdateOptions{DoUpdate: func(in client.ScheduleUpdateInput) (*client.ScheduleUpdate, error) {
		schedule := in.Description.Schedule
		schedule.Spec = &client.ScheduleSpec{Intervals: []client.ScheduleIntervalSpec{{Every: 24 * time.Hour}}}
		return &client.ScheduleUpdate{Schedule: &schedule}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	stop = start(t, c, meters, []Job{job})
	defer stop()
	for range 100 {
		about, err := handle.Describe(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if about.Schedule.Spec.Intervals[0].Every == 15*time.Minute {
			if state := about.Schedule.State; !state.Paused || state.Note != "점검" {
				t.Errorf("다시 띄운 뒤의 상태 %+v", state)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Error("예약의 주기가 코드의 값으로 돌아오지 않음")
}
