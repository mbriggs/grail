package sqlrow_test

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/sqlrow"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"modernc.org/sqlite"
)

func TestRollbackReply(t *testing.T) {
	operation := errors.New("operation failed")
	disconnected := errors.New("lost rollback reply")
	var fault error
	db := sql.OpenDB(testdb.SQLiteReplies{
		Base: &sqlite.Driver{},
		DSN:  ":memory:",
		Rollback: func(err error) error {
			if err != nil {
				return err
			}
			return fault
		},
	})
	defer testcases.Close(t, db)
	run := func(commit bool) (failure error) {
		tx, err := db.BeginTx(t.Context(), nil)
		if err != nil {
			return err
		}
		defer sqlrow.Rollback(tx, &failure)
		if commit {
			return tx.Commit()
		}
		return operation
	}
	if err := run(false); !errtree.Exact(err, operation) {
		t.Fatalf("successful rollback changed the operation error: %v", err)
	}
	fault = disconnected
	if err := run(true); err != nil {
		t.Fatal("rollback after commit", err)
	}
	err := run(false)
	failure, ok := errors.AsType[*errtree.RollbackError](err)
	if !ok || !errtree.Exact(failure.OpErr, operation) || !errors.Is(err, disconnected) || errors.Is(err, operation) {
		t.Fatalf("lost rollback isolation: %v", err)
	}
}
