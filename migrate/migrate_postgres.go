package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mbriggs/grail/record"
)

func (r Runner) connect(ctx context.Context) (Session, error) {
	if r.Connect == nil {
		return nil, errors.New("missing PostgreSQL connector: set Runner.Connect to pg.Connect")
	}
	return r.Connect(ctx, r.URL)
}

func (r Runner) pgStatus(ctx context.Context) ([]Status, error) {
	if r.URL == "" {
		return nil, errors.New("missing database URL or SQLitePath")
	}
	conn, err := r.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	return r.status(ctx, conn)
}

func (r Runner) pgSeed(ctx context.Context, body string) error {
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
	return conn.Script(ctx, body, false, nil)
}

func (r Runner) status(ctx context.Context, conn Session) ([]Status, error) {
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

const migrationLockID int64 = 715230441995

// PostgreSQL scopes advisory locks to a database. Explicitly unlocking before
// closing guarantees the lock is released before the caller retries, while
// closing the dedicated session still releases it if the connection fails.
func (r Runner) acquire(ctx context.Context) (Session, error) {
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
	var version int
	err = record.ScanRow(ctx, conn, "SELECT current_setting('server_version_num')::int/10000", nil, &version)
	if err == nil && version < 18 {
		err = fmt.Errorf("migrate: Grail needs PostgreSQL 18 or newer, and this server runs version %d", version)
	}
	var acquired bool
	if err == nil {
		err = record.ScanRow(ctx, conn, "SELECT pg_try_advisory_lock($1)", []any{migrationLockID}, &acquired)
	}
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

func releaseLock(parent context.Context, conn Session) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer cancel()
	if !conn.Idle() {
		_, _ = conn.Exec(ctx, "ROLLBACK")
	}
	_, _ = conn.Exec(ctx, "SELECT pg_advisory_unlock($1)", migrationLockID)
	_ = conn.Close(ctx)
}

func (r Runner) pgRun(ctx context.Context, req request) error {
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
		conn   Session
		runner *Runner
		change
	}
	var steps []step
	type session struct {
		conn   Session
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
			return fmt.Errorf("%s: %s %s: %w", c.conn.Database(), direction, c.file.Path, err)
		}
		if err := c.runner.logChange(ctx, direction, c.file.Path, start); err != nil {
			return err
		}
	}
	return nil
}

func (r Runner) pgInitialize(ctx context.Context) error {
	conn, err := r.acquire(ctx)
	if err != nil {
		return err
	}
	defer releaseLock(ctx, conn)
	return r.initialize(ctx, conn)
}

func (r Runner) checkEnvironment(ctx context.Context, conn Session) error {
	if r.Environment == "" {
		return nil
	}
	var exists bool
	if err := record.ScanRow(ctx, conn, "SELECT to_regclass('public.grail_metadata') IS NOT NULL", nil, &exists); err != nil || !exists {
		return err
	}
	var stored string
	err := record.ScanRow(ctx, conn, "SELECT value FROM public.grail_metadata WHERE key='environment'", nil, &stored)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return sameEnvironment(stored, r.Environment)
}

const bookkeeping = `CREATE TABLE IF NOT EXISTS public.schema_migrations(version text PRIMARY KEY);
 CREATE TABLE IF NOT EXISTS public.grail_metadata(key text PRIMARY KEY, value text NOT NULL);`

func (r Runner) initialize(ctx context.Context, conn Session) error {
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

func (c change) apply(ctx context.Context, conn Session) error {
	err := conn.Script(ctx, c.sql, c.outsideTx, func(db record.DB, empty bool) error {
		if empty {
			if c.down {
				return ErrIrreversible
			}
			return errors.New("empty up migration")
		}
		return c.recordVersion(ctx, db)
	})
	if refused, ok := errors.AsType[*ScriptError](err); ok && refused.Line > 0 {
		refused.Line += c.line - 1
	}
	if err != nil && c.outsideTx {
		return fmt.Errorf("outside transaction, inspect schema and history before retry: %w", err)
	}
	return err
}

func (c change) recordVersion(ctx context.Context, db record.DB) error {
	// Record with the same role and settings that initialized history.
	// RESET leaves the session advisory lock held.
	if _, err := db.Exec(ctx, "RESET ROLE; RESET ALL"); err != nil {
		return fmt.Errorf("reset migration session: %w", err)
	}
	statement := "INSERT INTO public.schema_migrations(version) VALUES ($1::bigint::text)"
	if c.down {
		statement = "DELETE FROM public.schema_migrations WHERE version::bigint=$1"
	}
	changed, err := db.Exec(ctx, statement, int64(c.file.Version))
	if err != nil {
		return fmt.Errorf("record version: %w", err)
	}
	if changed != 1 {
		return fmt.Errorf("expected one version change, got %d", changed)
	}
	return nil
}
