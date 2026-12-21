package record_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/mbriggs/grail/record"
)

type sqlState string

func (s sqlState) SQLState() string { return string(s) }
func (s sqlState) Error() string    { return string(s) }

type sqliteCode int

func (s sqliteCode) Code() int     { return int(s) }
func (s sqliteCode) Error() string { return "sqlite" }

func TestRetryable(t *testing.T) {
	for _, e := range []error{sqlState("40001"), sqlState("40P01"), sqliteCode(5), sqliteCode(6), sqliteCode(517), sqliteCode(262)} {
		if !record.IsRetryable(fmt.Errorf("transaction: %w", e)) {
			t.Errorf("missed %v", e)
		}
		if record.IsRetryable(errors.Join(e, errors.New("cleanup"))) || record.IsRetryable(&record.RollbackError{OpErr: e, RollbackErr: errors.New("cleanup")}) {
			t.Errorf("unsafe retry after %v", e)
		}
	}
	for _, e := range []error{nil, sqlState("23505"), sqliteCode(2067), errors.New("SQLITE_BUSY")} {
		if record.IsRetryable(e) {
			t.Errorf("unexpected retry after %v", e)
		}
	}
}
