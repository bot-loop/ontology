// Package access는 저장소마다 읽을 수 있는 사람의 목록을 GitHub과 맞춤. 규칙은 docs/design/markings.md에 있음.
package access

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"ontology/collect/core"
	"ontology/collect/github"
)

// readFor는 GitHub을 읽는 기한. 지나면 남은 저장소를 다음 실행에 맡김.
const readFor = 20 * time.Minute

// Source는 접근 목록의 출처. *github.Source가 구현함.
type Source interface {
	Repos(context.Context) ([]github.Repo, error)
	Readers(context.Context, github.Repo) ([]string, error)
}

// Report는 실행 한 번의 결과. Temporal 기록에 남으므로 수만 둠.
type Report struct {
	Repos    int   // 설치가 볼 수 있는 저장소
	Failed   int   // 목록을 바꾸지 못한 저장소. 저장된 목록이 그대로 남음
	Unlinked int   // Person과 이어지지 않은 계정. 저장소마다 셈
	Marked   int64 // 빠진 표지를 붙인 객체
	Stale    int64 // 1시간 넘게 맞추지 못한 저장소
}

// Sync는 모든 저장소의 목록을 한 번 맞춤. 저장소 하나의 실패는 Report에 세고, 저장소의 목록이나 DB를 쓰지 못하면 오류.
// 오류여도 Report의 Stale은 채움. DB에 닿지 못하면 0.
func Sync(ctx context.Context, db core.DB, source Source, log *slog.Logger) (Report, error) {
	return syncAll(ctx, postgres{db}, source, log)
}

// store는 DB를 부르는 부분.
type store interface {
	readAt(ctx context.Context) (map[string]time.Time, error) // repo_access의 repo와 read_at
	now(ctx context.Context) (time.Time, error)               // DB의 시각
	save(ctx context.Context, repo github.Repo, logins []string, at time.Time) (linked int, err error)
	mark(ctx context.Context) (int64, error)
	stale(ctx context.Context) (int64, error)
}

func syncAll(ctx context.Context, db store, source Source, log *slog.Logger) (Report, error) {
	var report Report
	replaceErr := replaceAll(ctx, db, source, log, &report)
	if err := ctx.Err(); err != nil {
		return report, err
	}
	var markErr, staleErr error
	report.Marked, markErr = db.mark(ctx)
	report.Stale, staleErr = db.stale(ctx)
	err := errors.Join(replaceErr, markErr, staleErr)
	if err == nil {
		log.Info("접근 목록을 맞춤", "repos", report.Repos, "failed", report.Failed, "unlinked", report.Unlinked, "marked", report.Marked, "stale", report.Stale)
	}
	if report.Stale > 0 {
		log.Error("경보 access: 1시간 넘게 맞추지 못한 저장소가 있음", "stale", report.Stale)
	}
	return report, err
}

// replaceAll은 저장소의 목록을 하나씩 바꾸고, 실패한 저장소를 한 번 더 읽음.
func replaceAll(parent context.Context, db store, source Source, log *slog.Logger, report *Report) error {
	ctx, cancel := context.WithTimeout(parent, readFor)
	defer cancel()
	repos, err := retry(ctx, func() ([]github.Repo, error) { return source.Repos(ctx) })
	if err != nil {
		return fmt.Errorf("저장소의 목록: %w", err)
	}
	report.Repos, report.Failed = len(repos), len(repos)
	readAt, err := db.readAt(ctx)
	if err != nil {
		return fmt.Errorf("저장된 접근 목록: %w", err)
	}
	// 읽은 적 없는 저장소, 오래된 저장소부터. 중간에 끊겨도 다음 실행이 밀린 저장소를 먼저 읽음
	slices.SortStableFunc(repos, func(a, b github.Repo) int { return readAt[a.ID].Compare(readAt[b.ID]) })

	type target struct {
		repo github.Repo
		err  error
	}
	targets := make([]target, len(repos))
	for i, repo := range repos {
		targets[i].repo = repo
	}
	var stopped error // 기한 안에 더 읽을 수 없게 한 오류
	for range 2 {
		var failed []target
		for _, t := range targets {
			switch {
			case stopped == nil:
				var unlinked int
				unlinked, t.err = replace(ctx, db, source, t.repo)
				report.Unlinked += unlinked
				if t.err != nil && (ctx.Err() != nil || errors.As(t.err, new(*core.RetryAfterError))) {
					stopped = t.err
				}
			case t.err == nil:
				t.err = stopped
			}
			if t.err != nil {
				failed = append(failed, t)
			}
		}
		targets = failed
	}
	report.Failed = len(targets)
	if parent.Err() != nil {
		return nil // 프로세스가 끝나는 중. 부른 쪽이 parent의 오류를 돌려줌
	}
	for _, t := range targets {
		log.Error("저장소의 접근 목록을 바꾸지 못함", "id", t.repo.ID, "error", t.err)
	}
	return nil
}

