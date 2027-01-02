package migrate

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/environment"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record"
)

// Session is a dedicated PostgreSQL migration connection. Script validates
// transaction ownership and calls finish on the same session before commit.
// A nil finish requests a transactional seed without a version change.
type Session interface {
	record.DB
	Database() string
	Close(context.Context) error
	Idle() bool
	Script(context.Context, string, bool, func(record.DB, bool) error) error
}

type migrateBackend struct {
	status     func(context.Context) ([]Status, error)
	seed       func(context.Context, string) error
	run        func(context.Context, request) error
	initialize func(context.Context) error
	dump       func(context.Context, string, bool) (bool, error)
	load       func(context.Context, string) error
}

func (r Runner) backend() migrateBackend {
	if r.SQLitePath != "" {
		return migrateBackend{status: r.sqliteStatus, seed: r.sqliteSeed, run: r.sqliteRun, initialize: r.sqliteInit, dump: r.sqliteDump, load: r.sqliteLoad}
	}
	return migrateBackend{status: r.pgStatus, seed: r.pgSeed, run: r.pgRun, initialize: r.pgInitialize, dump: r.pgDump, load: r.pgLoad}
}

// Status reports the union of files and recorded versions without writing.
func (r Runner) Status(ctx context.Context) ([]Status, error) { return r.backend().status(ctx) }

// Seed executes trusted application SQL in one transaction under the migration lock.
func (r Runner) Seed(ctx context.Context, body string) error { return r.backend().seed(ctx, body) }
func (r Runner) run(ctx context.Context, req request) error  { return r.backend().run(ctx, req) }

// Initialize marks an explicitly prepared database, even with no migration files.
func (r Runner) Initialize(ctx context.Context) error { return r.backend().initialize(ctx) }

// Dump writes schema-only SQL and the exact applied set under the migration lock.
func (r Runner) Dump(ctx context.Context, path string) error {
	_, err := r.backend().dump(ctx, path, false)
	return err
}

// RefreshSnapshot leaves an existing snapshot untouched when the database
// has no migration history table yet. Check and dump under the same lock.
func (r Runner) RefreshSnapshot(ctx context.Context, path string) (bool, error) {
	return r.backend().dump(ctx, path, true)
}

// Load restores a trusted snapshot into a fresh database.
func (r Runner) Load(ctx context.Context, path string) error { return r.backend().load(ctx, path) }

// Check verifies embedded migration files against the application's own
// connection. It never applies migrations or consults the working directory.
func Check(ctx context.Context, db record.DB, embedded fs.FS) error {
	if embedded == nil {
		return errors.New("missing embedded migrations")
	}
	versions, err := applied(ctx, db)
	if err != nil {
		return err
	}
	return checkApplication(embedded, versions)
}

// Environment returns the name for a value of GRAIL_ENV, which is development when
// it's unset. It refuses names that Grail doesn't know.
func Environment(env string) (string, error) {
	return cmp.Or(env, "development"), environment.Check(env)
}

// CheckEnvironment compares GRAIL_ENV with the environment that the database was
// prepared for, so that a server or worker can't run on another one's data. A database
// without a label passes.
func CheckEnvironment(ctx context.Context, db record.DB, env string) error {
	env, err := Environment(env)
	if err != nil {
		return err
	}
	var exists bool
	var probe, query string
	switch db.Dialect() {
	case arel.PostgreSQL:
		probe = "SELECT to_regclass('public.grail_metadata') IS NOT NULL"
		query = "SELECT value FROM public.grail_metadata WHERE key='environment'"
	case arel.SQLite:
		probe = "SELECT EXISTS(SELECT 1 FROM main.sqlite_schema WHERE type='table' AND name='grail_metadata')"
		query = "SELECT value FROM main.grail_metadata WHERE key='environment'"
	default:
		return record.ErrDialectMismatch
	}
	if err := record.ScanRow(ctx, db, probe, nil, &exists); err != nil || !exists {
		return err
	}
	var stored string
	if err := record.ScanRow(ctx, db, query, nil, &stored); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	return sameEnvironment(stored, env)
}

func sameEnvironment(stored, env string) error {
	if stored == env {
		return nil
	}
	return fmt.Errorf("the database belongs to environment %q, but GRAIL_ENV means %q", stored, env)
}

func applied(ctx context.Context, db record.DB) (versions map[Version]bool, failure error) {
	var exists bool
	var probe, query string
	switch db.Dialect() {
	case arel.PostgreSQL:
		probe = "SELECT to_regclass('public.schema_migrations') IS NOT NULL"
		query = "SELECT version::bigint FROM public.schema_migrations"
	case arel.SQLite:
		probe = "SELECT EXISTS(SELECT 1 FROM main.sqlite_schema WHERE type='table' AND name='schema_migrations')"
		query = "SELECT version FROM main.schema_migrations"
	default:
		return nil, record.ErrDialectMismatch
	}
	if err := record.ScanRow(ctx, db, probe, nil, &exists); err != nil || !exists {
		return nil, err
	}
	rows, err := db.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	return recordedVersions(rows)
}

// ScriptError is a statement that the database refused. Detail can hold values of rows,
// so Error leaves it out. Show it to the person who ran the migration, not to an error tracker.
type ScriptError struct {
	Err    error
	Detail string
	Line   int // The line of the script, or of the migration's file. 0 if the database didn't say.
}

func (e *ScriptError) Error() string {
	if e.Line == 0 {
		return e.Err.Error()
	}
	return fmt.Sprintf("line %d: %v", e.Line, e.Err)
}

func (e *ScriptError) Unwrap() error { return e.Err }
