package migrate

import (
	"context"
	"errors"
	"io/fs"

	"github.com/mbriggs/grail/arel"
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
