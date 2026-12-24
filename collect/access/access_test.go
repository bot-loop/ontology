package access

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"ontology/collect/core"
	"ontology/collect/github"
)

// fakeSource는 저장소마다 정한 답을 돌려주는 출처. answers의 마지막 답은 되풀이함.
type fakeSource struct {
	repos    []github.Repo
	reposErr error
	answers  map[string][]answer
	calls    []string
	onRead   func()
}

type answer struct {
	logins []string
	err    error
}

func (f *fakeSource) Repos(context.Context) ([]github.Repo, error) { return f.repos, f.reposErr }

func (f *fakeSource) Readers(ctx context.Context, repo github.Repo) ([]string, error) {
	f.calls = append(f.calls, repo.ID)
	if f.onRead != nil {
		f.onRead()
	}
	list := f.answers[repo.ID]
	if len(list) == 0 {
		return []string{"octocat"}, ctx.Err()
	}
	if len(list) > 1 {
		f.answers[repo.ID] = list[1:]
	}
	return list[0].logins, list[0].err
}

// fakeStore는 저장한 목록과 부른 횟수를 셈. 시각은 synctest의 시계를 씀.
type fakeStore struct {
	saved         map[string][]string
	at            map[string]time.Time
	marks, stales int
	staleRepos    int64
	readAtErr     error
	saveErr       error
	markErr       error
}

func newStore() *fakeStore {
	return &fakeStore{saved: map[string][]string{}, at: map[string]time.Time{}}
}

func (f *fakeStore) readAt(context.Context) (map[string]time.Time, error) {
	return maps.Clone(f.at), f.readAtErr
}
func (f *fakeStore) now(context.Context) (time.Time, error) { return time.Now(), nil }
func (f *fakeStore) mark(context.Context) (int64, error)    { f.marks++; return 7, f.markErr }
func (f *fakeStore) stale(context.Context) (int64, error)   { f.stales++; return f.staleRepos, nil }

func (f *fakeStore) save(_ context.Context, repo github.Repo, logins []string, at time.Time) (int, error) {
	if f.saveErr != nil {
		return 0, f.saveErr
	}
	f.saved[repo.ID], f.at[repo.ID] = logins, at
	return min(len(logins), 1), nil // 저장소마다 한 사람만 이어짐
}

func repos(names ...string) (list []github.Repo) {
	for _, name := range names {
		list = append(list, github.Repo{ID: "repo:" + name, FullName: "acme/secret-" + name, Visibility: "private"})
	}
	return list
}

func (f *fakeStore) savedIDs() []string { return slices.Sorted(maps.Keys(f.saved)) }

func wantReport(t *testing.T, got Report, err error, want Report) {
	t.Helper()
	if err != nil || got != want {
		t.Errorf("%+v, %v. 기대값 %+v", got, err, want)
	}
}

func limited(wait time.Duration) answer {
	return answer{err: &core.RetryAfterError{Wait: wait, Err: errors.New("속도 제한")}}
}

func TestSync_FailureKeepsList(t *testing.T) {
	db, src := newStore(), &fakeSource{repos: repos("1", "2", "3")}
	// 오류와 함께 온 목록도 쓰지 않음
	src.answers = map[string][]answer{"repo:2": {{[]string{"octocat", "intruder"}, errors.New("502")}}}
	report, err := syncAll(t.Context(), db, src, slog.New(slog.DiscardHandler))
	wantReport(t, report, err, Report{Repos: 3, Failed: 1, Marked: 7})
	if got := db.savedIDs(); !slices.Equal(got, []string{"repo:1", "repo:3"}) {
		t.Errorf("저장한 저장소 %v", got)
	}
	if want := []string{"repo:1", "repo:2", "repo:3", "repo:2"}; !slices.Equal(src.calls, want) {
		t.Errorf("읽은 저장소 %v, 기대값 %v", src.calls, want)
	}
}

