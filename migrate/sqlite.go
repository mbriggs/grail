package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"time"

	"github.com/mbriggs/grail/internal/sqlitefile"
)

// Each migration gets its own physical connection. Closing it releases all
// locks and discards migration-local pragmas, attached files and temp tables.
func (r Runner) sqliteSession(ctx context.Context, readOnly bool, fn func(*sql.Conn) error) error {
	if r.URL != "" {
		return errors.New("choose either URL or SQLitePath")
	}
	db, err := sqlitefile.Open(r.SQLitePath, readOnly)
	if err != nil {
		return err
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	err = fn(conn)
	// Extended SQLite error codes store SQLITE_BUSY (5) or SQLITE_LOCKED (6) in the low byte.
	var code interface{ Code() int }
	if errors.As(err, &code) && (code.Code()&255 == 5 || code.Code()&255 == 6) {
		return fmt.Errorf("%w: %w", ErrLocked, err)
	}
	return err
}

func sqliteExists(ctx context.Context, c *sql.Conn, table string) (bool, error) {
	var exists bool
	err := c.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM main.sqlite_schema WHERE type='table' AND name=?)", table).Scan(&exists)
	return exists, err
}

func sqliteVersions(ctx context.Context, c *sql.Conn) (map[Version]bool, error) {
	if exists, err := sqliteExists(ctx, c, "schema_migrations"); err != nil || !exists {
		return map[Version]bool{}, err
	}
	rows, err := c.QueryContext(ctx, "SELECT version FROM main.schema_migrations")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return recordedVersions(rows)
}

func (r Runner) sqliteRead(ctx context.Context, fn func(*sql.Conn) error) error {
	return r.sqliteSession(ctx, true, func(c *sql.Conn) error {
		if _, err := c.ExecContext(ctx, "BEGIN"); err != nil {
			return err
		}
		defer c.ExecContext(context.Background(), "ROLLBACK")
		return fn(c)
	})
}

// Planning and automatic snapshot refresh can encounter an application
// that has never created its database. Explicit reads still require a file.
func (r Runner) sqliteReadIfPresent(ctx context.Context, fn func(*sql.Conn) error) error {
	if _, err := os.Stat(r.SQLitePath); os.IsNotExist(err) && r.URL == "" {
		return ctx.Err()
	}
	return r.sqliteRead(ctx, fn)
}

// CheckedSQLitePath returns the absolute path of an existing application
// database after checking the binary's embedded migrations and any migrations
// in db/migrate under the current directory. It never opens a writer.
// An empty path selects db/<GRAIL_ENV>.sqlite3, defaulting to development.
// Pass the result to sqlite.Open or sqlite.OpenWithBackgroundCheckpoints.
func CheckedSQLitePath(ctx context.Context, path string, embedded fs.FS) (string, error) {
	if path == "" {
		var err error
		path, err = sqlitefile.DefaultPath(os.Getenv("GRAIL_ENV"))
		if err != nil {
			return "", err
		}
	}
	file, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(file); err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("check GRAIL_SQLITE_PATH or run bin/grail db:prepare: %w", err)
		}
		return "", err
	}
	if embedded == nil {
		return "", errors.New("missing embedded migrations")
	}
	r := Runner{SQLitePath: file, Sources: []fs.FS{embedded}}
	versions, err := r.sqliteHistory(ctx)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat("db/migrate"); !os.IsNotExist(err) {
		r.Sources = append(r.Sources, os.DirFS("db/migrate"))
	}
	// Both sources normally contain the same versions. Check them separately
	// against one snapshot so neither can hide a requirement of the other.
	for _, source := range r.Sources {
		files, err := discover([]fs.FS{source})
		if err != nil {
			return "", err
		}
		if err := checkPending(r.merge(files, maps.Clone(versions)), nil); err != nil {
			return "", err
		}
	}
	return file, nil
}

func (r Runner) sqliteStatus(ctx context.Context) ([]Status, error) {
	files, err := discover(r.Sources)
	if err != nil {
		return nil, err
	}
	versions, err := r.sqliteHistory(ctx)
	if err != nil {
		return nil, err
	}
	return r.merge(files, versions), nil
}

func (r Runner) sqliteHistory(ctx context.Context) (map[Version]bool, error) {
	var versions map[Version]bool
	err := r.sqliteRead(ctx, func(c *sql.Conn) error {
		var err error
		versions, err = sqliteVersions(ctx, c)
		return err
	})
	return versions, err
}

func (r Runner) sqliteEnvironment(ctx context.Context, c *sql.Conn) error {
	if r.Environment == "" {
		return nil
	}
	if exists, err := sqliteExists(ctx, c, "grail_metadata"); err != nil || !exists {
		return err
	}
	var stored string
	err := c.QueryRowContext(ctx, "SELECT value FROM main.grail_metadata WHERE key='environment'").Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if stored != r.Environment {
		return fmt.Errorf("database environment %q differs from %q", stored, r.Environment)
	}
	return nil
}

