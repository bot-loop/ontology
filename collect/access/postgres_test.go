//go:build integration

package access

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"

	"ontology/collect/github"
	"ontology/internal/pgtest"
)

const temporalCLI = "v1.11.0" // collect/core와 같은 판

func TestPostgres(t *testing.T) {
	pgtest.Deploy(t)
	e := env{t, connect(t, "ontology_sync"), connect(t, "ontology_api"), connect(t, "")}
	for name, test := range map[string]func(env){
		"권한_회수":     testRevoke,
		"실패하면_그대로":  testFailure,
		"늦게_온_목록":   testLate,
		"만료":        testExpiry,
		"공개에서_비공개로": testClosed,
		"로그인":       testLogins,
		"권한":        testPrivileges,
		"예약":        testSchedule,
	} {
		t.Run(name, func(t *testing.T) {
			e := env{t, e.sync, e.api, e.admin}
			e.exec(`TRUNCATE repo_access, obj_repo, obj_pull_request, obj_commit, obj_check_run, obj_finding, obj_issue, obj_person,
				obj_repo_history, link_check_for, link_finding_on, link_issue_in`)
			test(e)
		})
	}
}

// env는 수집기, 판정하는 API, superuser의 접속.
type env struct {
	*testing.T
	sync, api, admin *pgxpool.Pool
}