func TestSync_SaveFailure(t *testing.T) {
	db := newStore()
	db.saveErr = errors.New("연결이 끊김")
	report, err := syncAll(t.Context(), db, &fakeSource{repos: repos("1", "2")}, slog.New(slog.DiscardHandler))
	wantReport(t, report, err, Report{Repos: 2, Failed: 2, Marked: 7})
	db.markErr = errors.New("연결이 끊김")
	if report, err := syncAll(t.Context(), db, &fakeSource{repos: repos("1", "2")}, slog.New(slog.DiscardHandler)); !errors.Is(err, db.markErr) || report.Failed != 2 {
		t.Errorf("표지도 붙이지 못함: %+v, %v", report, err)
	}
}

func TestSync_SecondTry(t *testing.T) {
	db, src := newStore(), &fakeSource{repos: repos("1", "2")}
	src.answers = map[string][]answer{"repo:1": {{err: errors.New("502")}, {logins: []string{"octocat", "stranger", "bot"}}}}
	report, err := syncAll(t.Context(), db, src, slog.New(slog.DiscardHandler))
	wantReport(t, report, err, Report{Repos: 2, Unlinked: 2, Marked: 7})
	if got := db.saved["repo:1"]; !slices.Equal(got, []string{"octocat", "stranger", "bot"}) {
		t.Errorf("저장한 목록 %v", got)
	}
}

func TestSync_OldestFirst(t *testing.T) {
	db, src := newStore(), &fakeSource{repos: repos("fresh", "old", "never")}
	db.at["repo:fresh"], db.at["repo:old"] = time.Now().Add(-time.Minute), time.Now().Add(-time.Hour)
	if _, err := syncAll(t.Context(), db, src, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	if want := []string{"repo:never", "repo:old", "repo:fresh"}; !slices.Equal(src.calls, want) {
		t.Errorf("읽은 순서 %v, 기대값 %v", src.calls, want)
	}
}

func TestSync_RateLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, src := newStore(), &fakeSource{repos: repos("1", "2")}
		src.answers = map[string][]answer{"repo:1": {limited(5 * time.Minute), {logins: []string{"octocat"}}}}
		start := time.Now()
		report, err := syncAll(t.Context(), db, src, slog.New(slog.DiscardHandler))
		wantReport(t, report, err, Report{Repos: 2, Marked: 7})
		if took := time.Since(start); took != 5*time.Minute {
			t.Errorf("걸린 시간 %s", took)
		}
		if got := db.at["repo:1"]; !got.Equal(start.Add(5 * time.Minute)) {
			t.Errorf("다시 읽기 전에 잰 시각이 %s", got)
		}
	})
	synctest.Test(t, func(t *testing.T) { // 기한을 넘는 대기
		db, src := newStore(), &fakeSource{repos: repos("1", "2", "3", "4")}
		src.answers = map[string][]answer{"repo:1": {{err: errors.New("502")}}, "repo:3": {limited(readFor)}}
		start := time.Now()
		report, err := syncAll(t.Context(), db, src, slog.New(slog.DiscardHandler))
		wantReport(t, report, err, Report{Repos: 4, Failed: 3, Marked: 7})
		if took := time.Since(start); took != 0 {
			t.Errorf("기다린 시간 %s", took)
		}
		if want := []string{"repo:1", "repo:2", "repo:3"}; !slices.Equal(src.calls, want) || !slices.Equal(db.savedIDs(), []string{"repo:2"}) {
			t.Errorf("읽은 저장소 %v, 저장한 저장소 %v", src.calls, db.savedIDs())
		}
		if db.marks != 1 || db.stales != 1 {
			t.Errorf("mark %d번, stale %d번", db.marks, db.stales)
		}
	})
	synctest.Test(t, func(t *testing.T) { // 읽는 동안 기한이 지남
		db, src := newStore(), &fakeSource{repos: repos("1", "2", "3")}
		src.onRead = func() { time.Sleep(readFor * 2 / 3) }
		report, err := syncAll(t.Context(), db, src, slog.New(slog.DiscardHandler))
		wantReport(t, report, err, Report{Repos: 3, Failed: 2, Marked: 7})
		if want := []string{"repo:1", "repo:2"}; !slices.Equal(src.calls, want) || db.stales != 1 {
			t.Errorf("읽은 저장소 %v, stale %d번", src.calls, db.stales)
		}
	})
}

