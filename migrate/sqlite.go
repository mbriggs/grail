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
	"slices"
	"strings"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/record"
)

// Each migration gets its own physical connection. Closing it releases all
// locks and discards migration-local pragmas, attached files and temp tables.
func (r Runner) sqliteSession(ctx context.Context, readOnly bool, fn func(*sql.Conn) error) (result error) {
	if r.URL != "" {
		return errors.New("choose either URL or SQLitePath")
	}
	db, err := sqlitefile.Open(r.SQLitePath, readOnly)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			result = errors.Join(result, closeErr)
		}
	}()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil {
			result = errors.Join(result, closeErr)
		}
	}()
	err = fn(conn)
	if record.IsRetryable(err) {
		return fmt.Errorf("%w: %w", ErrLocked, err)
	}
	return err
}

func sqliteExists(ctx context.Context, c *sql.Conn, table string) (bool, error) {
	var exists bool
	err := c.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM main.sqlite_schema WHERE type='table' AND name=?)", table).Scan(&exists)
	return exists, err
}

func sqliteVersions(ctx context.Context, c *sql.Conn) (versions map[Version]bool, result error) {
	if exists, err := sqliteExists(ctx, c, "schema_migrations"); err != nil || !exists {
		return map[Version]bool{}, err
	}
	//nolint:rowserrcheck // recordedVersions checks rows.Err after iteration.
	rows, err := c.QueryContext(ctx, "SELECT version FROM main.schema_migrations")
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			result = errors.Join(result, closeErr)
		}
	}()
	return recordedVersions(rows)
}

// An exclusive migration commits before executing the script, then opens a
// second transaction for the version record. Only roll back an open scope.
type sqliteTx struct {
	*sql.Conn
	active bool
}

func (tx *sqliteTx) begin(ctx context.Context, statement string) error {
	assert.That(!tx.active, "migrate: connection already in a transaction")
	_, err := tx.ExecContext(ctx, statement)
	tx.active = err == nil
	return err
}

func (tx *sqliteTx) commit(ctx context.Context) error {
	assert.That(tx.active, "migrate: commit without ownership")
	_, err := tx.ExecContext(ctx, "COMMIT")
	if err == nil {
		tx.active = false
	}
	return err
}

