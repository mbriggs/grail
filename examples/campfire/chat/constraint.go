package chat

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
	"grail/internal/errtree"
	"grail/record"
)

// Only translate the interrupted write's own constraint. A trigger can
// hit a namesake or even write the same table. Leave errors with server
// context native without interpreting PostgreSQL's localized text.
func uniqueConflict(err error, table, name string) bool {
	if !errtree.Single(err) {
		return false
	}
	pg, ok := errors.AsType[*pgconn.PgError](err)
	return ok && pg.Code == record.UniqueViolation && pg.Where == "" &&
		pg.SchemaName == "public" && pg.TableName == table && pg.ConstraintName == name
}
