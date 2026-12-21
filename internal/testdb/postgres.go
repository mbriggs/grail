// Package testdb provisions isolated databases for PostgreSQL integration tests.
package testdb

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
)

const (
	sharedSchemaLock int64 = 715230441996
	emptyDBLock            = "grail_testdb_empty"
)

type seqInfo struct {
	Name       string `json:"n"`
	OwnerTable string `json:"w,omitempty"`
	Start      int64  `json:"s"`
}

type dbMeta struct {
	Fingerprint string `json:"f"`
	checkSQL    string
	Tables      []string  `json:"t"`
	Sequences   []seqInfo `json:"s"`
	MaxOID      uint32    `json:"m"`
	HasSeeds    bool      `json:"d,omitempty"`
}

type pooledDB struct {
	name string
	url  string
	meta dbMeta
}

type migrationPool struct {
	tmplErr  error
	rawURL   string
	key      string
	tmplName string
	sources  []fs.FS
	meta     dbMeta
	tmplOnce sync.Once
	cloneMu  sync.Mutex
}

type adminState struct {
	sharedError error
	pool        *pgxpool.Pool
	sharedOnce  sync.Once
	emptyMu     sync.Mutex
}

var (
	adminMu     sync.Mutex
	adminStates = map[string]*adminState{}

	poolsMu sync.Mutex
	pools   = map[string]*migrationPool{}
)

// Postgres creates or leases a private database and resets or drops it after the pool closes.
func Postgres(t testing.TB, sources ...fs.FS) *pgxpool.Pool {
	t.Helper()
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("set GRAIL_TEST_URL for PostgreSQL integration tests")
	}
	parsed, err := parseBaseURL(raw)
	if err != nil {
		t.Fatal(err)
	}
	ephemeral := os.Getenv("GRAIL_TEST_EPHEMERAL") == "1"
	if ephemeral && len(sources) > 0 {
		return leaseMigrated(t, raw, parsed, sources)
	}
	if ephemeral {
		return leaseEmpty(t, raw, parsed)
	}
	return fresh(t, raw, parsed, sources, "")
}

func parseBaseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return nil, fmt.Errorf("GRAIL_TEST_URL must be a PostgreSQL URL")
	}
	return u, nil
}

func databaseURL(base *url.URL, name string) string {
	u := *base
	u.Path = "/" + name
	u.RawPath = ""
	params := u.Query()
	params.Del("dbname")
	params.Del("database")
	u.RawQuery = params.Encode()
	return u.String()
}

func getAdminState(ctx context.Context, raw string) (*adminState, error) {
	adminMu.Lock()
	defer adminMu.Unlock()
	if st, ok := adminStates[raw]; ok {
		return st, nil
	}
	cfg, err := pgxpool.ParseConfig(raw)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = 6
	p, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	var version int
	if err := p.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&version); err != nil {
		p.Close()
		return nil, err
	}
	if version < 150000 {
		p.Close()
		return nil, fmt.Errorf("testdb: PostgreSQL 15 or newer required for CREATE DATABASE STRATEGY FILE_COPY, got %d", version/10000)
	}
	st := &adminState{pool: p}
	adminStates[raw] = st
	return st, nil
}

func (st *adminState) ensureSharedTables(ctx context.Context) error {
	st.sharedOnce.Do(func() {
		// A single test timing out must not poison initialization for all
		// later users of this shared pool.
		setup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		st.sharedError = initSharedTables(setup, st.pool)
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return st.sharedError
}

func initSharedTables(ctx context.Context, admin *pgxpool.Pool) error {
	tx, err := admin.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", sharedSchemaLock); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, sharedTablesDDL); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

const sharedTablesDDL = `
CREATE UNLOGGED TABLE IF NOT EXISTS grail_testdb_templates (
  key text PRIMARY KEY,
  db_name text NOT NULL,
  meta jsonb NOT NULL
);
CREATE UNLOGGED TABLE IF NOT EXISTS grail_testdb_idle (
  id bigserial PRIMARY KEY,
  key text NOT NULL,
  db_name text NOT NULL UNIQUE,
  meta jsonb NOT NULL
);
CREATE INDEX IF NOT EXISTS grail_testdb_idle_key_idx ON grail_testdb_idle (key, id DESC);
`

var errLockLost = errors.New("testdb: advisory lock lost before release")

func withAdvisoryLock(ctx context.Context, admin *pgxpool.Pool, lockKey string, fn func(*pgxpool.Conn) error) (failure error) {
	conn, err := admin.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock(hashtextextended($1, 0))", lockKey); err != nil {
		// A canceled read can hide a successful session-level lock.
		errtree.Append(&err, closeAdmin(ctx, conn.Conn()))
		return err
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		var unlocked bool
		unlockErr := conn.QueryRow(unlockCtx, "SELECT pg_advisory_unlock(hashtextextended($1, 0))", lockKey).Scan(&unlocked)
		if unlockErr == nil && !unlocked {
			unlockErr = errLockLost
		}
		if unlockErr != nil {
			errtree.Append(&failure, unlockErr)
			errtree.Append(&failure, closeAdmin(ctx, conn.Conn()))
		}
	}()
	return fn(conn)
}

func closeAdmin(ctx context.Context, conn *pgx.Conn) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return conn.Close(cleanup)
}

type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (st *adminState) withEmptyLock(ctx context.Context, fn func(*pgxpool.Conn) error) error {
	st.emptyMu.Lock()
	defer st.emptyMu.Unlock()
	return withAdvisoryLock(ctx, st.pool, emptyDBLock, fn)
}

func popIdleDB(ctx context.Context, q queryRower, base *url.URL, key string) (*pooledDB, bool, error) {
	var name string
	var rawMeta []byte
	err := q.QueryRow(ctx, `
		DELETE FROM grail_testdb_idle
		WHERE id = (
			SELECT id FROM grail_testdb_idle
			WHERE key = $1
			ORDER BY id DESC
			LIMIT 1
			FOR UPDATE SKIP LOCKED
		)
		RETURNING db_name, meta`, key).Scan(&name, &rawMeta)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !strings.HasPrefix(name, "grail_test_") {
		return nil, false, fmt.Errorf("testdb: unexpected lease name %q", name)
	}
	var meta dbMeta
	if key != "" {
		if err := unmarshalMeta(rawMeta, &meta); err != nil {
			return nil, false, err
		}
	}
	return &pooledDB{name: name, url: databaseURL(base, name), meta: meta}, true, nil
}

// Return only a successfully reset database to the shared pool. A reset
// timeout must not consume the time available to discard the database.
func releaseDB(parent context.Context, t testing.TB, admin *pgxpool.Pool, key string, entry *pooledDB, clean bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 10*time.Second)
	defer cancel()
	if !clean {
		if _, err := admin.Exec(ctx, "DROP DATABASE "+pgx.Identifier{entry.name}.Sanitize()+" WITH (FORCE)"); err != nil {
			t.Errorf("testdb: discard %q: %v", entry.name, err)
		}
		return
	}
	rawMeta := []byte("{}")
	if key != "" {
		encoded, err := json.Marshal(entry.meta)
		if err != nil {
			t.Error(err)
			return
		}
		rawMeta = encoded
	}
	_, err := admin.Exec(ctx, `
		INSERT INTO grail_testdb_idle (key, db_name, meta)
		VALUES ($1, $2, $3)
		ON CONFLICT (db_name) DO UPDATE SET key = EXCLUDED.key, meta = EXCLUDED.meta`,
		key, entry.name, rawMeta)
	// A lost reply could mean another test already owns this database.
	if err != nil {
		t.Errorf("testdb: return %q to pool: %v", entry.name, err)
	}
}

