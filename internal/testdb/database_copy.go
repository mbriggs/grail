package testdb

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
)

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
