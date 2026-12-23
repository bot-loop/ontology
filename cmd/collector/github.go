package main

import (
	"context"
	"fmt"
	"os"

	"ontology/collect/core"
	"ontology/collect/github"
)

func init() { sources["github"] = newGitHub }

// newGitHub은 읽기 전용 GitHub App 설치 하나를 읽는 수집기를 만듦.
func newGitHub(ctx context.Context) (core.Source, error) {
	config := github.Config{AppID: os.Getenv("GITHUB_APP_ID"), InstallationID: os.Getenv("GITHUB_APP_INSTALLATION_ID")}
	if config.AppID == "" {
		return nil, fmt.Errorf("GITHUB_APP_ID가 비어 있음")
	}
	if config.InstallationID == "" {
		return nil, fmt.Errorf("GITHUB_APP_INSTALLATION_ID가 비어 있음")
	}
	key, err := os.ReadFile(os.Getenv("GITHUB_APP_PRIVATE_KEY_FILE"))
	if err != nil {
		return nil, fmt.Errorf("GITHUB_APP_PRIVATE_KEY_FILE: %w", err)
	}
	config.PrivateKey = key
	source, err := github.New(config)
	if err != nil {
		return nil, err
	}
	// 쓴 사람을 찾는 접속. 프로세스가 끝날 때까지 씀
	pool, err := open(ctx, "ONTOLOGY_DATABASE_URL")
	if err != nil {
		return nil, err
	}
	source.Person = github.PersonByLogin(pool)
	return source, nil
}
