package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/migrate"
)

func (c cli) database(ctx context.Context, r migrate.Runner, op string) (result error) {
	cfg, err := parseDatabaseConfig(r.URL)
	if err != nil {
		return err
	}
	name := cfg.Database
	if name == "" || name == "postgres" || name == "template0" || name == "template1" {
		return fmt.Errorf("refusing database administration for %q", name)
	}
	cfg.Database = "postgres"
	admin, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer closePostgres(ctx, admin, &result)
	if op == "db:drop" || op == "db:reset" {
		if r.Environment == "production" || c.getenv("GRAIL_CONFIRM_DROP") != name {
			return fmt.Errorf("drop blocked for %q (requires non-production and GRAIL_CONFIRM_DROP matching database name)", name)
		}
		if err := dropDatabase(ctx, admin, name, r); err != nil {
			return err
		}
		if op == "db:drop" {
			return nil
		}
	}
	return createDatabase(ctx, admin, name)
}

func createDatabase(ctx context.Context, admin *pgx.Conn, name string) error {
	_, err := admin.Exec(ctx, "CREATE DATABASE "+quote(name))
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "42P04" {
		return nil
	}
	return err
}

func dropDatabase(ctx context.Context, admin *pgx.Conn, name string, r migrate.Runner) error {
	// Give the check connection a moment to exit. Never terminate other clients.
	for attempt := 0; ; attempt++ {
		if err := checkDrop(ctx, r); err != nil {
			return err
		}
		_, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+quote(name))
		if err == nil {
			return nil
		}
		var inUse *pgconn.PgError
		if attempt == 1 || !errors.As(err, &inUse) || inUse.Code != "55006" {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func checkDrop(ctx context.Context, r migrate.Runner) (result error) {
	conn, err := connectDatabase(ctx, r.URL)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "3D000" {
		return nil
	}
	if err != nil {
		return err
	}
	defer closePostgres(ctx, conn, &result)
	return checkDropEnvironment(ctx, conn, r.Environment)
}

func checkDropEnvironment(ctx context.Context, conn *pgx.Conn, environment string) error {
	var exists bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass('public.grail_metadata') IS NOT NULL").Scan(&exists); err != nil {
		return err
	}
	if !exists {
		var empty bool
		if err := conn.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname NOT LIKE 'pg_%' AND n.nspname <> 'information_schema')`).Scan(&empty); err != nil {
			return err
		}
		if !empty {
			return errors.New("database has no Grail environment metadata")
		}
		return nil
	}
	var stored string
	err := conn.QueryRow(ctx, "SELECT value FROM public.grail_metadata WHERE key='environment'").Scan(&stored)
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("database has no Grail environment metadata")
	}
	if err != nil {
		return err
	}
	if stored != environment {
		return fmt.Errorf("cannot drop %q database from %q", stored, environment)
	}
	return nil
}

func (c cli) needsInitialization(ctx context.Context, r migrate.Runner) (fresh bool, result error) {
	conn, err := connectDatabase(ctx, r.URL)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "3D000" {
		if databaseErr := c.database(ctx, r, "db:create"); databaseErr != nil {
			return false, databaseErr
		}
		conn, err = connectDatabase(ctx, r.URL)
	}
	if err != nil {
		return false, err
	}
	defer closePostgres(ctx, conn, &result)
	if err := conn.QueryRow(ctx, "SELECT to_regclass('public.schema_migrations') IS NULL").Scan(&fresh); err != nil {
		return false, err
	}
	return fresh, nil
}

func (c cli) prepare(ctx context.Context, r migrate.Runner, schema string) error {
	fresh, err := c.needsInitialization(ctx, r)
	if err != nil {
		return err
	}
	if fresh {
		if loadSchemaIfPresentErr := loadSchemaIfPresent(ctx, r, schema); loadSchemaIfPresentErr != nil {
			return loadSchemaIfPresentErr
		}
	}
	if migrateErr := r.Migrate(ctx); migrateErr != nil {
		return migrateErr
	}
	if !fresh {
		return nil
	}
	if initializeErr := r.Initialize(ctx); initializeErr != nil {
		return initializeErr
	}
	exists, err := fileExists(c.path("db/seeds.sql"))
	if err != nil || !exists {
		return err
	}
	return c.seed(ctx, r)
}

func fileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	return err == nil, err
}

func loadSchemaIfPresent(ctx context.Context, r migrate.Runner, path string) error {
	exists, err := fileExists(path)
	if err != nil || !exists {
		return err
	}
	return r.Load(ctx, path)
}

func (c cli) seed(ctx context.Context, r migrate.Runner) error {
	data, err := os.ReadFile(c.path("db/seeds.sql"))
	if err != nil {
		return err
	}
	return r.Seed(ctx, string(data))
}

// fromVariables has pgx and PostgreSQL's own tools take everything from PGDATABASE, PGHOST
// and the other variables.
const fromVariables = "postgres://"

// databaseURL needs PGDATABASE, since a host alone would lead to a database nobody named.
func (c cli) databaseURL() string {
	if url := c.getenv("DATABASE_URL"); url != "" {
		return url
	}
	if c.getenv("PGDATABASE") != "" {
		return fromVariables
	}
	return ""
}

// announceDatabase names a database that came from variables, which a shell can have set for
// something else.
func announceDatabase(to io.Writer, url string) error {
	if url != fromVariables {
		return nil
	}
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		return errors.New("invalid PostgreSQL variables, such as PGPORT")
	}
	_, err = fmt.Fprintf(to, "DATABASE_URL isn't set. Using the database %q on %s from PGDATABASE.\n", cfg.Database, cfg.Host)
	return err
}

// Parse errors can contain the complete connection string, including passwords.
func parseDatabaseConfig(raw string) (*pgx.ConnConfig, error) {
	cfg, err := pgx.ParseConfig(raw)
	if err != nil {
		return nil, errors.New("invalid DATABASE_URL")
	}
	return cfg, nil
}

func connectDatabase(ctx context.Context, raw string) (*pgx.Conn, error) {
	cfg, err := parseDatabaseConfig(raw)
	if err != nil {
		return nil, err
	}
	return pgx.ConnectConfig(ctx, cfg)
}

// Give the connection a bounded chance to shut down even after SIGINT.
func closePostgres(ctx context.Context, conn *pgx.Conn, result *error) {
	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := conn.Close(closeCtx); err != nil {
		*result = errors.Join(*result, err)
	}
}
