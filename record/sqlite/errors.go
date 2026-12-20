package sqlite

import (
	"reflect"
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
	if table == "" || column == nil {
		return false
	}
	return constraint(err, 2067, "UNIQUE constraint failed: "+table+"."+column.Name())
}

// Drivers expose incompatible extended code types. Keep the driver packages
// optional and require the exact native diagnostic for drivers without Code() int.
// Inspect each wrapper only after excluding branches and failed rollbacks.
func constraint(err error, code int, diagnostic string) bool {
	if !errtree.Single(err, nil) {
		return false
	}
	return errtree.Single(err, func(e error) bool {
		if native, ok := e.(interface{ Code() int }); ok {
			return native.Code() == code && (code == 787 || strings.HasSuffix(e.Error(), diagnostic+" (2067)"))
		}
		typ := reflect.TypeOf(e)
		if typ.Kind() == reflect.Pointer {
			typ = typ.Elem()
		}
		if typ.Name() != "Error" {
			return false
		}
		switch typ.PkgPath() {
		case "github.com/ncruces/go-sqlite3":
			return e.Error() == "sqlite3: constraint failed: "+diagnostic
		case "github.com/mattn/go-sqlite3":
			return e.Error() == diagnostic
		}
		return false
	})
}
