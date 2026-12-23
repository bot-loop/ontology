package github

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PersonByLogin은 온톨로지 DB에서 로그인으로 사람을 찾는 함수. pool은 ontology_sync로 접속함.
// Person 표를 읽을 권한은 없고, 로그인 하나로 ID만 돌려주는 DB 함수를 부름.
func PersonByLogin(pool *pgxpool.Pool) func(context.Context, string) (string, error) {
	return func(ctx context.Context, login string) (id string, err error) {
		err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SET LOCAL ROLE ontology_sync_github"); err != nil {
				return err
			}
			return tx.QueryRow(ctx, "SELECT coalesce(person_by_github_login($1), '')", login).Scan(&id)
		})
		return id, err
	}
}
