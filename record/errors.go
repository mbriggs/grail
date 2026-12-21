package record

import (
	"reflect"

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

// IsUniqueConflict matches a Grail single-column unique index. A composite
// key, a different table or an additional failure does not match.
func IsUniqueConflict(err error, table string, column interface{ Name() string }) bool {
	if table == "" || column == nil || column.Name() == "" || !errtree.Single(err, nil) {
		return false
	}
	name := column.Name()
	return errtree.Single(err, func(e error) bool {
		if state, ok := e.(interface{ SQLState() string }); ok {
			// pgconn exposes the catalog identifiers only as struct fields.
			v := reflect.Indirect(reflect.ValueOf(e))
			if !v.IsValid() || v.Type().Name() != "PgError" || v.Type().PkgPath() != "github.com/jackc/pgx/v5/pgconn" {
				return false
			}
			return state.SQLState() == "23505" &&
				v.FieldByName("TableName").String() == table &&
				v.FieldByName("ConstraintName").String() == "index_"+table+"_on_"+name
		}
		return errtree.SQLiteConstraint(e, 2067, "UNIQUE constraint failed: "+table+"."+name)
	})
}
