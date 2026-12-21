//go:build pooltest

package pg_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	pgdb "github.com/mbriggs/grail/record/pg"
)

func TestTransactionPool(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	url := os.Getenv("GRAIL_POOL_URL")
	if url == "" {
		t.Fatal("missing GRAIL_POOL_URL")
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	t.Run("clients", func(t *testing.T) {
		for actor := range 8 {
			t.Run(fmt.Sprint(actor), func(t *testing.T) {
				t.Parallel()
				for step := range 10 {
					err := pgdb.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
						var value int
						if err := tx.QueryRow(ctx, "SELECT $1::int + $2::int", actor, step).Scan(&value); err != nil {
							return err
						}
						if value != actor+step {
							return fmt.Errorf("got %d", value)
						}
						return nil
					})
					if err != nil {
						t.Fatal(err)
					}
				}
			})
		}
	})
}
