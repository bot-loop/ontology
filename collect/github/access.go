package github

import (
	"context"
	"errors"
	"fmt"
	"net/url"
)

// Repo는 설치가 볼 수 있는 저장소 하나.
type Repo struct {
	ID         string // repo:<node_id>
	FullName   string // API 주소에만 씀. 로그, 오류, Temporal 기록에 남기지 않음
	Visibility string // public, internal, private
}

// Repos는 설치가 볼 수 있는 저장소 전부. 끝까지 읽지 못하면 nil과 오류.
func (s *Source) Repos(ctx context.Context) ([]Repo, error) {
	type list struct {
		Repositories []struct {
			Node       string `json:"node_id"`
			FullName   string `json:"full_name"`
			Visibility string
			Private    *bool
		}
	}
	var repos []Repo
	err := pages(ctx, s.client, "/installation/repositories?per_page=100", func(page list) error {
		for _, r := range page.Repositories {
			repo := Repo{ID: repoID(r.Node), FullName: r.FullName, Visibility: "private"}
			switch {
			case r.Visibility == "public" && r.Private != nil && !*r.Private:
				repo.Visibility = "public"
			case r.Visibility == "internal":
				repo.Visibility = "internal"
			}
			if !idShapes["Repo"].MatchString(repo.ID) {
				return errors.New("GitHub 저장소 목록에 node_id가 없는 저장소가 있음")
			}
			repos = append(repos, repo)
		}
		return nil
	})
	if err != nil {
		return nil, withoutURL(err)
	}
	return repos, nil
}

// Readers는 저장소를 읽을 수 있는 계정의 로그인 전부. 끝까지 읽지 못하면 nil과 오류.
func (s *Source) Readers(ctx context.Context, repo Repo) ([]string, error) {
	type account struct {
		Login       string
		Permissions struct{ Pull bool }
	}
	logins := []string{}
	err := pages(ctx, s.client, fmt.Sprintf("/repos/%s/collaborators?affiliation=all&per_page=100", repo.FullName), func(page []account) error {
		for _, a := range page {
			if a.Permissions.Pull {
				logins = append(logins, a.Login)
			}
		}
		return nil
	})
	if err != nil {
		return nil, withoutURL(err)
	}
	return logins, nil
}

// withoutURL은 연결 오류에서 저장소 이름이 든 주소를 뺌.
func withoutURL(err error) error {
	var failed *url.Error
	if errors.As(err, &failed) {
		return fmt.Errorf("GitHub 연결: %w", failed.Err)
	}
	return err
}
