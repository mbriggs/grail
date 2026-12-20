package record_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
)

// Arm the connection after RELEASE. The next read receives a real server
// reply, which we can withhold from pgx after the outcome is durable.
func TestTransactionReply(t *testing.T) {
	for _, outcome := range []string{"commit", "constraint", "cancel"} {
		for _, lose := range []bool{false, true} {
			name := outcome
			if lose {
				name += "/lost"
			} else {
				name += "/received"
			}
			t.Run(name, func(t *testing.T) {
				testTransactionReply(t, outcome, lose)
			})
		}
	}
}

func testTransactionReply(t *testing.T, outcome string, lose bool) {
	db := testdb.Postgres(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, err := db.Exec(ctx, "CREATE TABLE items(id int UNIQUE DEFERRABLE INITIALLY DEFERRED)"); err != nil {
		t.Fatal(err)
	}
	cfg := db.Config().ConnConfig
	drop := testdb.DropNextReply(cfg)
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(t.Context())
	var calls []string
	err = record.TransactionFunc(ctx, conn, func(tx pgx.Tx) error {
		if err := record.TransactionFunc(ctx, tx, func(sp pgx.Tx) error {
			if err := record.AfterCommit(sp, func() { calls = append(calls, "commit") }); err != nil {
				return err
			}
			if err := record.AfterRollback(sp, func() { calls = append(calls, "rollback") }); err != nil {
				return err
			}
			if _, err := sp.Exec(ctx, "INSERT INTO items VALUES(1)"); err != nil {
				return err
			}
			if outcome == "constraint" {
				_, err := sp.Exec(ctx, "INSERT INTO items VALUES(1)")
				return err
			}
			return nil
		}); err != nil {
			return err
		}
		if len(calls) != 0 {
			t.Fatal("early callback")
		}
		drop.Store(lose)
		if outcome == "cancel" {
			cancel()
		}
		return nil
	})
	var server *pgconn.PgError
	want := []string{"rollback"}
	switch {
	case lose:
		want = nil
		if err == nil || drop.Load() || !conn.IsClosed() {
			t.Fatalf("lost reply: err=%v armed=%v closed=%v", err, drop.Load(), conn.IsClosed())
		}
	case outcome == "commit":
		want = []string{"commit"}
		if err != nil {
			t.Fatal(err)
		}
	case outcome == "cancel":
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	default:
		if !errors.As(err, &server) || server.Code != "23505" {
			t.Fatal(err)
		}
	}
	if !slices.Equal(calls, want) {
		t.Fatalf("callbacks %v, want %v", calls, want)
	}
	var rows int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM items").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if outcome == "commit" && rows != 1 || outcome != "commit" && rows != 0 {
		t.Fatal(rows)
	}
}

// Cancel before transmission so the connection stays healthy and PostgreSQL
// could still commit the rejected write. The caller handles the child error.
func TestSavepointCleanup(t *testing.T) {
	for _, command := range []string{"release", "rollback to"} {
		for _, parent := range []string{"root", "nested"} {
			t.Run(command+"/"+parent, func(t *testing.T) { testSavepointCleanup(t, command, parent) })
		}
	}
}

func testSavepointCleanup(t *testing.T, command, parent string) {
	ctx := t.Context()
	db := testdb.Postgres(t)
	if _, err := db.Exec(ctx, "CREATE TABLE items(id int)"); err != nil {
		t.Fatal(err)
	}
	cfg := db.Config().ConnConfig
	fault := &testdb.CommandFault{Prefix: command + " savepoint "}
	cfg.Tracer = fault
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var calls []string
	rejected := errors.New("reject child")
	run := func(tx pgx.Tx) error {
		if err := record.AfterRollback(tx, func() { calls = append(calls, "rollback") }); err != nil {
			return err
		}
		if err := record.AfterCommit(tx, func() { calls = append(calls, "commit") }); err != nil {
			return err
		}
		err := record.TransactionFunc(ctx, tx, func(child pgx.Tx) error {
			if _, err := child.Exec(ctx, "INSERT INTO items VALUES(2)"); err != nil {
				return err
			}
			if command == "rollback to" {
				return rejected
			}
			return nil
		})
		fault.Check(t)
		var failure *record.RollbackError
		if !errors.Is(err, context.Canceled) || errors.Is(err, rejected) {
			t.Fatal(err)
		}
		if command == "rollback to" && (!errors.As(err, &failure) || !errors.Is(failure.OpErr, rejected) || !errors.Is(failure.RollbackErr, context.Canceled)) {
			t.Fatal(err)
		}
		return nil
	}
	err = record.TransactionFunc(ctx, conn, func(root pgx.Tx) error {
		if _, err := root.Exec(ctx, "INSERT INTO items VALUES(1)"); err != nil {
			return err
		}
		if parent == "root" {
			return run(root)
		}
		// A confirmed rollback to the enclosing savepoint recovers the root.
		if err := record.TransactionFunc(ctx, root, run); !errors.Is(err, context.Canceled) {
			t.Errorf("parent: %v", err)
		}
		return nil
	})
	var ids []int
	if readErr := db.QueryRow(ctx, "SELECT ARRAY(SELECT id FROM items ORDER BY id)").Scan(&ids); readErr != nil {
		t.Fatal(readErr)
	}
	var want []int
	if parent == "nested" {
		want = []int{1}
		if err != nil {
			t.Error(err)
		}
	} else if !errors.Is(err, context.Canceled) {
		t.Errorf("root: %v", err)
	}
	if !slices.Equal(ids, want) || !slices.Equal(calls, []string{"rollback"}) {
		t.Fatalf("err=%v rows=%v callbacks=%v", err, ids, calls)
	}
}
