package testdb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testcases"
	"modernc.org/sqlite"
)

type cleanupResult struct {
	*testing.T
	failure string
}

func (r *cleanupResult) Errorf(format string, args ...any) {
	r.failure += fmt.Sprintf(format, args...)
}

type cleanupTx struct {
	pgx.Tx
	err   error
	trace string
}

type cleanupTrace struct{}

func (tx cleanupTx) Rollback(ctx context.Context) error {
	return tx.Close(ctx)
}

func (tx cleanupTx) Close(ctx context.Context) error {
	if _, bounded := ctx.Deadline(); !bounded || ctx.Err() != nil {
		return errors.New("expected a live, bounded cleanup context")
	}
	if tx.trace != "" && ctx.Value(cleanupTrace{}) != tx.trace {
		return errors.New("lost operation trace during rollback")
	}
	return tx.err
}

type failedClose struct{ error }

func (c failedClose) Close() error { return c.error }

func TestCleanupErrors(t *testing.T) {
	problem := errors.New("lost reply")
	result := &cleanupResult{T: t}
	check := func(want bool) {
		t.Helper()
		if (result.failure != "") != want || want && !strings.Contains(result.failure, problem.Error()) {
			t.Fatalf("cleanup reported %q, want lost reply: %t", result.failure, want)
		}
		result.failure = ""
	}
	testcases.Close(result, failedClose{problem})
	check(true)
	operation, cancel := context.WithCancel(context.WithValue(t.Context(), cleanupTrace{}, "request"))
	cancel()
	RollbackContext(operation, result, cleanupTx{trace: "request"})
	check(false)
	for _, fail := range []bool{false, true} {
		var lost error
		if fail {
			lost = problem
		}
		db := sql.OpenDB(SQLiteReplies{Base: &sqlite.Driver{}, DSN: ":memory:", Rollback: func(err error) error {
			return errors.Join(err, sql.ErrTxDone, lost)
		}})
		tx, err := db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		testcases.Rollback(result, tx)
		check(fail)
		testcases.Rollback(result, tx)
		check(false)
		testcases.Close(t, db)
		t.Cleanup(func() {
			Rollback(result, cleanupTx{err: errors.Join(pgx.ErrTxClosed, lost)})
			check(fail)
			testcases.CloseContext(result, cleanupTx{err: lost})
			check(fail)
		})
	}
}

func TestLeftBehind(t *testing.T) {
	refused := errors.New("refused")
	result := &cleanupResult{T: t}
	leftBehind(t.Context(), result, "grail_test_a", refused)
	if !strings.Contains(result.failure, "drop grail_test_a: refused") {
		t.Fatal("hid a failed drop", result.failure)
	}
	late, cancel := context.WithCancel(t.Context())
	cancel()
	result = &cleanupResult{T: t}
	if leftBehind(late, result, "grail_test_b", refused); result.failure != "" {
		t.Fatal("failed the test for a slow machine", result.failure)
	}
}
