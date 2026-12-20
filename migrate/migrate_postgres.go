//go:build !grail_sqlite

package migrate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Accept the application's pool URL but use one dedicated migration connection.
func (r Runner) connect(ctx context.Context) (*pgx.Conn, error) {
	cfg, err := pgxpool.ParseConfig(r.URL)
	if err != nil {
		return nil, err
	}
	return pgx.ConnectConfig(ctx, cfg.ConnConfig)
}

// Status reports the union of files and recorded versions without writing.
func (r Runner) Status(ctx context.Context) ([]Status, error) {
	if r.URL == "" && r.SQLitePath == "" {
		return nil, errors.New("missing database URL or SQLitePath")
	}
	if r.SQLitePath != "" {
		return r.sqliteStatus(ctx)
	}
	conn, err := r.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	return r.status(ctx, conn)
}

// Seed executes trusted application SQL in one transaction under the
// migration lock. Empty scripts are allowed. As with migrations, the
// script must leave transaction control to the runner.
func (r Runner) Seed(ctx context.Context, body string) error {
	if r.SQLitePath != "" {
		return r.sqliteSeed(ctx, body)
	}
	if r.URL == "" {
		return errors.New("missing database URL or SQLitePath")
	}
	conn, err := r.acquire(ctx)
	if err != nil {
		return err
	}
	defer releaseLock(ctx, conn)
	if err := checkPending(r.status(ctx, conn)); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, body)
		if err == nil && tx.Conn().PgConn().TxStatus() != 'T' {
			return errors.New("seed escaped its transaction")
		}
		return err
	})
}

func (r Runner) status(ctx context.Context, conn *pgx.Conn) ([]Status, error) {
	files, err := discover(r.Sources)
	if err != nil {
		return nil, err
	}
	versions, err := applied(ctx, conn)
	if err != nil {
		return nil, err
	}
	return r.merge(files, versions), nil
}

type postgresReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

// CheckPostgres checks the application's embedded migrations against migration history.
// Pass a pgx connection or pool. The check never applies migrations.
func CheckPostgres(ctx context.Context, db postgresReader, embedded fs.FS) error {
	if embedded == nil {
		return errors.New("missing embedded migrations")
	}
	versions, err := applied(ctx, db)
	if err != nil {
		return err
	}
	return checkApplication(embedded, versions)
}

func applied(ctx context.Context, conn postgresReader) (map[Version]bool, error) {
	var exists bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass('public.schema_migrations') IS NOT NULL").Scan(&exists); err != nil || !exists {
		return nil, err
	}
	rows, err := conn.Query(ctx, "SELECT version::bigint FROM public.schema_migrations")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return recordedVersions(rows)
}

const migrationLockID int64 = 715230441995

// PostgreSQL scopes advisory locks to a database. Explicitly unlocking before
// closing guarantees the lock is released before the caller retries, while
// closing the dedicated session still releases it if the connection fails.
func (r Runner) acquire(ctx context.Context) (*pgx.Conn, error) {
	if r.URL == "" {
		return nil, errors.New("missing database URL")
	}
	if r.SQLitePath != "" {
		return nil, errors.New("choose either URL or SQLitePath")
	}
	conn, err := r.connect(ctx)
	if err != nil {
		return nil, err
	}
	var acquired bool
	err = conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", migrationLockID).Scan(&acquired)
	if err != nil || !acquired {
		_ = conn.Close(context.WithoutCancel(ctx))
		if err != nil {
			return nil, err
		}
		return nil, ErrLocked
	}
	// Check before handing out the locked session. Every participant in
	// MigrateAll must pass this check before the first schema write.
	if err := r.checkEnvironment(ctx, conn); err != nil {
		releaseLock(ctx, conn)
		return nil, err
	}
	return conn, nil
}

func releaseLock(parent context.Context, conn *pgx.Conn) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer cancel()
	if conn.PgConn().TxStatus() != 'I' {
		_, _ = conn.Exec(ctx, "ROLLBACK")
	}
	_, _ = conn.Exec(ctx, "SELECT pg_advisory_unlock($1)", migrationLockID)
	_ = conn.Close(ctx)
}

func (r Runner) run(ctx context.Context, req request) error {
	if r.SQLitePath != "" {
		return r.sqliteRun(ctx, req)
	}
	return run(ctx, []Runner{r}, req)
}

// MigrateAll interleaves pending migrations across independent databases by
// version. Each individual migration commits independently. Ties use input order.
func MigrateAll(ctx context.Context, databases ...Runner) error {
	if len(databases) == 1 {
		return databases[0].Migrate(ctx)
	}
	for _, r := range databases {
		if r.SQLitePath != "" {
			return errors.New("MigrateAll requires PostgreSQL session locks; migrate SQLite files individually")
		}
	}
	return run(ctx, databases, request{action: latest})
}