func TestSync_ReposFailure(t *testing.T) {
	db := newStore()
	db.staleRepos = 2
	src := &fakeSource{repos: repos("1"), reposErr: errors.New("502")}
	report, err := syncAll(t.Context(), db, src, slog.New(slog.DiscardHandler))
	if !errors.Is(err, src.reposErr) || report != (Report{Marked: 7, Stale: 2}) {
		t.Errorf("%+v, %v", report, err)
	}
	if len(db.saved) != 0 || db.marks != 1 || db.stales != 1 {
		t.Errorf("저장 %v, mark %d번, stale %d번", db.saved, db.marks, db.stales)
	}
	db.readAtErr = errors.New("연결이 끊김")
	if report, err := syncAll(t.Context(), db, &fakeSource{repos: repos("1")}, slog.New(slog.DiscardHandler)); !errors.Is(err, db.readAtErr) || report.Failed != 1 {
		t.Errorf("저장된 목록을 읽지 못함: %+v, %v", report, err)
	}
}

// 멈추는 중에는 DB를 더 부르지 않음.
func TestSync_Canceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var log strings.Builder
	db := newStore()
	_, err := syncAll(ctx, db, &fakeSource{repos: repos("1", "2"), onRead: cancel}, slog.New(slog.NewTextHandler(&log, nil)))
	if !errors.Is(err, context.Canceled) || len(db.saved) != 0 || db.marks+db.stales != 0 || log.Len() > 0 {
		t.Errorf("%v, 저장 %v, mark %d번, stale %d번, 로그 %q", err, db.saved, db.marks, db.stales, log.String())
	}
}

func TestSync_ReadBeforeFetch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := newStore()
		start := time.Now()
		src := &fakeSource{repos: repos("1"), onRead: func() { time.Sleep(time.Minute) }}
		if _, err := syncAll(t.Context(), db, src, slog.New(slog.DiscardHandler)); err != nil {
			t.Fatal(err)
		}
		if got := db.at["repo:1"]; !got.Equal(start) {
			t.Errorf("저장한 시각 %s, 읽기를 시작한 시각 %s", got, start)
		}
	})
}

func TestSync_LogsNoNames(t *testing.T) {
	var log strings.Builder
	db, src := newStore(), &fakeSource{repos: repos("1", "2")}
	db.staleRepos = 1
	src.answers = map[string][]answer{"repo:1": {{logins: []string{"octocat"}, err: errors.New("GitHub 응답 502")}}}
	report, err := syncAll(t.Context(), db, src, slog.New(slog.NewTextHandler(&log, nil)))
	wantReport(t, report, err, Report{Repos: 2, Failed: 1, Marked: 7, Stale: 1})
	for _, want := range []string{
		`level=INFO msg="접근 목록을 맞춤" repos=2 failed=1 unlinked=0 marked=7 stale=1`,
		`level=ERROR msg="저장소의 접근 목록을 바꾸지 못함" id=repo:1 error="GitHub 응답 502"`,
		`level=ERROR msg="경보 access: 1시간 넘게 맞추지 못한 저장소가 있음" stale=1`,
	} {
		if strings.Count(log.String(), want) != 1 {
			t.Errorf("로그에 한 번 있어야 함: %s\n%s", want, log.String())
		}
	}
	for _, name := range []string{"secret", "octocat"} {
		if strings.Contains(log.String(), name) {
			t.Errorf("로그에 %s가 있음\n%s", name, log.String())
		}
	}
}

// 앞 실행이 읽은 직후에 거둔 권한은 다음 실행이 끝날 때 반영됨.
func TestLimits_FitHour(t *testing.T) {
	if every+finishIn > time.Hour {
		t.Errorf("회수가 반영되기까지 %s", every+finishIn)
	}
	if readFor >= attemptIn || attemptIn >= finishIn || finishIn >= every {
		t.Errorf("기한의 순서: 읽기 %s, 시도 %s, 재시도까지 %s, 간격 %s", readFor, attemptIn, finishIn, every)
	}
}
