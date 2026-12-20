package migrate

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Preserve the original DDL, including STRICT, WITHOUT ROWID, partial
// indexes and triggers. Virtual tables recreate their own shadow tables.
const sqliteDDL = `
SELECT s.sql FROM main.sqlite_schema s
WHERE s.sql IS NOT NULL AND lower(s.name) NOT GLOB 'sqlite_*'
AND NOT EXISTS (SELECT 1 FROM pragma_table_list t WHERE t.schema='main'
 AND t.type='shadow' AND t.name=s.tbl_name)
ORDER BY CASE s.type WHEN 'table' THEN 1 WHEN 'index' THEN 2 WHEN 'view' THEN 3 ELSE 4 END,s.rowid`

func (r Runner) sqliteDump(ctx context.Context, path string, onlyInitialized bool) (bool, error) {
	var wrote bool
	read := r.sqliteRead
	if onlyInitialized {
		read = r.sqliteReadIfPresent
	}
	err := read(ctx, func(c *sql.Conn) (result error) {
		if err := r.sqliteEnvironment(ctx, c); err != nil {
			return err
		}
		exists, err := sqliteExists(ctx, c, "schema_migrations")
		if err != nil || !exists && onlyInitialized {
			return err
		}
		if pathErr := r.checkSnapshotPath(path); pathErr != nil {
			return pathErr
		}
		rows, err := c.QueryContext(ctx, sqliteDDL)
		if err != nil {
			return err
		}
		defer func() {
			if closeErr := rows.Close(); closeErr != nil {
				result = errors.Join(result, closeErr)
			}
		}()
		var out bytes.Buffer
		for rows.Next() {
			var ddl string
			if scanErr := rows.Scan(&ddl); scanErr != nil {
				return scanErr
			}
			// Keep the terminator clear of a trailing line comment. SQLite
			// can retain that separating newline in sqlite_schema on load.
			fmt.Fprintf(&out, "%s\n;\n", strings.TrimRight(ddl, "\r\n"))
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			return rowsErr
		}
		versions, err := sqliteVersions(ctx, c)
		if err != nil {
			return err
		}
		for _, v := range slices.Sorted(maps.Keys(versions)) {
			fmt.Fprintf(&out, "INSERT INTO schema_migrations(version) VALUES (%d);\n", v)
		}
		wrote = true
		return writeSnapshot(path, out.Bytes())
	})
	return wrote, err
}

func writeSnapshot(path string, data []byte) error {
	old, err := os.ReadFile(path)
	if err == nil && bytes.Equal(data, old) {
		return nil
	}
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".grail-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Chmod(0644); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (r Runner) sqliteLoad(ctx context.Context, path string) error {
	if r.URL != "" {
		return errors.New("choose either URL or SQLitePath")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := validateSQLiteScript(string(data), nil); err != nil {
		return err
	}
	return r.sqliteWrite(ctx, sqliteRebuild, func(ctx context.Context, c *sqliteTx) error {
		var occupied bool
		if err := c.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM main.sqlite_schema WHERE lower(name) NOT GLOB 'sqlite_*')").Scan(&occupied); err != nil {
			return err
		}
		if occupied {
			return errors.New("schema already initialized")
		}
		if _, err := c.ExecContext(ctx, string(data)); err != nil {
			return err
		}
		if err := r.sqliteInitialize(ctx, c); err != nil {
			return err
		}
		if _, err := sqliteVersions(ctx, c.Conn); err != nil {
			return err
		}
		return r.sqliteEnvironment(ctx, c.Conn)
	})
}

func (r Runner) checkSnapshotPath(path string) error {
	if old, err := os.Stat(path); err == nil {
		db, err := os.Stat(r.SQLitePath)
		if err != nil {
			return err
		}
		if os.SameFile(old, db) {
			return errors.New("snapshot destination is the SQLite database")
		}
	}
	return nil
}
