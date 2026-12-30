// Package testdb provisions isolated databases for PostgreSQL integration tests.
package testdb

import (
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/pgzone"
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
	if version < 180000 {
		p.Close()
		return nil, fmt.Errorf("testdb: Grail needs PostgreSQL 18 or newer, and this server runs version %d", version/10000)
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

// dropWait is long because a drop waits for a checkpoint, which a busy machine delays.
const dropWait = time.Minute

func dropDatabase(name string) string {
	return "DROP DATABASE " + pgx.Identifier{name}.Sanitize() + " WITH (FORCE)"
}

// leftBehind reports a database that couldn't be dropped. Running out of time says
// something about the machine, not about the test that used it.
func leftBehind(ctx context.Context, t testing.TB, name string, err error) {
	t.Helper()
	if ctx.Err() != nil {
		t.Logf("testdb: no time to drop %s, so drop it yourself: %v", name, err)
		return
	}
	t.Errorf("testdb: drop %s: %v", name, err)
}

// Return only a successfully reset database to the shared pool. A reset
// timeout must not consume the time available to discard the database.
func releaseDB(parent context.Context, t testing.TB, admin *pgxpool.Pool, key string, entry *pooledDB, clean bool) {
	t.Helper()
	if !clean {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), dropWait)
		defer cancel()
		if _, err := admin.Exec(ctx, dropDatabase(entry.name)); err != nil {
			leftBehind(ctx, t, entry.name, err)
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 10*time.Second)
	defer cancel()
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

func openPool(t testing.TB, connURL, name string, session ...func(*pgxpool.Config)) *pgxpool.Pool {
	t.Helper()
	config, err := pgxpool.ParseConfig(connURL)
	if err != nil {
		t.Fatal(err)
	}
	if config.ConnConfig.Database != name {
		t.Fatalf("unexpected target database %q", config.ConnConfig.Database)
	}
	for _, set := range session {
		set(config)
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// Fresh always creates a database, from a template if it has migrations. No other test
// ever uses it, unlike those that Postgres leases to Grail's own tests.
// Their sessions use UTC. Grail's own tests keep the server's zone and pgx's pool size.
func Fresh(t testing.TB, raw string, sources ...fs.FS) *pgxpool.Pool {
	t.Helper()
	base, err := parseBaseURL(raw)
	if err != nil {
		t.Fatal("testdb: expected a PostgreSQL administration URL")
	}
	template := ""
	if len(sources) > 0 {
		server, parseErr := pgxpool.ParseConfig(raw) // It also accepts the pool's own settings.
		if parseErr != nil {
			t.Fatal(parseErr)
		}
		if template, err = templateFor(t.Context(), server.ConnConfig, base, sources); err != nil {
			t.Fatal(err)
		}
	}
	if template != "" {
		sources = nil
	}
	return fresh(t, raw, base, sources, template, application(base))
}

// application sets up the pool of an application's test. Parallel tests share the
// server's connections, so each gets as many as pgx gives a machine with four CPUs.
func application(base *url.URL) func(*pgxpool.Config) {
	return func(config *pgxpool.Config) {
		pgzone.UTC(config.ConnConfig.RuntimeParams)
		if !base.Query().Has("pool_max_conns") {
			config.MaxConns = 4
		}
	}
}

// Clone copies an offline private fixture. The owner is responsible for
// keeping the template database alive until the last clone is created.
func Clone(t testing.TB, raw, template string) *pgxpool.Pool {
	t.Helper()
	base, err := parseBaseURL(raw)
	if err != nil {
		t.Fatal("testdb: expected a PostgreSQL administration URL")
	}
	return fresh(t, raw, base, nil, template, application(base))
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

func fresh(t testing.TB, raw string, base *url.URL, sources []fs.FS, template string, session ...func(*pgxpool.Config)) *pgxpool.Pool {
	t.Helper()
	ctx := t.Context()
	name := "grail_test_" + rand.Text()
	dbURL := databaseURL(base, name)
	// Check the effective pgx target before even the first migration.
	// The pool's parser also accepts its own settings, such as pool_max_conns.
	cfg, err := pgxpool.ParseConfig(dbURL)
	if err != nil || cfg.ConnConfig.Database != name {
		t.Fatal("testdb: could not select private database")
	}
	server, err := pgxpool.ParseConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgx.ConnectConfig(ctx, server.ConnConfig)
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
		create += " TEMPLATE " + pgx.Identifier{template}.Sanitize() + " STRATEGY FILE_COPY"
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
		dropCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dropWait)
		defer cancel()
		admin, err := pgx.ConnectConfig(dropCtx, adminConfig)
		if err != nil {
			leftBehind(dropCtx, t, name, err)
			return
		}
		defer func() {
			if closeErr := closeAdmin(dropCtx, admin); closeErr != nil && dropCtx.Err() == nil {
				t.Error(closeErr)
			}
		}()
		if _, err := admin.Exec(dropCtx, dropDatabase(name)); err != nil {
			leftBehind(dropCtx, t, name, err)
		}
	})
	if len(sources) > 0 {
		runner := migrate.Runner{Connect: migratepg.Connect, URL: dbURL, Environment: "test", Sources: sources}
		if err := runner.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	return openPool(t, dbURL, name, session...)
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

// ClosePools releases the process-wide admin connections before TestMain
// checks for leaked resources. Call only after the final test has finished.
func ClosePools() {
	adminMu.Lock()
	defer adminMu.Unlock()
	for key, st := range adminStates {
		st.pool.Close()
		delete(adminStates, key)
	}
	closeTemplates()
}