func (tx *sqliteTx) rollback(ctx context.Context, result *error) {
	if !tx.active {
		return
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := tx.ExecContext(cleanup, "ROLLBACK"); err != nil {
		*result = &errtree.RollbackError{OpErr: *result, RollbackErr: err}
	}
	tx.active = false
}

func (r Runner) sqliteRead(ctx context.Context, fn func(*sql.Conn) error) error {
	return r.sqliteSession(ctx, true, func(c *sql.Conn) (result error) {
		tx := sqliteTx{Conn: c}
		if err := tx.begin(ctx, "BEGIN"); err != nil {
			return err
		}
		defer tx.rollback(ctx, &result)
		return fn(c)
	})
}

// Planning and automatic snapshot refresh can encounter an application
// that has never created its database. Explicit reads still require a file.
func (r Runner) sqliteReadIfPresent(ctx context.Context, fn func(*sql.Conn) error) error {
	if r.SQLitePath == "" {
		return errors.New("missing SQLite database path")
	}
	if _, err := os.Stat(r.SQLitePath); os.IsNotExist(err) && r.URL == "" {
		return ctx.Err()
	}
	return r.sqliteRead(ctx, fn)
}

// CheckedSQLitePath returns the absolute path of an existing application
// database after checking the binary's embedded migrations. It never opens a writer.
// An empty path selects db/<environment>.sqlite3, defaulting to development. It refuses
// a database that was prepared for another environment.
// Pass the result to sqlite.OpenPool or sqlite.OpenPool.
func CheckedSQLitePath(ctx context.Context, path, environment string, embedded fs.FS) (string, error) {
	environment, err := Environment(environment)
	if err != nil {
		return "", err
	}
	if path == "" {
		path, err = sqlitefile.DefaultPath(environment)
		if err != nil {
			return "", err
		}
	}
	file, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	// #nosec G703 -- The caller selects the database, including symlinked deployments. Only inspect its existence here.
	if _, statErr := os.Stat(file); statErr != nil {
		if os.IsNotExist(statErr) {
			return "", fmt.Errorf("check GRAIL_SQLITE_PATH or run bin/grail db:prepare: %w", statErr)
		}
		return "", statErr
	}
	if embedded == nil {
		return "", errors.New("missing embedded migrations")
	}
	r := Runner{SQLitePath: file}
	if err = r.sqliteRead(ctx, func(c *sql.Conn) error { return checkSQLiteLabel(ctx, c, environment) }); err != nil {
		return "", err
	}
	versions, err := r.sqliteHistory(ctx)
	if err != nil {
		return "", err
	}
	if err := checkApplication(embedded, versions); err != nil {
		return "", err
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
	return checkSQLiteLabel(ctx, c, r.Environment)
}

func checkSQLiteLabel(ctx context.Context, c *sql.Conn, environment string) error {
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
	return sameEnvironment(stored, environment)
}

func (r Runner) sqliteInitialize(ctx context.Context, c *sqliteTx) error {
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

func (r Runner) sqliteWrite(ctx context.Context, mode sqliteMode, fn func(context.Context, *sqliteTx) error) error {
	return r.sqliteSession(ctx, false, func(c *sql.Conn) (result error) {
		begin := "PRAGMA foreign_keys=ON; BEGIN IMMEDIATE"
		if mode == sqliteRebuild {
			begin = "PRAGMA foreign_keys=OFF; BEGIN IMMEDIATE"
		}
		if mode == sqliteExclusive {
			begin = "PRAGMA foreign_keys=ON; PRAGMA locking_mode=EXCLUSIVE; BEGIN EXCLUSIVE"
		}
		tx := sqliteTx{Conn: c}
		if err := tx.begin(ctx, begin); err != nil {
			return err
		}
		defer tx.rollback(ctx, &result)
		if err := r.sqliteEnvironment(ctx, c); err != nil {
			return err
		}
		if err := fn(ctx, &tx); err != nil {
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
		return tx.commit(ctx)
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
		if sqliteEnvironmentErr := r.sqliteEnvironment(ctx, c); sqliteEnvironmentErr != nil {
			return sqliteEnvironmentErr
		}
		var readErr error
		expected, readErr = sqliteVersions(ctx, c)
		return readErr
	})
	if err != nil {
		return err
	}
	changes, err := plan(r.merge(files, maps.Clone(expected)), req)
	if err != nil {
		return err
	}
	for _, step := range changes {
		if validateSQLiteErr := step.validateSQLite(); validateSQLiteErr != nil {
			return fmt.Errorf("%s: %w", step.file.Path, validateSQLiteErr)
		}
	}
	for _, step := range changes {
		start := time.Now()
		direction := "up"
		if step.down {
			direction = "down"
		}
		err = r.sqliteWrite(ctx, step.sqliteMode(), func(ctx context.Context, c *sqliteTx) error {
			current, sqliteVersionsErr := sqliteVersions(ctx, c.Conn)
			if sqliteVersionsErr != nil {
				return sqliteVersionsErr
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
		if err := r.logChange(ctx, direction, step.file.Path, start); err != nil {
			return err
		}
	}
	return nil
}

// checkDrops refuses a script that drops a table while others have rows that would go with it.
// Whatever replaces the old table, those rows are gone. The script can drop the other tables
// first, or directly after it.
func (tx *sqliteTx) checkDrops(ctx context.Context, tables tableChanges) (err error) {
	if len(tables.drops) == 0 {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT m.name, f."table" FROM sqlite_schema m, pragma_foreign_key_list(m.name) f
 WHERE m.type='table' AND f.on_delete IN ('CASCADE','SET NULL','SET DEFAULT') ORDER BY 1,2`)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var child, parent string
		if err = rows.Scan(&child, &parent); err != nil {
			return err
		}
		if tables.takes(child, parent) {
			return fmt.Errorf(`dropping table %s would change the rows in %s that refer to it. Start this direction with "---- grail: sqlite-rebuild ----". %s`, parent, child, rebuildOrder)
		}
	}
	return rows.Err()
}

const rebuildOrder = "Create the new table under another name, drop the old one, and then rename the new one"

// checkReferences refuses a script that renamed the old table first. SQLite then points the
// references at the old name too, and only a later insert would fail.
func (tx *sqliteTx) checkReferences(ctx context.Context, tables tableChanges) (err error) {
	if len(tables.drops) == 0 || len(tables.renamed) == 0 {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT m.name, f."table" FROM sqlite_schema m, pragma_foreign_key_list(m.name) f
 WHERE m.type='table' AND lower(f."table") NOT IN (SELECT lower(name) FROM sqlite_schema WHERE type='table') ORDER BY 1,2`)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var child, parent string
		if err = rows.Scan(&child, &parent); err != nil {
			return err
		}
		if slices.Contains(tables.renamed, strings.ToUpper(parent)) {
			return fmt.Errorf("table %s refers to %s, which is gone. %s", child, parent, rebuildOrder)
		}
	}
	return rows.Err()
}

func (r Runner) sqliteApply(ctx context.Context, c *sqliteTx, step change) error {
	if step.outsideTx {
		// Exclusive locking mode retains the file lock across this commit.
		if err := c.commit(ctx); err != nil {
			return err
		}
	}
	tables := followTables(step.sql)
	if !step.rebuild && !step.outsideTx {
		if err := c.checkDrops(ctx, tables); err != nil {
			return err
		}
	}
	if _, err := c.ExecContext(ctx, step.sql); err != nil {
		return err
	}
	if !step.outsideTx {
		if err := c.checkReferences(ctx, tables); err != nil {
			return err
		}
	}
	if step.outsideTx {
		if err := c.begin(ctx, "BEGIN EXCLUSIVE"); err != nil {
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
	if err := validateSQLiteScript(body, nil, false); err != nil {
		return err
	}
	files, err := discover(r.Sources)
	if err != nil {
		return err
	}
	return r.sqliteWrite(ctx, sqliteImmediate, func(ctx context.Context, c *sqliteTx) error {
		versions, err := sqliteVersions(ctx, c.Conn)
		if err != nil {
			return err
		}
		if checkPendingErr := checkPending(r.merge(files, versions), nil); checkPendingErr != nil {
			return checkPendingErr
		}
		_, err = c.ExecContext(ctx, body)
		return err
	})
}

func (r Runner) sqliteInit(ctx context.Context) error {
	return r.sqliteWrite(ctx, sqliteImmediate, r.sqliteInitialize)
}
