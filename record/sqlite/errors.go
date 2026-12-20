package sqlite

import (
	"errors"
	"strings"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record/core"
)

// ErrStale means an optimistic write found a changed or deleted record.
var ErrStale = core.ErrStale

// ErrTooManyRows indicates a second row in Sole or an ambiguous link deletion.
var ErrTooManyRows = core.ErrTooManyRows

// UniqueConflict matches an individual write rejected by a single-column
// :uniq index. SQLite reports the table and column in the driver message.
// Unknown diagnostics, joined failures and failed rollbacks pass through.
func UniqueConflict(err error, table string, column interface{ Name() string }) bool {
	if table == "" || column == nil || !errtree.Single(err, nil) {
		return false
	}
	failure, ok := errors.AsType[interface {
		error
		Code() int
	}](err)
	// SQLITE_CONSTRAINT_UNIQUE identifies the class. Require the complete
	// column list from modernc.org/sqlite so a composite index won't match.
	return ok && failure.Code() == 2067 && strings.HasSuffix(failure.Error(), "UNIQUE constraint failed: "+table+"."+column.Name()+" (2067)")
}