// replace는 저장소 하나의 목록을 끝까지 읽었을 때만 바꾸고, Person과 이어지지 않은 계정의 수를 돌려줌.
func replace(ctx context.Context, db store, source Source, repo github.Repo) (unlinked int, err error) {
	var at time.Time // 부르기 전에 잰 시각. 응답이 늦어도 그 사이에 저장된 새 목록을 덮지 않음
	logins, err := retry(ctx, func() ([]string, error) {
		if at, err = db.now(ctx); err != nil {
			return nil, err
		}
		return source.Readers(ctx, repo)
	})
	if err != nil {
		return 0, err
	}
	linked, err := db.save(ctx, repo, logins, at)
	if err != nil {
		return 0, err
	}
	return len(logins) - linked, nil
}

// retry는 속도 제한이면 GitHub이 정한 시간만큼 기다려 다시 부름. 기다리면 ctx의 기한을 넘을 때는 바로 그 오류를 돌려줌.
func retry[T any](ctx context.Context, do func() (T, error)) (T, error) {
	for {
		got, err := do()
		var later *core.RetryAfterError
		if !errors.As(err, &later) {
			return got, err
		}
		wait := max(later.Wait, time.Second)
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= wait {
			return got, err
		}
		select {
		case <-ctx.Done():
			return got, ctx.Err()
		case <-time.After(wait):
		}
	}
}

// postgres는 store의 구현. 모든 문장을 ontology_sync_github로 실행함.
type postgres struct{ db core.DB }

// as는 수집기의 역할로 한 트랜잭션을 실행함.
func (p postgres) as(ctx context.Context, do func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, p.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE ontology_sync_github"); err != nil {
			return err
		}
		return do(tx)
	})
}

func (p postgres) readAt(ctx context.Context) (map[string]time.Time, error) {
	saved := map[string]time.Time{}
	err := p.as(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "SELECT repo, read_at FROM repo_access")
		if err != nil {
			return err
		}
		var repo string
		var at time.Time
		_, err = pgx.ForEachRow(rows, []any{&repo, &at}, func() error {
			saved[repo] = at
			return nil
		})
		return err
	})
	return saved, err
}

func (p postgres) now(ctx context.Context) (at time.Time, err error) {
	err = p.as(ctx, func(tx pgx.Tx) error { return tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&at) })
	return at, err
}

func (p postgres) save(ctx context.Context, repo github.Repo, logins []string, at time.Time) (int, error) {
	var linked *int
	err := p.as(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT save_repo_access($1, $2, $3, $4)", repo.ID, repo.Visibility, logins, at).Scan(&linked)
	})
	if err != nil {
		return 0, err
	}
	if linked == nil { // 더 늦게 읽은 목록이 이미 있음
		return len(logins), nil
	}
	return *linked, nil
}

func (p postgres) mark(ctx context.Context) (marked int64, err error) {
	err = p.as(ctx, func(tx pgx.Tx) error { return tx.QueryRow(ctx, "SELECT mark_private_objects()").Scan(&marked) })
	if err != nil {
		return 0, fmt.Errorf("빠진 표지: %w", err)
	}
	return marked, nil
}

// stale은 1시간 넘게 맞추지 못한 저장소의 수. 목록이 한 번도 없는 저장소는 obj_repo의 행이 마지막으로 바뀐 때부터 셈.
func (p postgres) stale(ctx context.Context) (stale int64, err error) {
	err = p.as(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM obj_repo r LEFT JOIN repo_access a ON a.repo = r.id
			WHERE r.deleted_at IS NULL AND coalesce(a.read_at, r.valid_from) < now() - interval '1 hour'`).Scan(&stale)
	})
	if err != nil {
		return 0, fmt.Errorf("밀린 저장소: %w", err)
	}
	return stale, nil
}
