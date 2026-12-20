// Package querydescribe prepares SQL without executing application statements.
package querydescribe

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/recordgen"
	"modernc.org/libc"
	lib "modernc.org/sqlite/lib"
)

func Postgres(ctx context.Context, conn *pgx.Conn, query string) (recordgen.Description, error) {
	var d recordgen.Description
	stmt, err := conn.Prepare(ctx, "", query)
	if err != nil {
		return d, err
	}
	field := func(name string, oid uint32) recordgen.SQLField {
		f := recordgen.SQLField{Name: name}
		if typ, ok := conn.TypeMap().TypeForOID(oid); ok {
			f.Type = typ.Name
		}
		return f
	}
	for i, oid := range stmt.ParamOIDs {
		d.Params = append(d.Params, field(fmt.Sprintf("$%d", i+1), oid))
	}
	for _, col := range stmt.Fields {
		d.Columns = append(d.Columns, field(col.Name, col.DataTypeOID))
	}
	return d, nil
}

// SQLite describes a statement without running it.
// database/sql hides metadata until Query, which can execute RETURNING writes.
// Use the driver's SQLite library directly. Never step the statement.
func SQLite(path, query string) (recordgen.Description, error) {
	var d recordgen.Description
	path, err := filepath.Abs(path)
	if err != nil {
		return d, err
	}
	tls := libc.NewTLS()
	defer tls.Close()
	filename, err := libc.CString(path)
	if err != nil {
		return d, err
	}
	defer libc.Xfree(tls, filename)
	sql, err := libc.CString(query)
	if err != nil {
		return d, err
	}
	defer libc.Xfree(tls, sql)
	// SQLite writes handles and the unused SQL tail to pointer-sized slots.
	slot := tls.Alloc(16)
	defer tls.Free(16)
	rc := lib.Xsqlite3_open_v2(tls, filename, slot, lib.SQLITE_OPEN_READONLY, 0)
	db := libc.AtomicLoadPUintptr(slot)
	if db == 0 {
		return d, fmt.Errorf("SQLite open failed (%d)", rc)
	}
	defer lib.Xsqlite3_close(tls, db)
	if rc != lib.SQLITE_OK {
		return d, fmt.Errorf("open: %s", libc.GoString(lib.Xsqlite3_errmsg(tls, db)))
	}
	lib.Xsqlite3_busy_timeout(tls, db, 5000)
	if lib.Xsqlite3_prepare_v2(tls, db, sql, -1, slot, slot+8) != lib.SQLITE_OK {
		return d, fmt.Errorf("prepare: %s", libc.GoString(lib.Xsqlite3_errmsg(tls, db)))
	}
	stmt := libc.AtomicLoadPUintptr(slot)
	if stmt == 0 {
		return d, fmt.Errorf("empty statement")
	}
	defer lib.Xsqlite3_finalize(tls, stmt)
	if tail := libc.GoString(libc.AtomicLoadPUintptr(slot + 8)); strings.TrimSpace(tail) != "" {
		return d, fmt.Errorf("expected a single statement")
	}
	for i := int32(1); i <= lib.Xsqlite3_bind_parameter_count(tls, stmt); i++ {
		name := libc.GoString(lib.Xsqlite3_bind_parameter_name(tls, stmt, i))
		d.Params = append(d.Params, recordgen.SQLField{Name: name})
	}
	for i := int32(0); i < lib.Xsqlite3_column_count(tls, stmt); i++ {
		name := libc.GoString(lib.Xsqlite3_column_name(tls, stmt, i))
		typ := libc.GoString(lib.Xsqlite3_column_decltype(tls, stmt, i))
		d.Columns = append(d.Columns, recordgen.SQLField{Name: name, Type: typ})
	}
	return d, nil
}
