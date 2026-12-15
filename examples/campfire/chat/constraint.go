package chat

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
	"grail/record"
)

// Only translate the interrupted write's own constraint. A trigger can
// hit a namesake in another schema, and a cleanup failure must propagate.
func uniqueConflict(err error, table, name string) bool {
	pg, ok := errors.AsType[*pgconn.PgError](err)
	var joined interface{ Unwrap() []error }
	return ok && pg.Code == record.UniqueViolation &&
		pg.SchemaName == "public" && pg.TableName == table && pg.ConstraintName == name &&
		!errors.As(err, &joined)
}