func (r Runner) sqliteInitialize(ctx context.Context, c *sql.Conn) error {
	_, err := c.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS main.schema_migrations(version INTEGER PRIMARY KEY);
 CREATE TABLE IF NOT EXISTS main.grail_metadata(key TEXT PRIMARY KEY NOT NULL,value TEXT NOT NULL)`)
	if err != nil || r.Environment == "" {
		return err
	}
	_, err = c.ExecContext(ctx, "INSERT INTO main.grail_metadata VALUES ('environment',?) ON CONFLICT(key) DO NOTHING", r.Environment)
	return err
}

type sqliteMode int

const (
	sqliteImmediate sqliteMode = iota
	sqliteRebuild
	sqliteExclusive
)

func (s script) sqliteMode() sqliteMode {
	if s.rebuild {
		return sqliteRebuild
	}
	if s.outsideTx {
		return sqliteExclusive
	}
	return sqliteImmediate
}

func (r Runner) sqliteWrite(ctx context.Context, mode sqliteMode, fn func(context.Context, *sql.Conn) error) error {
	return r.sqliteSession(ctx, false, func(c *sql.Conn) error {
		begin := "PRAGMA foreign_keys=ON; BEGIN IMMEDIATE"
		if mode == sqliteRebuild {
			begin = "PRAGMA foreign_keys=OFF; BEGIN IMMEDIATE"
		}
		if mode == sqliteExclusive {
			begin = "PRAGMA foreign_keys=ON; PRAGMA locking_mode=EXCLUSIVE; BEGIN EXCLUSIVE"
		}
		if _, err := c.ExecContext(ctx, begin); err != nil {
			return err
		}
		defer c.ExecContext(context.Background(), "ROLLBACK")
		if err := r.sqliteEnvironment(ctx, c); err != nil {
			return err
		}
		if err := fn(ctx, c); err != nil {
			return err
		}
		if mode == sqliteRebuild {
			var violations int
			if err := c.QueryRowContext(ctx, "SELECT count(*) FROM pragma_foreign_key_check").Scan(&violations); err != nil {
				return err
			}
			if violations != 0 {
				return fmt.Errorf("foreign key check failed with %d violations", violations)
			}
		}
		_, err := c.ExecContext(ctx, "COMMIT")
		return err
	})
}

func (r Runner) sqliteRun(ctx context.Context, req request) error {
	files, err := discover(r.Sources)
	if err != nil {
		return err
	}
	// Release the read snapshot before opening any migration scripts.
	// Each writer rechecks the complete history, including other scopes.
	expected := make(map[Version]bool)
	err = r.sqliteReadIfPresent(ctx, func(c *sql.Conn) error {
		if err := r.sqliteEnvironment(ctx, c); err != nil {
			return err
		}
		var err error
		expected, err = sqliteVersions(ctx, c)
		return err
	})
	if err != nil {
		return err
	}
	changes, err := plan(r.merge(files, maps.Clone(expected)), req)
	if err != nil {
		return err
	}
	for _, step := range changes {
		if err := step.validateSQLite(); err != nil {
			return fmt.Errorf("%s: %w", step.file.Path, err)
		}
	}
	for _, step := range changes {
		start := time.Now()
		direction := "up"
		if step.down {
			direction = "down"
		}
		err = r.sqliteWrite(ctx, step.sqliteMode(), func(ctx context.Context, c *sql.Conn) error {
			current, err := sqliteVersions(ctx, c)
			if err != nil {
				return err
			}
			if !maps.Equal(current, expected) {
				return fmt.Errorf("%w: migration history changed", ErrLocked)
			}
			return r.sqliteApply(ctx, c, step)
		})
		if err != nil {
			return fmt.Errorf("%s: %s %s: %w", r.SQLitePath, direction, step.file.Path, err)
		}
		if step.down {
			delete(expected, step.file.Version)
		} else {
			expected[step.file.Version] = true
		}
		if r.Log != nil {
			fmt.Fprintf(r.Log, "%s %s (%s)\n", direction, step.file.Path, time.Since(start).Round(time.Microsecond))
		}
	}
	return nil
}

func (r Runner) sqliteApply(ctx context.Context, c *sql.Conn, step change) error {
	if step.outsideTx {
		// Exclusive locking mode retains the file lock across this commit.
		if _, err := c.ExecContext(ctx, "COMMIT"); err != nil {
			return err
		}
	}
	if _, err := c.ExecContext(ctx, step.sql); err != nil {
		return err
	}
	if step.outsideTx {
		if _, err := c.ExecContext(ctx, "BEGIN EXCLUSIVE"); err != nil {
			return err
		}
	}
	// Initialize alongside the version write, including after an exclusive
	// nontransactional operation has successfully returned.
	if err := r.sqliteInitialize(ctx, c); err != nil {
		return err
	}
	stmt := "INSERT INTO main.schema_migrations(version) VALUES (?)"
	if step.down {
		// Rails stores versions as text and may retain leading zeros.
		// Match the numeric identity checked by recordedVersions.
		stmt = "DELETE FROM main.schema_migrations WHERE CAST(version AS INTEGER)=?"
	}
	result, err := c.ExecContext(ctx, stmt, int64(step.file.Version))
	if err != nil {
		return fmt.Errorf("record version: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("expected one version change, got %d", n)
	}
	return nil
}

func (r Runner) sqliteSeed(ctx context.Context, body string) error {
	if err := validateSQLiteScript(body, nil); err != nil {
		return err
	}
	files, err := discover(r.Sources)
	if err != nil {
		return err
	}
	return r.sqliteWrite(ctx, sqliteImmediate, func(ctx context.Context, c *sql.Conn) error {
		versions, err := sqliteVersions(ctx, c)
		if err != nil {
			return err
		}
		if err := checkPending(r.merge(files, versions), nil); err != nil {
			return err
		}
		_, err = c.ExecContext(ctx, body)
		return err
	})
}
