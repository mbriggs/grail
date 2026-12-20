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
func constraint(err error, code uint16, diagnostic string) bool {
	if !errtree.Single(err, nil) {
		return false
	}
	return errtree.Single(err, func(e error) bool {
		if native, ok := e.(interface{ Code() int }); ok {
			return native.Code() == int(code) && (code == 787 || strings.HasSuffix(e.Error(), diagnostic+" (2067)"))
		}
		typ := reflect.TypeOf(e)
		if typ.Kind() == reflect.Pointer {
			typ = typ.Elem()
		}
		if typ.Name() != "Error" {
			return false
		}
		return driverConstraint(typ.PkgPath(), e, code, diagnostic)
	})
}

func driverConstraint(pkg string, e error, code uint16, diagnostic string) bool {
	switch pkg {
	case "github.com/ncruces/go-sqlite3":
		if e.Error() != "sqlite3: constraint failed: "+diagnostic {
			return false
		}
		// ExtendedCode returns a driver-defined uint16, so a structural
		// interface cannot match the method without importing the driver.
		method := reflect.ValueOf(e).MethodByName("ExtendedCode")
		if !method.IsValid() || method.Type().NumIn() != 0 || method.Type().NumOut() != 1 || method.Type().Out(0).Kind() != reflect.Uint16 {
			return false
		}
		return method.Call(nil)[0].Uint() == uint64(code)
	case "github.com/mattn/go-sqlite3":
		field := reflect.Indirect(reflect.ValueOf(e)).FieldByName("ExtendedCode")
		return field.Kind() == reflect.Int && field.Int() == int64(code) && e.Error() == diagnostic
	}
	return false
}
