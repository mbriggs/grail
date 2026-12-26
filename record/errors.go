package record

import (
	"reflect"
	"slices"

	"github.com/mbriggs/grail/internal/errtree"
)

// IsRetryable reports a serialization failure, deadlock or SQLite lock
// conflict. Only replay operations whose effects are safe to repeat.
// A failed rollback or a second cause makes the outcome ambiguous.
func IsRetryable(err error) bool {
	return errtree.Single(err, nil) && errtree.Single(err, func(e error) bool {
		if state, ok := e.(interface{ SQLState() string }); ok {
			switch state.SQLState() {
			case "40001", "40P01":
				return true
			}
			return false
		}
		switch errtree.SQLiteCode(e) & 255 {
		case 5, 6:
			return true // SQLITE_BUSY and SQLITE_LOCKED
		}
		return false
	})
}

// IsUniqueConflict reports that a write to this table failed because another
// row already has the column's value. A composite key, a different table or
// an additional failure does not match. On PostgreSQL the table's generated
// indexes identify the constraint, so a custom name works too. For a composite
// index, match its name with pg.Constraint. On PostgreSQL the conflict aborts the
// transaction. If it has to go on, insert with ON CONFLICT DO NOTHING instead.
func (s Table[T]) IsUniqueConflict(err error, column interface {
	Name() string
	FieldName(*T) string
}) bool {
	if s.store == nil || column == nil || column.Name() == "" || !errtree.Single(err, nil) {
		return false
	}
	return errtree.Single(err, func(e error) bool { return s.store.uniqueConflict(e, column.Name()) })
}

func (s StoreFor[T]) uniqueConflict(err error, column string) bool {
	state, ok := err.(interface{ SQLState() string })
	if !ok {
		return errtree.SQLiteConstraint(err, 2067, "UNIQUE constraint failed: "+s.table+"."+column)
	}
	// pgconn exposes the catalog identifiers only as struct fields.
	v := reflect.Indirect(reflect.ValueOf(err))
	if !v.IsValid() || v.Type().Name() != "PgError" || v.Type().PkgPath() != "github.com/jackc/pgx/v5/pgconn" {
		return false
	}
	if state.SQLState() != "23505" || v.FieldByName("TableName").String() != s.table ||
		s.schema != "" && v.FieldByName("SchemaName").String() != s.schema {
		return false
	}
	name := v.FieldByName("ConstraintName").String()
	return slices.ContainsFunc(s.indexes, func(idx UniqueIndex) bool {
		return len(idx.Columns) == 1 && idx.Columns[0] == column && (idx.Name == name || idx.Constraint != "" && idx.Constraint == name)
	})
}
