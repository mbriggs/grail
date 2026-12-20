package migrate

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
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

// Explicit snapshot inputs may be symlinks. Only publication needs a
// fixed directory handle for staging and rename.
func readSnapshot(path string) ([]byte, error) {
	return fs.ReadFile(os.DirFS(filepath.Dir(path)), filepath.Base(path))
}

func writeSnapshot(path string, data []byte) error {
	old, err := readSnapshot(path)
	if err == nil && bytes.Equal(data, old) {
		return nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return publishSnapshot(path, func(f *os.File) error {
		_, err := f.Write(data)
		return err
	}, nil)
}

func (r Runner) sqliteLoad(ctx context.Context, path string) error {
	if r.URL != "" {
		return errors.New("choose either URL or SQLitePath")
	}
	data, err := readSnapshot(path)
	if err != nil {
		return err
	}
	if err := validateSQLiteScript(string(data), nil, false); err != nil {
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