func unmarshalMeta(raw []byte, meta *dbMeta) error {
	if err := json.Unmarshal(raw, meta); err != nil {
		return err
	}
	meta.checkSQL = buildCheckSQL(meta.Tables, meta.Sequences)
	return nil
}

func openPool(t testing.TB, connURL, name string) *pgxpool.Pool {
	t.Helper()
	config, err := pgxpool.ParseConfig(connURL)
	if err != nil {
		t.Fatal(err)
	}
	if config.ConnConfig.Database != name {
		t.Fatalf("unexpected target database %q", config.ConnConfig.Database)
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// Fresh always creates a database. Application tests never participate
// in the verification harness's shared template or idle database pools.
func Fresh(t testing.TB, raw string, sources ...fs.FS) *pgxpool.Pool {
	t.Helper()
	base, err := parseBaseURL(raw)
	if err != nil {
		t.Fatal("testdb: expected a PostgreSQL administration URL")
	}
	return fresh(t, raw, base, sources, "")
}

// Clone copies an offline private fixture. The owner is responsible for
// keeping the template database alive until the last clone is created.
func Clone(t testing.TB, raw, template string) *pgxpool.Pool {
	t.Helper()
	base, err := parseBaseURL(raw)
	if err != nil {
		t.Fatal("testdb: expected a PostgreSQL administration URL")
	}
	return fresh(t, raw, base, nil, template)
}

func waitForTemplate(ctx context.Context, admin *pgx.Conn, name string) error {
	const maxTemplateWait = 5 * time.Second
	ctx, cancel := context.WithTimeout(ctx, maxTemplateWait)
	defer cancel()
	for {
		var idle bool
		if err := admin.QueryRow(ctx, "SELECT NOT EXISTS (SELECT FROM pg_stat_activity WHERE datname=$1)", name).Scan(&idle); err != nil || idle {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func fresh(t testing.TB, raw string, base *url.URL, sources []fs.FS, template string) *pgxpool.Pool {
	t.Helper()
	ctx := t.Context()
	name := "grail_test_" + rand.Text()
	dbURL := databaseURL(base, name)
	// Check the effective pgx target before even the first migration.
	cfg, err := pgx.ParseConfig(dbURL)
	if err != nil || cfg.Database != name {
		t.Fatal("testdb: could not select private database")
	}
	admin, err := pgx.Connect(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := closeAdmin(ctx, admin); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	adminConfig := admin.Config()
	ident := pgx.Identifier{name}.Sanitize()
	create := "CREATE DATABASE " + ident
	if template != "" {
		create += " TEMPLATE " + pgx.Identifier{template}.Sanitize()
	}
	if template != "" {
		// Pool.Close waits for clients, but the backend can still be exiting.
		// Observe the private template from the admin connection before cloning.
		if err := waitForTemplate(ctx, admin, template); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := admin.Exec(ctx, create); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		dropCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		admin, err := pgx.ConnectConfig(dropCtx, adminConfig)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() {
			if closeErr := closeAdmin(dropCtx, admin); closeErr != nil {
				t.Error(closeErr)
			}
		}()
		if _, err := admin.Exec(dropCtx, "DROP DATABASE "+ident+" WITH (FORCE)"); err != nil {
			t.Error(err)
		}
	})
	if len(sources) > 0 {
		runner := migrate.Runner{Connect: migratepg.Connect, URL: dbURL, Environment: "test", Sources: sources}
		if err := runner.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	return openPool(t, dbURL, name)
}

func leaseEmpty(t testing.TB, raw string, base *url.URL) *pgxpool.Pool {
	t.Helper()
	ctx := t.Context()
	st, err := getAdminState(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	if ensureSharedTablesErr := st.ensureSharedTables(ctx); ensureSharedTablesErr != nil {
		t.Fatal(ensureSharedTablesErr)
	}
	entry, ok, err := popIdleDB(ctx, st.pool, base, "")
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		err = st.withEmptyLock(ctx, func(conn *pgxpool.Conn) error {
			var popped bool
			entry, popped, err = popIdleDB(ctx, conn, base, "")
			if err != nil || popped {
				return err
			}
			name := "grail_test_" + rand.Text()
			ident := pgx.Identifier{name}.Sanitize()
			if _, execErr := conn.Exec(ctx, "CREATE DATABASE "+ident+" STRATEGY = FILE_COPY"); execErr != nil {
				return execErr
			}
			entry = &pooledDB{name: name, url: databaseURL(base, name)}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		releaseDB(ctx, t, st.pool, "", entry, resetEmptyDatabase(releaseCtx, entry))
	})
	return openPool(t, entry.url, entry.name)
}

func connectReset(ctx context.Context, dbURL string) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig(dbURL)
	if err != nil {
		return nil, err
	}
	cfg.RuntimeParams["application_name"] = "grail_testdb_reset"
	return pgx.ConnectConfig(ctx, cfg)
}

func resetEmptyDatabase(ctx context.Context, entry *pooledDB) (clean bool) {
	conn, err := connectReset(ctx, entry.url)
	if err != nil {
		return false
	}
	defer func() {
		if closeAdmin(ctx, conn) != nil {
			clean = false
		}
	}()
	if !terminateAndCheckSafe(ctx, conn) {
		return false
	}
	_, err = conn.Exec(ctx, resetEmptySQL)
	return err == nil
}

func terminateAndCheckSafe(ctx context.Context, conn *pgx.Conn) (clean bool) {
	var b pgx.Batch
	b.Queue(terminateOthersSQL)
	b.Queue(emptySafetySQL)
	br := conn.SendBatch(ctx, &b)
	defer func() {
		if br.Close() != nil {
			clean = false
		}
	}()
	if err := checkTerminated(br.QueryRow()); err != nil {
		return false
	}
	return br.QueryRow().Scan(&clean) == nil && clean
}

func checkTerminated(row pgx.Row) error {
	var ok bool
	if err := row.Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return errors.New("testdb: could not terminate database connections")
	}
	return nil
}

const terminateOthersSQL = `SELECT coalesce(bool_and(pg_terminate_backend(pid, 5000)), true)
FROM pg_stat_activity
WHERE datname = current_database() AND pid <> pg_backend_pid()`

const emptySafetySQL = `SELECT
  NOT EXISTS (SELECT 1 FROM pg_db_role_setting s JOIN pg_database db ON db.oid = s.setdatabase WHERE db.datname = current_database())
  AND NOT EXISTS (SELECT 1 FROM pg_prepared_xacts WHERE database = current_database())
  AND NOT EXISTS (SELECT 1 FROM pg_event_trigger)
  AND NOT EXISTS (SELECT 1 FROM pg_extension WHERE extname <> 'plpgsql')`

const resetEmptySQL = `DO $$
DECLARE r record;
BEGIN
  FOR r IN
    SELECT nspname FROM pg_namespace
    WHERE nspname NOT IN ('pg_catalog', 'information_schema', 'public')
      AND nspname NOT LIKE 'pg_toast%' AND nspname NOT LIKE 'pg_temp%'
  LOOP
    EXECUTE 'DROP SCHEMA ' || quote_ident(r.nspname) || ' CASCADE';
  END LOOP;
  DROP SCHEMA IF EXISTS public CASCADE;
  CREATE SCHEMA public;
END $$;`

func leaseMigrated(t testing.TB, raw string, base *url.URL, sources []fs.FS) *pgxpool.Pool {
	t.Helper()
	ctx := t.Context()
	st, err := getAdminState(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	if ensureSharedTablesErr := st.ensureSharedTables(ctx); ensureSharedTablesErr != nil {
		t.Fatal(ensureSharedTablesErr)
	}
	key, err := sourcesKey(sources)
	if err != nil {
		t.Fatal(err)
	}
	mp := getMigrationPool(raw, key, sources)
	entry, err := mp.acquire(ctx, st, base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		resetCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		releaseDB(ctx, t, st.pool, mp.key, entry, mp.resetDatabase(resetCtx, entry))
	})
	return openPool(t, entry.url, entry.name)
}

func sourcesKey(sources []fs.FS) (string, error) {
	h := sha256.New()
	for _, fsys := range sources {
		if err := hashFS(h, fsys); err != nil {
			return "", err
		}
		if _, err := h.Write([]byte{0}); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashFS(h io.Writer, fsys fs.FS) error {
	return fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(fsys, path)
		if err != nil {
			return err
		}
		for _, part := range [][]byte{[]byte(path), {0}, data, {0}} {
			n, writeErr := h.Write(part)
			if writeErr != nil {
				return writeErr
			}
			if n != len(part) {
				return io.ErrShortWrite
			}
		}
		return nil
	})
}

func getMigrationPool(raw, key string, sources []fs.FS) *migrationPool {
	mapKey := raw + "\x00" + key
	poolsMu.Lock()
	defer poolsMu.Unlock()
	if mp, ok := pools[mapKey]; ok {
		return mp
	}
	mp := &migrationPool{rawURL: raw, key: key, sources: sources}
	pools[mapKey] = mp
	return mp
}

func (mp *migrationPool) ensureTemplate(ctx context.Context, st *adminState, base *url.URL) error {
	mp.tmplOnce.Do(func() {
		// The template belongs to every test using this migration set.
		setup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		mp.tmplErr = mp.buildOrLoadTemplate(setup, st, base)
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return mp.tmplErr
}

func (mp *migrationPool) buildOrLoadTemplate(ctx context.Context, st *adminState, base *url.URL) error {
	return withAdvisoryLock(ctx, st.pool, "grail_tmpl:"+mp.key, func(conn *pgxpool.Conn) error {
		var name string
		var rawMeta []byte
		err := conn.QueryRow(ctx, "SELECT db_name, meta FROM grail_testdb_templates WHERE key = $1", mp.key).Scan(&name, &rawMeta)
		if err == nil {
			var meta dbMeta
			if unmarshalMetaErr := unmarshalMeta(rawMeta, &meta); unmarshalMetaErr != nil {
				return unmarshalMetaErr
			}
			mp.tmplName = name
			mp.meta = meta
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		return mp.createTemplate(ctx, conn, base)
	})
}

func closeTemplateConnections(ctx context.Context, conn *pgxpool.Conn, name string) error {
	row := conn.QueryRow(ctx, "SELECT coalesce(bool_and(pg_terminate_backend(pid, 5000)), true) FROM pg_stat_activity WHERE datname = $1", name)
	var stopped bool
	if err := row.Scan(&stopped); err != nil || stopped {
		return err
	}
	// The inspector can exit between pg_stat_activity listing its PID and
	// pg_terminate_backend signaling it. Require fresh evidence of an idle
	// database before publishing a template after a failed signal.
	if _, err := conn.Exec(ctx, "SELECT pg_stat_clear_snapshot()"); err != nil {
		return err
	}
	return checkTerminated(conn.QueryRow(ctx, "SELECT NOT EXISTS (SELECT FROM pg_stat_activity WHERE datname = $1)", name))
}

func (mp *migrationPool) createTemplate(ctx context.Context, conn *pgxpool.Conn, base *url.URL) (err error) {
	name := "grail_tmpl_" + mp.key[:16]
	ident := pgx.Identifier{name}.Sanitize()
	if _, execErr := conn.Exec(ctx, "CREATE DATABASE "+ident+" STRATEGY = FILE_COPY"); execErr != nil {
		return execErr
	}
	// Only discard a database we created and have not offered for reuse.
	// An interrupted publication can leave a valid template row.
	published := false
	defer func() {
		if !published {
			drop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			_, cleanup := conn.Exec(drop, "DROP DATABASE "+ident+" WITH (FORCE)")
			err = errors.Join(err, cleanup)
		}
	}()
	tmplURL := databaseURL(base, name)
	runner := migrate.Runner{Connect: migratepg.Connect, URL: tmplURL, Environment: "test", Sources: mp.sources}
	if migrateErr := runner.Migrate(ctx); migrateErr != nil {
		return migrateErr
	}
	meta, err := inspectDatabase(ctx, tmplURL)
	if err != nil {
		return err
	}
	if closeTemplateConnectionsErr := closeTemplateConnections(ctx, conn, name); closeTemplateConnectionsErr != nil {
		return closeTemplateConnectionsErr
	}
	rawMeta, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, "INSERT INTO grail_testdb_templates (key, db_name, meta) VALUES ($1, $2, $3)", mp.key, name, rawMeta); err != nil {
		// Only drop after confirming that a lost reply did not hide a commit.
		check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if probe := conn.QueryRow(check, "SELECT EXISTS (SELECT FROM grail_testdb_templates WHERE db_name=$1)", name).Scan(&published); probe != nil {
			published = true
			return errors.Join(err, probe)
		}
		return err
	}
	published = true
	mp.tmplName = name
	mp.meta = meta
	return nil
}

func (mp *migrationPool) acquire(ctx context.Context, st *adminState, base *url.URL) (*pooledDB, error) {
	if entry, ok, err := popIdleDB(ctx, st.pool, base, mp.key); err != nil || ok {
		return entry, err
	}
	if err := mp.ensureTemplate(ctx, st, base); err != nil {
		return nil, err
	}
	return mp.cloneFromTemplate(ctx, st, base)
}

func (mp *migrationPool) cloneFromTemplate(ctx context.Context, st *adminState, base *url.URL) (*pooledDB, error) {
	mp.cloneMu.Lock()
	defer mp.cloneMu.Unlock()
	if entry, ok, err := popIdleDB(ctx, st.pool, base, mp.key); err != nil || ok {
		return entry, err
	}
	var entry *pooledDB
	err := withAdvisoryLock(ctx, st.pool, "grail_tmpl:"+mp.key, func(conn *pgxpool.Conn) error {
		var popped bool
		var err error
		entry, popped, err = popIdleDB(ctx, conn, base, mp.key)
		if err != nil || popped {
			return err
		}
		name := "grail_test_" + rand.Text()
		stmt := "CREATE DATABASE " + pgx.Identifier{name}.Sanitize() +
			" TEMPLATE " + pgx.Identifier{mp.tmplName}.Sanitize() +
			" STRATEGY = FILE_COPY"
		if _, err := conn.Exec(ctx, stmt); err != nil {
			return err
		}
		entry = &pooledDB{name: name, url: databaseURL(base, name), meta: mp.meta}
		return nil
	})
	return entry, err
}

func (mp *migrationPool) resetDatabase(ctx context.Context, entry *pooledDB) bool {
	conn, err := connectReset(ctx, entry.url)
	if err != nil {
		return false
	}
	if entry.meta.HasSeeds {
		return mp.rebuildDatabase(ctx, conn, entry)
	}
	fp, dirtyTables, dirtySeqs, err := checkState(ctx, conn, entry.meta.checkSQL)
	if err == nil && fp != entry.meta.Fingerprint && cleanupAddedObjects(ctx, conn, entry.meta.MaxOID) {
		err = conn.QueryRow(ctx, "SELECT "+fingerprintExpr).Scan(&fp)
	}
	if err == nil && fp == entry.meta.Fingerprint {
		clean := clearState(ctx, conn, &entry.meta, dirtyTables, dirtySeqs) == nil
		return closeAdmin(ctx, conn) == nil && clean
	}
	return mp.rebuildDatabase(ctx, conn, entry)
}

func (mp *migrationPool) rebuildDatabase(ctx context.Context, conn *pgx.Conn, entry *pooledDB) bool {
	if !terminateAndCheckSafe(ctx, conn) {
		_ = conn.Close(ctx)
		return false
	}
	if _, err := conn.Exec(ctx, resetEmptySQL); err != nil {
		_ = conn.Close(ctx)
		return false
	}
	if closeAdmin(ctx, conn) != nil {
		return false
	}

	runner := migrate.Runner{Connect: migratepg.Connect, URL: entry.url, Environment: "test", Sources: mp.sources}
	if err := runner.Migrate(ctx); err != nil {
		return false
	}
	meta, err := inspectDatabase(ctx, entry.url)
	if err != nil {
		return false
	}
	entry.meta = meta
	return true
}

// cleanupAddedObjects drops strictly additive test fixtures (oid > cutoff)
// such as fault-injection triggers, check constraints, helper tables, and functions.
// The caller always re-verifies the full catalog fingerprint before reusing the DB.
func cleanupAddedObjects(ctx context.Context, conn *pgx.Conn, cutoff uint32) bool {
	stmt := fmt.Sprintf(dropAddedObjectsFmt, cutoff)
	_, err := conn.Exec(ctx, stmt)
	return err == nil
}

const dropAddedObjectsFmt = `DO $$
DECLARE
  cutoff oid := %d::oid;
  r record;
BEGIN
  IF EXISTS (SELECT FROM pg_event_trigger) THEN
    RETURN;
  END IF;
  FOR r IN
    SELECT t.tgname, quote_ident(n.nspname) || '.' || quote_ident(c.relname) AS tbl
    FROM pg_trigger t
    JOIN pg_class c ON c.oid = t.tgrelid
    JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE t.oid > cutoff AND t.tgrelid <= cutoff AND NOT t.tgisinternal
      AND n.nspname NOT IN ('pg_catalog', 'information_schema')
      AND n.nspname NOT LIKE 'pg_toast%%' AND n.nspname NOT LIKE 'pg_temp%%'
  LOOP
    EXECUTE 'DROP TRIGGER IF EXISTS ' || quote_ident(r.tgname) || ' ON ' || r.tbl;
  END LOOP;
  FOR r IN
    SELECT con.conname, quote_ident(n.nspname) || '.' || quote_ident(c.relname) AS tbl
    FROM pg_constraint con
    JOIN pg_class c ON c.oid = con.conrelid
    JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE con.oid > cutoff AND con.conrelid > 0 AND con.conrelid <= cutoff
      AND n.nspname NOT IN ('pg_catalog', 'information_schema')
      AND n.nspname NOT LIKE 'pg_toast%%' AND n.nspname NOT LIKE 'pg_temp%%'
    ORDER BY (con.contype = 'n')
  LOOP
    EXECUTE 'ALTER TABLE ' || r.tbl || ' DROP CONSTRAINT IF EXISTS ' || quote_ident(r.conname) || ' CASCADE';
  END LOOP;
  FOR r IN
    SELECT quote_ident(n.nspname) || '.' || quote_ident(ci.relname) AS name
    FROM pg_index idx
    JOIN pg_class ci ON ci.oid = idx.indexrelid
    JOIN pg_namespace n ON n.oid = ci.relnamespace
    WHERE idx.indexrelid > cutoff AND idx.indrelid <= cutoff
      AND n.nspname NOT IN ('pg_catalog', 'information_schema')
      AND n.nspname NOT LIKE 'pg_toast%%' AND n.nspname NOT LIKE 'pg_temp%%'
  LOOP
    EXECUTE 'DROP INDEX IF EXISTS ' || r.name || ' CASCADE';
  END LOOP;
  FOR r IN
    SELECT c.relkind, quote_ident(n.nspname) || '.' || quote_ident(c.relname) AS name
    FROM pg_class c
    JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE c.oid > cutoff AND c.relkind IN ('r', 'p', 'v', 'm', 'S')
      AND n.nspname NOT IN ('pg_catalog', 'information_schema')
      AND n.nspname NOT LIKE 'pg_toast%%' AND n.nspname NOT LIKE 'pg_temp%%'
  LOOP
    IF r.relkind = 'v' THEN
      EXECUTE 'DROP VIEW IF EXISTS ' || r.name || ' CASCADE';
    ELSIF r.relkind = 'm' THEN
      EXECUTE 'DROP MATERIALIZED VIEW IF EXISTS ' || r.name || ' CASCADE';
    ELSIF r.relkind = 'S' THEN
      EXECUTE 'DROP SEQUENCE IF EXISTS ' || r.name || ' CASCADE';
    ELSE
      EXECUTE 'DROP TABLE IF EXISTS ' || r.name || ' CASCADE';
    END IF;
  END LOOP;
  FOR r IN
    SELECT p.oid::regprocedure::text AS sig
    FROM pg_proc p
    JOIN pg_namespace n ON n.oid = p.pronamespace
    WHERE p.oid > cutoff
      AND n.nspname NOT IN ('pg_catalog', 'information_schema')
      AND n.nspname NOT LIKE 'pg_toast%%' AND n.nspname NOT LIKE 'pg_temp%%'
  LOOP
    EXECUTE 'DROP ROUTINE IF EXISTS ' || r.sig || ' CASCADE';
  END LOOP;
  FOR r IN
    SELECT quote_ident(n.nspname) || '.' || quote_ident(t.typname) AS name
    FROM pg_type t
    JOIN pg_namespace n ON n.oid = t.typnamespace
    WHERE t.oid > cutoff AND t.typtype IN ('e', 'd', 'c', 'r')
      AND n.nspname NOT IN ('pg_catalog', 'information_schema')
      AND n.nspname NOT LIKE 'pg_toast%%' AND n.nspname NOT LIKE 'pg_temp%%'
  LOOP
    EXECUTE 'DROP TYPE IF EXISTS ' || r.name || ' CASCADE';
  END LOOP;
  FOR r IN
    SELECT nspname FROM pg_namespace
    WHERE oid > cutoff
      AND nspname NOT IN ('pg_catalog', 'information_schema', 'public')
      AND nspname NOT LIKE 'pg_toast%%' AND nspname NOT LIKE 'pg_temp%%'
  LOOP
    EXECUTE 'DROP SCHEMA IF EXISTS ' || quote_ident(r.nspname) || ' CASCADE';
  END LOOP;
END $$;`

func closeBatch(br pgx.BatchResults, failure *error) {
	// pgx may return the same query error again when draining the batch.
	if err := br.Close(); err != nil && !errors.Is(*failure, err) {
		errtree.Append(failure, err)
	}
}

func checkState(ctx context.Context, conn *pgx.Conn, checkSQL string) (fp string, dirtyTables, dirtySeqs []bool, failure error) {
	var b pgx.Batch
	b.Queue(terminateOthersSQL)
	b.Queue(checkSQL)
	br := conn.SendBatch(ctx, &b)
	defer closeBatch(br, &failure)

	if err := checkTerminated(br.QueryRow()); err != nil {
		return "", nil, nil, err
	}
	if err := br.QueryRow().Scan(&fp, &dirtyTables, &dirtySeqs); err != nil {
		return "", nil, nil, err
	}
	return fp, dirtyTables, dirtySeqs, nil
}

func clearState(ctx context.Context, conn *pgx.Conn, meta *dbMeta, dirtyTables, dirtySeqs []bool) (failure error) {
	var b pgx.Batch
	truncSet := make(map[string]bool)
	var trunc []string
	for i, dirty := range dirtyTables {
		if dirty {
			tbl := meta.Tables[i]
			trunc = append(trunc, tbl)
			truncSet[tbl] = true
		}
	}
	if len(trunc) > 0 {
		b.Queue("TRUNCATE " + strings.Join(trunc, ", ") + " RESTART IDENTITY CASCADE")
	}
	var resets []string
	for i, dirty := range dirtySeqs {
		if dirty {
			seq := meta.Sequences[i]
			if seq.OwnerTable != "" && truncSet[seq.OwnerTable] {
				continue
			}
			resets = append(resets, fmt.Sprintf("setval(%s, %d, false)", pgLiteral(seq.Name), seq.Start))
		}
	}
	if len(resets) > 0 {
		b.Queue("SELECT " + strings.Join(resets, ", "))
	}
	if b.Len() == 0 {
		return nil
	}
	br := conn.SendBatch(ctx, &b)
	defer closeBatch(br, &failure)
	for range b.Len() {
		if _, err := br.Exec(); err != nil {
			return err
		}
	}
	return nil
}

func inspectDatabase(ctx context.Context, dbURL string) (_ dbMeta, failure error) {
	conn, err := connectReset(ctx, dbURL)
	if err != nil {
		return dbMeta{}, err
	}
	defer func() { errtree.Append(&failure, closeAdmin(ctx, conn)) }()

	tables, err := listUserTables(ctx, conn)
	if err != nil {
		return dbMeta{}, err
	}
	seqs, err := listUserSequences(ctx, conn)
	if err != nil {
		return dbMeta{}, err
	}
	// A migration can seed a sequence even when every table is empty.
	// Materialized views cannot be restored by truncating their source tables.
	check := buildCheckSQL(tables, seqs)
	var fp string
	var rows, advanced []bool
	var maxOID uint32
	var materialized bool
	sql := check + ", " + maxOIDExpr + ", EXISTS (SELECT 1 FROM pg_class WHERE relkind = 'm')"
	if err := conn.QueryRow(ctx, sql).Scan(&fp, &rows, &advanced, &maxOID, &materialized); err != nil {
		return dbMeta{}, err
	}
	return dbMeta{
		Tables: tables, Sequences: seqs, Fingerprint: fp, MaxOID: maxOID,
		HasSeeds: materialized || slices.Contains(rows, true) || slices.Contains(advanced, true),
		checkSQL: check,
	}, nil
}

const maxOIDExpr = `GREATEST(
  16383::oid,
  coalesce((SELECT max(oid) FROM pg_namespace WHERE oid >= 16384), 0::oid),
  coalesce((SELECT max(oid) FROM pg_class WHERE oid >= 16384), 0::oid),
  coalesce((SELECT max(oid) FROM pg_type WHERE oid >= 16384), 0::oid),
  coalesce((SELECT max(oid) FROM pg_constraint WHERE oid >= 16384), 0::oid),
  coalesce((SELECT max(oid) FROM pg_proc WHERE oid >= 16384), 0::oid),
  coalesce((SELECT max(oid) FROM pg_trigger WHERE oid >= 16384), 0::oid),
  coalesce((SELECT max(oid) FROM pg_rewrite WHERE oid >= 16384), 0::oid),
  coalesce((SELECT max(oid) FROM pg_attrdef WHERE oid >= 16384), 0::oid),
  coalesce((SELECT max(oid) FROM pg_enum WHERE oid >= 16384), 0::oid)
)`

func listUserTables(ctx context.Context, conn *pgx.Conn) ([]string, error) {
	rows, err := conn.Query(ctx, `
		SELECT quote_ident(n.nspname) || '.' || quote_ident(c.relname)
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.oid >= 16384
		  AND c.relkind IN ('r', 'p')
		  AND n.nspname NOT IN ('pg_catalog', 'information_schema')
		  AND n.nspname NOT LIKE 'pg_toast%'
		  AND n.nspname NOT LIKE 'pg_temp%'
		  AND NOT (n.nspname = 'public' AND c.relname IN ('schema_migrations', 'grail_metadata'))
		ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		tables = append(tables, name)
	}
	return tables, rows.Err()
}

func listUserSequences(ctx context.Context, conn *pgx.Conn) ([]seqInfo, error) {
	rows, err := conn.Query(ctx, `
		SELECT quote_ident(n.nspname) || '.' || quote_ident(c.relname),
		       s.seqstart,
		       coalesce(quote_ident(tn.nspname) || '.' || quote_ident(tc.relname), '')
		FROM pg_sequence s
		JOIN pg_class c ON c.oid = s.seqrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		LEFT JOIN pg_depend dep
		  ON dep.objid = s.seqrelid
		 AND dep.classid = 'pg_class'::regclass
		 AND dep.refclassid = 'pg_class'::regclass
		 AND dep.deptype IN ('a', 'i')
		LEFT JOIN pg_class tc ON tc.oid = dep.refobjid
		LEFT JOIN pg_namespace tn ON tn.oid = tc.relnamespace
		WHERE s.seqrelid >= 16384
		  AND n.nspname NOT IN ('pg_catalog', 'information_schema')
		  AND n.nspname NOT LIKE 'pg_toast%'
		  AND n.nspname NOT LIKE 'pg_temp%'
		ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var seqs []seqInfo
	for rows.Next() {
		var s seqInfo
		if err := rows.Scan(&s.Name, &s.Start, &s.OwnerTable); err != nil {
			return nil, err
		}
		seqs = append(seqs, s)
	}
	return seqs, rows.Err()
}

func buildCheckSQL(tables []string, seqs []seqInfo) string {
	var b strings.Builder
	b.WriteString("SELECT ")
	b.WriteString(fingerprintExpr)
	b.WriteString(", ")
	if len(tables) == 0 {
		b.WriteString("'{}'::boolean[]")
	} else {
		b.WriteString("ARRAY[")
		for i, tbl := range tables {
			if i > 0 {
				b.WriteString(", ")
			}
			// Rolled-back writes leave heap and index pages behind. Even
			// with no visible rows these distort later plan measurements.
			fmt.Fprintf(&b, "pg_relation_size(%s) > 0 OR EXISTS (SELECT 1 FROM %s)", pgLiteral(tbl), tbl)
		}
		b.WriteString("]")
	}
	b.WriteString(", ")
	if len(seqs) == 0 {
		b.WriteString("'{}'::boolean[]")
	} else {
		b.WriteString("ARRAY[")
		for i, seq := range seqs {
			if i > 0 {
				b.WriteString(", ")
			}
			// setval(..., false) changes last_value without setting is_called.
			fmt.Fprintf(&b, "(SELECT is_called OR last_value <> %d FROM %s)", seq.Start, seq.Name)
		}
		b.WriteString("]")
	}
	return b.String()
}

func pgLiteral(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

const fingerprintExpr = `md5(concat_ws('|',
  (SELECT count(*)::text || ':' || coalesce(max(oid), 0)::text || ':' || coalesce(max(xmin::text::bigint), 0)::text
   FROM pg_namespace
   WHERE nspname NOT IN ('pg_catalog', 'information_schema')
     AND nspname NOT LIKE 'pg_toast%' AND nspname NOT LIKE 'pg_temp%'),
  (SELECT count(*)::text || ':' || coalesce(max(t.oid), 0)::text || ':' || coalesce(max(t.xmin::text::bigint), 0)::text
   FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
   WHERE t.oid >= 16384 AND t.typtype IN ('e', 'd', 'c', 'r')
     AND n.nspname NOT IN ('pg_catalog', 'information_schema')
     AND n.nspname NOT LIKE 'pg_toast%' AND n.nspname NOT LIKE 'pg_temp%'),
  (SELECT count(*)::text || ':' || coalesce(max(oid), 0)::text || ':' || coalesce(max(xmin::text::bigint), 0)::text
   FROM pg_enum WHERE oid >= 16384),
  (SELECT coalesce(md5(string_agg(
     n.nspname || '.' || c.relname || ':' || c.oid::text || ':' || c.relkind::text || ':' ||
     c.relpersistence::text || ':' || c.relnatts::text || ':' || c.relrowsecurity::text || ':' ||
     c.relforcerowsecurity::text || ':' || coalesce(c.relacl::text, '') || ':' ||
     c.relreplident::text || ':' || coalesce(array_to_string(c.reloptions, ','), '') || ':' ||
     coalesce(c.relpartbound::text, ''),
     ',' ORDER BY c.oid)), '')
   FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
   WHERE c.oid >= 16384
     AND n.nspname NOT IN ('pg_catalog', 'information_schema')
     AND n.nspname NOT LIKE 'pg_toast%' AND n.nspname NOT LIKE 'pg_temp%'),
  (SELECT count(*)::text || ':' || coalesce(max(a.xmin::text::bigint), 0)::text
   FROM pg_attribute a
   JOIN pg_class c ON c.oid = a.attrelid
   JOIN pg_namespace n ON n.oid = c.relnamespace
   WHERE a.attrelid >= 16384 AND a.attnum > 0
     AND n.nspname NOT IN ('pg_catalog', 'information_schema')
     AND n.nspname NOT LIKE 'pg_toast%' AND n.nspname NOT LIKE 'pg_temp%'),
  (SELECT count(*)::text || ':' || coalesce(max(d.oid), 0)::text || ':' || coalesce(max(d.xmin::text::bigint), 0)::text
   FROM pg_attrdef d
   JOIN pg_class c ON c.oid = d.adrelid
   JOIN pg_namespace n ON n.oid = c.relnamespace
   WHERE d.adrelid >= 16384
     AND n.nspname NOT IN ('pg_catalog', 'information_schema')
     AND n.nspname NOT LIKE 'pg_toast%' AND n.nspname NOT LIKE 'pg_temp%'),
  (SELECT count(*)::text || ':' || coalesce(max(con.oid), 0)::text || ':' || coalesce(max(con.xmin::text::bigint), 0)::text
   FROM pg_constraint con JOIN pg_namespace n ON n.oid = con.connamespace
   WHERE con.oid >= 16384 AND n.nspname NOT IN ('pg_catalog', 'information_schema')),
  (SELECT count(*)::text || ':' || coalesce(sum(idx.indexrelid::bigint), 0)::text || ':' || coalesce(max(idx.xmin::text::bigint), 0)::text
   FROM pg_index idx
   JOIN pg_class ci ON ci.oid = idx.indexrelid
   JOIN pg_namespace n ON n.oid = ci.relnamespace
   WHERE idx.indexrelid >= 16384 AND n.nspname NOT IN ('pg_catalog', 'information_schema')),
  (SELECT count(*)::text || ':' || coalesce(max(p.oid), 0)::text || ':' || coalesce(max(p.xmin::text::bigint), 0)::text
   FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
   WHERE p.oid >= 16384 AND n.nspname NOT IN ('pg_catalog', 'information_schema')),
  (SELECT count(*)::text || ':' || coalesce(max(t.oid), 0)::text || ':' || coalesce(max(t.xmin::text::bigint), 0)::text
   FROM pg_trigger t
   JOIN pg_class c ON c.oid = t.tgrelid
   JOIN pg_namespace n ON n.oid = c.relnamespace
   WHERE t.oid >= 16384 AND NOT t.tgisinternal
     AND n.nspname NOT IN ('pg_catalog', 'information_schema')),
  (SELECT count(*)::text || ':' || coalesce(max(r.oid), 0)::text || ':' || coalesce(max(r.xmin::text::bigint), 0)::text
   FROM pg_rewrite r
   JOIN pg_class c ON c.oid = r.ev_class
   JOIN pg_namespace n ON n.oid = c.relnamespace
   WHERE r.oid >= 16384 AND n.nspname NOT IN ('pg_catalog', 'information_schema')),
  (SELECT count(*)::text || ':' || coalesce(sum(s.seqrelid::bigint), 0)::text || ':' || coalesce(max(s.xmin::text::bigint), 0)::text
   FROM pg_sequence s
   JOIN pg_class c ON c.oid = s.seqrelid
   JOIN pg_namespace n ON n.oid = c.relnamespace
   WHERE s.seqrelid >= 16384 AND n.nspname NOT IN ('pg_catalog', 'information_schema')),
  (SELECT coalesce(string_agg(oid::text || ':' || xmin::text, ',' ORDER BY oid), '') FROM pg_policy),
  (SELECT md5(string_agg(d::text, ',' ORDER BY classoid, objoid, objsubid)) FROM pg_description d),
  (SELECT md5(string_agg(a::text, ',' ORDER BY oid)) FROM pg_default_acl a),
  (SELECT coalesce(string_agg(oid::text || ':' || xmin::text, ',' ORDER BY oid), '') FROM pg_event_trigger),
  (SELECT coalesce(string_agg(oid::text || ':' || xmin::text, ',' ORDER BY oid), '') FROM pg_statistic_ext),
  (SELECT coalesce(string_agg(oid::text || ':' || xmin::text, ',' ORDER BY oid), '') FROM pg_collation WHERE oid >= 16384),
  (SELECT count(*)::text FROM pg_stats
   WHERE schemaname NOT IN ('pg_catalog', 'information_schema')
     AND schemaname NOT LIKE 'pg_toast%' AND schemaname NOT LIKE 'pg_temp%'),
  (SELECT coalesce(string_agg(version, ',' ORDER BY version), '') FROM public.schema_migrations),
  (SELECT coalesce(string_agg(key || '=' || value, ',' ORDER BY key), '') FROM public.grail_metadata),
  (SELECT coalesce(string_agg(coalesce(array_to_string(s.setconfig, ','), ''), ',' ORDER BY s.setrole), '')
   FROM pg_db_role_setting s JOIN pg_database db ON db.oid = s.setdatabase
   WHERE db.datname = current_database()),
  (SELECT coalesce(string_agg(extname || ':' || extversion, ',' ORDER BY extname), '')
   FROM pg_extension),
  (SELECT count(*)::text FROM pg_prepared_xacts WHERE database = current_database())
))`

// ClosePools releases the process-wide admin connections before TestMain
// checks for leaked resources. Call only after the final test has finished.
func ClosePools() {
	adminMu.Lock()
	defer adminMu.Unlock()
	for key, st := range adminStates {
		st.pool.Close()
		delete(adminStates, key)
	}
}
