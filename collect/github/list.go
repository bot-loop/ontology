package github

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"ontology/collect/core"
)

// List는 재대조가 다시 읽을 객체를 visit에 넘김. 설치가 볼 수 있는 저장소를 모두 봄.
//
//	Repo         모든 저장소
//	PullRequest  열린 PR
//	Commit       since 뒤에 커밋된 기본 브랜치의 커밋
//	CheckRun     열린 PR의 head에서 돈 체크. 이름마다 마지막 것
//
// 읽는 사이 목록이 밀리면 빠지는 객체가 있음. 목록에 없는 객체가 지워졌는지는 Fetch로 확인함.
func (s *Source) List(ctx context.Context, typ string, since time.Time, visit func(core.Ref) error) error {
	if idShapes[typ] == nil {
		return fmt.Errorf("%s는 GitHub 수집기의 유형이 아님", typ)
	}
	type repos struct {
		Repositories []struct {
			Node     string `json:"node_id"`
			FullName string `json:"full_name"`
		}
	}
	return pages(ctx, s.client, "/installation/repositories?per_page=100", func(page repos) error {
		for _, repo := range page.Repositories {
			var err error
			switch typ {
			case "Repo":
				err = visit(core.Ref{Type: typ, ID: repoID(repo.Node)})
			case "Commit":
				err = s.commits(ctx, repo.FullName, since, func(sha string) error {
					return visit(core.Ref{Type: typ, ID: commitID(repo.Node, sha)})
				})
			case "PullRequest":
				err = s.openPulls(ctx, repo.FullName, func(number int, _ string) error {
					return visit(core.Ref{Type: typ, ID: pullRequestID(repo.Node, number)})
				})
			case "CheckRun":
				err = s.openPulls(ctx, repo.FullName, func(_ int, head string) error {
					return s.checkRuns(ctx, repo.FullName, head, func(node string) error {
						return visit(core.Ref{Type: typ, ID: checkRunID(node)})
					})
				})
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Source) commits(ctx context.Context, repo string, since time.Time, visit func(sha string) error) error {
	path := fmt.Sprintf("/repos/%s/commits?per_page=100&since=%s", repo, since.UTC().Format(time.RFC3339))
	err := pages(ctx, s.client, path, func(page []struct{ SHA string }) error {
		for _, commit := range page {
			if err := visit(commit.SHA); err != nil {
				return err
			}
		}
		return nil
	})
	if hasStatus(err, http.StatusConflict) { // 커밋이 없는 저장소
		return nil
	}
	return err
}

func (s *Source) openPulls(ctx context.Context, repo string, visit func(number int, head string) error) error {
	type pull struct {
		Number int
		Head   struct{ SHA string }
	}
	return pages(ctx, s.client, fmt.Sprintf("/repos/%s/pulls?state=open&per_page=100", repo), func(page []pull) error {
		for _, pr := range page {
			if err := visit(pr.Number, pr.Head.SHA); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Source) checkRuns(ctx context.Context, repo, sha string, visit func(node string) error) error {
	type runs struct {
		CheckRuns []struct {
			Node string `json:"node_id"`
		} `json:"check_runs"`
	}
	return pages(ctx, s.client, fmt.Sprintf("/repos/%s/commits/%s/check-runs?per_page=100", repo, sha), func(page runs) error {
		for _, run := range page.CheckRuns {
			if err := visit(run.Node); err != nil {
				return err
			}
		}
		return nil
	})
}
