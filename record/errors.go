package record

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
	"grail/record/internal/finder"
)

// ErrTooManyRows indicates a second row in Sole or an ambiguous SQLite link deletion.
var ErrTooManyRows = finder.ErrTooManyRows

var ErrStale = errors.New("record was changed or deleted")

// Constraint matches a specific PostgreSQL integrity violation through wrapped errors.
// Match both the SQLSTATE and the catalog name before translating a domain error.
func Constraint(err error, code, name string) bool {
	var pg *pgconn.PgError
	return name != "" && errors.As(err, &pg) && pg.Code == code && pg.ConstraintName == name
}

const (
	UniqueViolation     = "23505"
	ForeignKeyViolation = "23503"
	CheckViolation      = "23514"
)
