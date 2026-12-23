package pg_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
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
	defer testcases.CloseContext(t, conn)
	var calls []string
	err = nativeTransactionFunc(ctx, conn, func(tx pgx.Tx) error {
		if transactionFuncErr := nativeTransactionFunc(ctx, tx, func(sp pgx.Tx) error {
			if afterCommitErr := pgdb.Wrap(sp).Callbacks().AfterCommit(func() { calls = append(calls, "commit") }); afterCommitErr != nil {
				return afterCommitErr
			}
			if afterRollbackErr := pgdb.Wrap(sp).Callbacks().AfterRollback(func() { calls = append(calls, "rollback") }); afterRollbackErr != nil {
				return afterRollbackErr
			}
			if _, execErr := sp.Exec(ctx, "INSERT INTO items VALUES(1)"); execErr != nil {
				return execErr
			}
			if outcome == "constraint" {
				_, execErr := sp.Exec(ctx, "INSERT INTO items VALUES(1)")
				return execErr
			}
			return nil
		}); transactionFuncErr != nil {
			return transactionFuncErr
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
	defer testcases.CloseContext(t, conn)
	var calls []string
	rejected := errors.New("reject child")
	run := func(tx pgx.Tx) error {
		if afterRollbackErr := pgdb.Wrap(tx).Callbacks().AfterRollback(func() { calls = append(calls, "rollback") }); afterRollbackErr != nil {
			return afterRollbackErr
		}
		if afterCommitErr := pgdb.Wrap(tx).Callbacks().AfterCommit(func() { calls = append(calls, "commit") }); afterCommitErr != nil {
			return afterCommitErr
		}
		transactionFuncErr := nativeTransactionFunc(ctx, tx, func(child pgx.Tx) error {
			if _, execErr := child.Exec(ctx, "INSERT INTO items VALUES(2)"); execErr != nil {
				return execErr
			}
			if command == "rollback to" {
				return rejected
			}
			return nil
		})
		fault.Check(t)
		var failure *record.RollbackError
		if !errors.Is(transactionFuncErr, context.Canceled) || errors.Is(transactionFuncErr, rejected) {
			t.Fatal(transactionFuncErr)
		}
		if command == "rollback to" && (!errors.As(transactionFuncErr, &failure) || !errors.Is(failure.OpErr, rejected) || !errors.Is(failure.RollbackErr, context.Canceled)) {
			t.Fatal(transactionFuncErr)
		}
		return nil
	}
	err = nativeTransactionFunc(ctx, conn, func(root pgx.Tx) error {
		if _, execErr := root.Exec(ctx, "INSERT INTO items VALUES(1)"); execErr != nil {
			return execErr
		}
		if parent == "root" {
			return run(root)
		}
		// A confirmed rollback to the enclosing savepoint recovers the root.
		if transactionFuncErr := nativeTransactionFunc(ctx, root, run); !errors.Is(transactionFuncErr, context.Canceled) {
			t.Errorf("parent: %v", transactionFuncErr)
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
