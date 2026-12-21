package pg_test

import (
	"context"
	"errors"
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate/pg"
	"github.com/mbriggs/grail/record"
)

func TestMigrationSession(t *testing.T) {
	pool := testdb.Postgres(t)
	ctx := t.Context()
	conn, err := pg.Connect(ctx, pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := conn.Close(context.WithoutCancel(ctx)); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	if conn.Database() != pool.Config().ConnConfig.Database || !conn.Idle() {
		t.Fatal("unexpected session")
	}
	failure := errors.New("history write failed")
	err = conn.Script(ctx, "CREATE TABLE items(id integer)", false, func(tx record.DB, empty bool) error {
		if empty || conn.Idle() {
			t.Fatal("migration did not run in its transaction")
		}
		if _, execErr := tx.Exec(ctx, "INSERT INTO items VALUES(1)"); execErr != nil {
			t.Fatal(execErr)
		}
		return failure
	})
	if !errors.Is(err, failure) || !conn.Idle() {
		t.Fatal(err)
	}
	var rolledBack bool
	if err := record.ScanRow(ctx, conn, "SELECT to_regclass('public.items') IS NULL", nil, &rolledBack); err != nil || !rolledBack {
		t.Fatal(rolledBack, err)
	}
}

func TestInvalidURL(t *testing.T) {
	for _, url := range []string{"", "postgres://user@localhost/%xy"} {
		if conn, err := pg.Connect(t.Context(), url); err == nil || conn != nil {
			t.Fatalf("invalid URL %q accepted", url)
		}
	}
}
