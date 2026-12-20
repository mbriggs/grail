// Package querydescribe prepares SQL without executing application statements.
package querydescribe

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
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
	for i, oid := range stmt.ParamOIDs {
		typ, err := postgresType(ctx, conn, oid)
		if err != nil {
			return d, err
		}
		d.Params = append(d.Params, recordgen.SQLField{Name: fmt.Sprintf("$%d", i+1), Type: typ})
	}
	for _, col := range stmt.Fields {
		typ, err := postgresType(ctx, conn, col.DataTypeOID)
		if err != nil {
			return d, err
		}
		d.Columns = append(d.Columns, recordgen.SQLField{Name: col.Name, Type: typ})
	}
	return d, nil
}

// Only trust built-in names. The connection may have registered a domain
// under a qualified name that hides its underlying type.
var builtinTypes = pgtype.NewMap()

func postgresType(ctx context.Context, conn *pgx.Conn, oid uint32) (string, error) {
	if typ, ok := builtinTypes.TypeForOID(oid); ok {
		return typ.Name, nil
	}
	var schema, name, kind, extension string
	var base, element uint32
	err := conn.QueryRow(ctx, `SELECT n.nspname,t.typname,t.typtype::text,t.typbasetype,t.typelem,coalesce(e.extname,'')
 FROM pg_catalog.pg_type t JOIN pg_catalog.pg_namespace n ON t.typnamespace=n.oid
 LEFT JOIN pg_catalog.pg_depend d ON d.classid='pg_catalog.pg_type'::regclass AND d.objid=t.oid AND d.deptype='e'
 LEFT JOIN pg_catalog.pg_extension e ON e.oid=d.refobjid
 WHERE t.oid=$1`, oid).Scan(&schema, &name, &kind, &base, &element, &extension)
	if err != nil {
		return "", err
	}
	switch {
	case base != 0:
		return postgresType(ctx, conn, base)
	case element != 0 && strings.HasPrefix(name, "_"):
		typ, err := postgresType(ctx, conn, element)
		return "_" + typ, err
	case kind == "e":
		return schema + "." + name, nil
	case schema == "pg_catalog" || extension == name:
		return name, nil
	}
	return "", fmt.Errorf("unsupported PostgreSQL type %s.%s", schema, name)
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
	if tail := libc.GoString(libc.AtomicLoadPUintptr(slot + 8)); !onlyComments(tail) {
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

// Preparing a second statement could have side effects for some pragmas.
func onlyComments(tail string) bool {
	for {
		tail = strings.TrimSpace(tail)
		switch {
		case tail == "":
			return true
		case strings.HasPrefix(tail, "--"):
			_, tail, _ = strings.Cut(tail, "\n")
		case strings.HasPrefix(tail, "/*"):
			_, tail, _ = strings.Cut(tail[2:], "*/")
		default:
			return false
		}
	}
}
