package record

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/record/internal/finder"
)

// ErrTooManyRows indicates a second row in Sole or an ambiguous SQLite link deletion.
var ErrTooManyRows = finder.ErrTooManyRows

var ErrStale = errors.New("record was changed or deleted")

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