func run(ctx context.Context, databases []Runner, req request) error {
	type step struct {
		conn   *pgx.Conn
		runner *Runner
		change
	}
	var steps []step
	type session struct {
		conn   *pgx.Conn
		runner Runner
	}
	var pending []session
	for _, r := range databases {
		conn, err := r.acquire(ctx)
		if err != nil {
			return err
		}
		defer releaseLock(ctx, conn)
		files, err := r.status(ctx, conn)
		if err != nil {
			return err
		}
		changes, err := plan(files, req)
		if err != nil {
			return err
		}
		if len(changes) > 0 {
			pending = append(pending, session{runner: r, conn: conn})
		}
		for _, c := range changes {
			steps = append(steps, step{change: c, conn: conn, runner: &r})
		}
	}
	// All databases must be locked and planned before any bookkeeping writes.
	for _, s := range pending {
		if err := s.runner.initialize(ctx, s.conn); err != nil {
			return err
		}
	}
	if len(databases) > 1 {
		slices.SortStableFunc(steps, func(a, b step) int { return byVersion(a.file, b.file) })
	}
	for _, c := range steps {
		start := time.Now()
		direction := "up"
		if c.down {
			direction = "down"
		}
		if err := c.apply(ctx, c.conn); err != nil {
			return fmt.Errorf("%s: %s %s: %w", c.conn.Config().Database, direction, c.file.Path, err)
		}
		if err := c.runner.logChange(ctx, direction, c.file.Path, start); err != nil {
			return err
		}
	}
	return nil
}

// Initialize marks an explicitly prepared database, even with no migration files.
func (r Runner) Initialize(ctx context.Context) error {
	if r.SQLitePath != "" {
		return r.sqliteWrite(ctx, sqliteImmediate, r.sqliteInitialize)
	}
	conn, err := r.acquire(ctx)
	if err != nil {
		return err
	}
	defer releaseLock(ctx, conn)
	return r.initialize(ctx, conn)
}

func (r Runner) checkEnvironment(ctx context.Context, conn *pgx.Conn) error {
	if r.Environment == "" {
		return nil
	}
	var exists bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass('public.grail_metadata') IS NOT NULL").Scan(&exists); err != nil || !exists {
		return err
	}
	var stored string
	err := conn.QueryRow(ctx, "SELECT value FROM public.grail_metadata WHERE key='environment'").Scan(&stored)
	if errors.Is(err, pgx.ErrNoRows) {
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

const bookkeeping = `CREATE TABLE IF NOT EXISTS public.schema_migrations(version text PRIMARY KEY);
 CREATE TABLE IF NOT EXISTS public.grail_metadata(key text PRIMARY KEY, value text NOT NULL);`

func (r Runner) initialize(ctx context.Context, conn *pgx.Conn) error {
	_, err := conn.Exec(ctx, bookkeeping)
	if err != nil || r.Environment == "" {
		return err
	}
	_, err = conn.Exec(ctx, `INSERT INTO public.grail_metadata VALUES ('environment',$1) ON CONFLICT DO NOTHING`, r.Environment)
	if err != nil {
		return err
	}
	return r.checkEnvironment(ctx, conn)
}

type executor interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func (c change) apply(ctx context.Context, conn *pgx.Conn) error {
	if c.outsideTx {
		if err := c.execute(ctx, conn); err != nil {
			return fmt.Errorf("outside transaction, inspect schema and history before retry: %w", err)
		}
		return nil
	}
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error { return c.execute(ctx, tx) })
}

func (c change) execute(ctx context.Context, db executor) error {
	tag, err := db.Exec(ctx, c.sql)
	if err != nil {
		return err
	}
	// PostgreSQL recognizes comment-only scripts without a client-side SQL parser.
	if tag.String() == "" {
		if c.down {
			return ErrIrreversible
		}
		return errors.New("empty up migration")
	}
	if conn, ok := db.(*pgx.Conn); ok && conn.PgConn().TxStatus() != 'I' {
		return errors.New("migration left a transaction open")
	}
	if tx, ok := db.(pgx.Tx); ok && tx.Conn().PgConn().TxStatus() != 'T' {
		return errors.New("migration ended the runner transaction; inspect schema before retry")
	}
	return c.recordVersion(ctx, db)
}
func (c change) recordVersion(ctx context.Context, db executor) error {
	// Record with the same role and settings that initialized history.
	// RESET leaves the session advisory lock held.
	if _, err := db.Exec(ctx, "RESET ROLE; RESET ALL"); err != nil {
		return fmt.Errorf("reset migration session: %w", err)
	}
	record := "INSERT INTO public.schema_migrations(version) VALUES ($1::bigint::text)"
	if c.down {
		record = "DELETE FROM public.schema_migrations WHERE version::bigint=$1"
	}
	tag, err := db.Exec(ctx, record, int64(c.file.Version))
	if err != nil {
		return fmt.Errorf("record version: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("expected one version change, got %d", tag.RowsAffected())
	}
	return nil
}
