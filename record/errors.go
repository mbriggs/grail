package record

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record/core"
)

// ErrTooManyRows indicates a second row in Sole or an ambiguous SQLite link deletion.
var ErrTooManyRows = core.ErrTooManyRows

var ErrStale = core.ErrStale

// Constraint matches a specific PostgreSQL integrity violation through wrapped errors.
// It checks only SQLSTATE and catalog name. A trigger or deferred check can
// report the same pair, so a match alone cannot identify the failing input.
func Constraint(err error, code, name string) bool {
	var pg *pgconn.PgError
	return name != "" && errors.As(err, &pg) && pg.Code == code && pg.ConstraintName == name
}

const (
	UniqueViolation     = "23505"
	ForeignKeyViolation = "23503"
	CheckViolation      = "23514"
)

// UniqueConflict matches an individual write rejected by a single-column
// :uniq index created by Grail. It requires the table and generated index
// name and declines joined failures and failed rollbacks.
func UniqueConflict(err error, table string, column interface{ Name() string }) bool {
	if table == "" || column == nil || !errtree.Single(err, nil) {
		return false
	}
	pg, ok := errors.AsType[*pgconn.PgError](err)
	return ok && pg != nil && pg.Code == UniqueViolation && pg.TableName == table && pg.ConstraintName == "index_"+table+"_on_"+column.Name()
}
