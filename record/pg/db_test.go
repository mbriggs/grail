package pg

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
)

type lateFailure struct {
	pgx.Rows
	failure error
	closed  bool
}

func (r *lateFailure) Close() { r.closed = true }
func (r *lateFailure) Err() error {
	if r.closed {
		return r.failure
	}
	return nil
}

func TestCursorCloseError(t *testing.T) {
	failure := errors.New("late query failure")
	r := &cursor{Rows: &lateFailure{failure: failure}}
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); !errors.Is(err, failure) {
		t.Fatalf("Close lost deferred error: %v", err)
	}
	r = &cursor{Rows: &lateFailure{failure: failure, closed: true}}
	if err := r.Err(); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatalf("Close repeated error returned by Err: %v", err)
	}
}