func connect(t *testing.T, user string) *pgxpool.Pool {
	t.Helper()
	config, err := pgxpool.ParseConfig("")
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.Database = pgtest.Database
	if user != "" {
		config.ConnConfig.User, config.ConnConfig.Password = user, pgtest.Password
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func (e env) exec(sql string, args ...any) {
	e.Helper()
	if _, err := e.admin.Exec(e.Context(), sql, args...); err != nil {
		e.Fatalf("%s: %v", sql, err)
	}
}

// query는 첫 열을 쉼표로 이은 글.
func (e env) query(sql string, args ...any) string {
	e.Helper()
	rows, err := e.admin.Query(e.Context(), sql, args...)
	if err != nil {
		e.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		e.Fatalf("%s: %v", sql, err)
	}
	return strings.Join(got, ",")
}

// person은 GitHub 로그인이 이름과 같은 사람을 만듦.
func (e env) person(name, login string) {
	e.Helper()
	e.exec("INSERT INTO obj_person (id, source_system, source_version, observed_at, markings, github_login, active) VALUES ($1, 'idp', '1', now(), '{}', $2, true)", "person:"+name, login)
}

func (e env) object(table, id, columns, values string) {
	e.Helper()
	e.exec("INSERT INTO obj_"+table+" (id, source_system, source_version, observed_at, markings"+columns+") VALUES ($1, 'github', '1', now(), '{}'"+values+")", id)
}

func (e env) run(src Source, want Report) {
	e.Helper()
	got, err := Sync(e.Context(), e.sync, src, slog.New(slog.DiscardHandler))
	wantReport(e.T, got, err, want)
}

// passes는 사람이 통과하는 표지를 API의 역할로 읽어 견줌. want는 쉼표로 이은 글.
func (e env) passes(person, want string) {
	e.Helper()
	var got []string
	if err := e.api.QueryRow(e.Context(), "SELECT person_markings($1)", "person:"+person).Scan(&got); err != nil {
		e.Fatal(err)
	}
	if strings.Join(got, ",") != want {
		e.Errorf("%s이 통과하는 표지 %q, 기대값 %q", person, got, want)
	}
}

// listed는 저장소마다 계정 목록이 정해진 출처.
func listed(readers map[string][]string, repos ...github.Repo) *fakeSource {
	src := &fakeSource{repos: repos, answers: map[string][]answer{}}
	for _, repo := range repos {
		src.answers[repo.ID] = []answer{{logins: readers[repo.ID]}}
	}
	return src
}

func testRevoke(e env) {
	e.person("a", "a")
	e.person("b", "b")
	repo := repos("1")
	e.run(listed(map[string][]string{"repo:1": {"a", "b"}}, repo...), Report{Repos: 1})
	e.passes("a", "repo:1")
	e.passes("b", "repo:1")
	e.run(listed(map[string][]string{"repo:1": {"a"}}, repo...), Report{Repos: 1})
	e.passes("a", "repo:1")
	e.passes("b", "")
	e.run(listed(map[string][]string{"repo:1": {}}, repo...), Report{Repos: 1}) // 비어 있는 성공 응답
	e.passes("a", "")
}

func testFailure(e env) {
	for _, name := range []string{"a", "b", "c"} {
		e.person(name, name)
	}
	src := listed(map[string][]string{"repo:1": {"a", "b"}, "repo:2": {"a"}}, repos("1", "2")...)
	e.run(src, Report{Repos: 2})
	src.answers["repo:1"] = []answer{{logins: []string{"a", "c"}, err: errors.New("둘째 쪽 502")}}
	src.answers["repo:2"] = []answer{{logins: []string{"c"}}}
	before := e.query("SELECT a::text FROM repo_access a WHERE repo = 'repo:1'")
	e.run(src, Report{Repos: 2, Failed: 1})
	e.passes("a", "repo:1")
	e.passes("b", "repo:1")
	e.passes("c", "repo:2")
	if after := e.query("SELECT a::text FROM repo_access a WHERE repo = 'repo:1'"); after != before {
		e.Errorf("실패한 뒤의 행 %s, 앞의 행 %s", after, before)
	}
	src.reposErr = errors.New("502")
	if _, err := Sync(e.Context(), e.sync, src, slog.New(slog.DiscardHandler)); !errors.Is(err, src.reposErr) {
		e.Errorf("저장소의 목록을 읽지 못함: %v", err)
	}
	e.passes("a", "repo:1")
	e.passes("c", "repo:2")
}

// 넓은 목록을 먼저 읽고 늦게 저장함. 그 사이에 권한을 거둔 목록이 저장됨.
func testLate(e env) {
	e.person("a", "a")
	e.person("b", "b")
	db, repo := postgres{e.sync}, repos("1")[0]
	early, err := db.now(e.Context())
	if err != nil {
		e.Fatal(err)
	}
	e.run(listed(map[string][]string{"repo:1": {"a"}}, repo), Report{Repos: 1})
	open := repo
	open.Visibility = "public"
	if linked, err := db.save(e.Context(), open, []string{"a", "b"}, early); err != nil || linked != 2 {
		e.Errorf("늦은 저장: %d, %v", linked, err)
	}
	e.passes("a", "repo:1")
	e.passes("b", "")
	if got := e.query("SELECT visibility FROM repo_access"); got != "private" {
		e.Errorf("공개 범위 %s", got)
	}
	// 앞선 시계가 적은 시각이 뒤의 저장을 막지 못함
	if _, err := db.save(e.Context(), repo, []string{"a", "b"}, time.Now().Add(time.Hour)); err != nil {
		e.Fatal(err)
	}
	e.run(listed(map[string][]string{"repo:1": {"a"}}, repo), Report{Repos: 1})
	e.passes("b", "")
}

func testExpiry(e env) {
	e.person("a", "a")
	e.object("repo", "repo:1", ", visibility", ", 'private'")
	src := listed(map[string][]string{"repo:1": {"a"}}, repos("1")...)
	e.run(src, Report{Repos: 1, Marked: 1})
	src.reposErr = errors.New("502")
	stale := func(ago string, want int64) {
		e.Helper()
		e.exec("UPDATE repo_access SET read_at = now() - $1::text::interval", ago)
		if report, err := Sync(e.Context(), e.sync, src, slog.New(slog.DiscardHandler)); err == nil || report.Stale != want {
			e.Errorf("%s 전에 읽은 목록: %+v, %v", ago, report, err)
		}
	}
	stale("50 minutes", 0)
	stale("23 hours", 1)
	e.passes("a", "repo:1")
	stale("25 hours", 1)
	e.passes("a", "")

	// 목록이 한 번도 없는 저장소는 저장소가 바뀐 때부터 셈
	e.exec("TRUNCATE repo_access")
	if report, _ := Sync(e.Context(), e.sync, src, slog.New(slog.DiscardHandler)); report.Stale != 0 {
		e.Errorf("새 저장소: %+v", report)
	}
	e.exec("ALTER TABLE obj_repo DISABLE TRIGGER keep_history")
	e.exec("UPDATE obj_repo SET valid_from = now() - interval '2 hours'")
	e.exec("ALTER TABLE obj_repo ENABLE TRIGGER keep_history")
	if report, _ := Sync(e.Context(), e.sync, src, slog.New(slog.DiscardHandler)); report.Stale != 1 {
		e.Errorf("목록이 없는 오래된 저장소: %+v", report)
	}
	e.exec("UPDATE obj_repo SET deleted_at = now()")
	if report, _ := Sync(e.Context(), e.sync, src, slog.New(slog.DiscardHandler)); report.Stale != 0 {
		e.Errorf("지운 저장소: %+v", report)
	}
}

func testClosed(e env) {
	for _, node := range []string{"1", "2"} {
		e.object("repo", "repo:"+node, ", visibility", ", 'public'")
		e.object("pull_request", "pr:"+node+"#7", "", "")
		e.object("commit", "commit:"+node+"@a", "", "")
		e.object("check_run", "check_run:"+node, "", "")
		e.object("finding", "finding:"+node, "", "")
		e.object("issue", "issue:"+node, ", tracker", ", 'github'")
		e.exec("INSERT INTO link_check_for (from_id, to_id, source_version, observed_at) VALUES ($1, $2, '1', now())", "check_run:"+node, "commit:"+node+"@a")
		e.exec("INSERT INTO link_finding_on (from_id, to_id, source_version, observed_at) VALUES ($1, $2, '1', now())", "finding:"+node, "pr:"+node+"#7")
		e.exec("INSERT INTO link_issue_in (from_id, to_id, source_version, observed_at) VALUES ($1, $2, '1', now())", "issue:"+node, "repo:"+node)
	}
	e.exec("UPDATE obj_finding SET markings = '{team:a}' WHERE id = 'finding:1'")
	e.object("check_run", "check_run:unlinked", "", "")
	open := func(names ...string) []github.Repo {
		list := repos(names...)
		for i := range list {
			list[i].Visibility = "public"
		}
		return list
	}
	src := listed(nil, open("1", "2")...)
	e.run(src, Report{Repos: 2})
	src.repos = append(repos("1"), open("2")...) // obj_repo는 아직 공개. 웹훅을 놓친 것
	e.run(src, Report{Repos: 2, Marked: 6})
	got := e.query(`SELECT id || markings::text FROM (SELECT id, markings FROM obj_repo UNION ALL SELECT id, markings FROM obj_pull_request
		UNION ALL SELECT id, markings FROM obj_commit UNION ALL SELECT id, markings FROM obj_check_run
		UNION ALL SELECT id, markings FROM obj_finding UNION ALL SELECT id, markings FROM obj_issue) o ORDER BY id COLLATE "C"`)
	want := "check_run:1{repo:1},check_run:2{},check_run:unlinked{},commit:1@a{repo:1},commit:2@a{},finding:1{team:a,repo:1},finding:2{}," +
		"issue:1{repo:1},issue:2{},pr:1#7{repo:1},pr:2#7{},repo:1{repo:1},repo:2{}"
	if got != want {
		e.Errorf("표지 %s\n기대값 %s", got, want)
	}
	if got := e.query("SELECT state->>'markings' FROM obj_repo_history WHERE state->>'id' = 'repo:1'"); got != "[]" {
		e.Errorf("표지를 붙이기 전의 이력 %s", got)
	}
	e.run(src, Report{Repos: 2})
	// 웹훅만 비공개를 앎
	e.exec("UPDATE obj_repo SET visibility = 'private' WHERE id = 'repo:2'")
	e.run(src, Report{Repos: 2, Marked: 6})
}

func testLogins(e env) {
	e.person("a", "Octocat")
	e.person("b", "twin")
	e.person("c", "Twin")
	e.person("d", "left")
	e.exec("UPDATE obj_person SET deleted_at = now() WHERE id = 'person:d'")
	e.run(listed(map[string][]string{"repo:1": {"octoCAT", "twin", "left", "stranger"}}, repos("1")...), Report{Repos: 1, Unlinked: 3})
	if got := e.query("SELECT unnest(readers) FROM repo_access"); got != "person:a" {
		e.Errorf("저장한 사람 %s", got)
	}
}

func testPrivileges(e env) {
	const save = "SELECT save_repo_access('repo:1', 'public', '{}', now())"
	pgtest.Denied(e.T, "ontology_api", "SELECT repo FROM repo_access")
	pgtest.Denied(e.T, "ontology_api", "SELECT repo FROM fresh_repo_access")
	pgtest.Denied(e.T, "ontology_api", save)
	pgtest.Denied(e.T, "ontology_api", "SELECT mark_private_objects()")
	const issue, collector = "BEGIN; SET LOCAL ROLE ontology_sync_issue; ", "BEGIN; SET LOCAL ROLE ontology_sync_github; "
	pgtest.Denied(e.T, "ontology_sync", issue+save)
	pgtest.Denied(e.T, "ontology_sync", issue+"SELECT mark_private_objects()")
	pgtest.Denied(e.T, "ontology_sync", collector+"SELECT readers FROM repo_access")
	pgtest.Denied(e.T, "ontology_sync", collector+"INSERT INTO repo_access VALUES ('repo:1', 'public', '{}', now())")
	pgtest.Denied(e.T, "ontology_sync", collector+"UPDATE repo_access SET visibility = 'public'")
	pgtest.Denied(e.T, "ontology_sync", collector+"DELETE FROM repo_access")
	pgtest.Denied(e.T, "ontology_sync", collector+"SELECT person_markings('person:1')")
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 600 {
		if ok() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("60초 안에 되지 않음: %s", what)
}

func testSchedule(e env) {
	server, err := testsuite.StartDevServer(e.Context(), testsuite.DevServerOptions{
		CachedDownload: testsuite.CachedDownload{Version: temporalCLI},
		ClientOptions:  &client.Options{},
		LogLevel:       "error",
	})
	if err != nil {
		e.Fatal(err)
	}
	e.Cleanup(func() {
		if err := server.Stop(); err != nil {
			e.Error(err)
		}
	})
	e.person("a", "a")
	src := listed(map[string][]string{"repo:1": {"a"}}, repos("1")...)
	start := func() (stop func()) {
		ctx, cancel := context.WithCancel(e.Context())
		done := make(chan error, 1)
		go func() {
			done <- Run(ctx, server.Client(), client.DefaultNamespace, e.sync, src, slog.New(slog.DiscardHandler))
		}()
		return sync.OnceFunc(func() {
			cancel()
			if err := <-done; err != nil {
				e.Errorf("Run: %v", err)
			}
		})
	}
	handle := server.Client().ScheduleClient().GetHandle(e.Context(), ID)
	describe := func() *client.ScheduleDescription {
		got, err := handle.Describe(e.Context())
		if err != nil {
			e.Fatal(err)
		}
		return got
	}

	stop := start()
	defer stop()
	eventually(e.T, "예약의 첫 실행", func() bool { return e.query("SELECT repo FROM repo_access") == "repo:1" })
	e.passes("a", "repo:1")
	recent := describe().Info.RecentActions
	if len(recent) != 1 {
		e.Fatalf("실행 %d번", len(recent))
	}
	first := recent[0].StartWorkflowResult
	var report Report
	err = server.Client().GetWorkflow(e.Context(), first.WorkflowID, first.FirstExecutionRunID).Get(e.Context(), &report)
	wantReport(e.T, report, err, Report{Repos: 1})
	stop()

	// 같은 정의로 다시 띄우면 고치지 않음
	if err := ensureSchedule(e.Context(), server.Client(), client.DefaultNamespace); err != nil {
		e.Fatal(err)
	}
	if at := describe().Info.LastUpdateAt; at.Unix() > 0 {
		e.Errorf("같은 정의인데 %v에 고침", at)
	}

	// 옛 버전이 만든 예약을 사람이 멈춰 둠
	err = handle.Update(e.Context(), client.ScheduleUpdateOptions{DoUpdate: func(in client.ScheduleUpdateInput) (*client.ScheduleUpdate, error) {
		schedule := in.Description.Schedule
		schedule.Spec = &client.ScheduleSpec{Intervals: []client.ScheduleIntervalSpec{{Every: 2 * every}}}
		return &client.ScheduleUpdate{Schedule: &schedule}, nil
	}})
	if err != nil {
		e.Fatal(err)
	}
	if err := handle.Pause(e.Context(), client.SchedulePauseOptions{Note: "점검"}); err != nil {
		e.Fatal(err)
	}
	defer start()()
	interval := func() time.Duration { return describe().Schedule.Spec.Intervals[0].Every }
	eventually(e.T, "간격을 지금 코드에 맞추기", func() bool { return interval() == 30*time.Minute })
	got := describe()
	if !got.Schedule.State.Paused || got.Schedule.State.Note != "점검" || got.Info.NumActions != 1 {
		e.Errorf("다시 띄운 뒤의 상태 %+v, 실행 %d번", got.Schedule.State, got.Info.NumActions)
	}
	list, err := server.Client().ScheduleClient().List(e.Context(), client.ScheduleListOptions{})
	if err != nil {
		e.Fatal(err)
	}
	var ids []string
	for list.HasNext() {
		entry, err := list.Next()
		if err != nil {
			e.Fatal(err)
		}
		ids = append(ids, entry.ID)
	}
	if !slices.Equal(ids, []string{ID}) {
		e.Errorf("예약 %v", ids)
	}
}
