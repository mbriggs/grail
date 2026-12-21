package cache

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io/fs"
	"strings"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/sqlrow"
)

// SQLite shares values and fixed-window counters in a SQLite file.
// Use a pool configured with a busy timeout on each connection.
type SQLite struct {
	DB        *sql.DB
	Namespace string
	version   version
}

func (p SQLite) WithVersion(revision string) SQLite {
	p.version = version{revision, true}
	return p
}

// Bind revisions as strings and cast to BLOB in SQLite. This preserves
// explicit empty revisions even with drivers that bind empty slices as NULL.
func (p SQLite) revision() any {
	if p.version.present {
		return p.version.value
	}
	return nil
}

// database/sql binds arguments after it obtains a connection. Sample the
// application clock then so time spent waiting for the pool counts toward
// expiry. Batch reads already sample once inside their transaction.
type sqliteNow struct{}

func (sqliteNow) Value() (driver.Value, error) { return time.Now().UnixMicro(), nil }

const sqliteHit = ` FROM grail_cache_entries WHERE namespace=?1 AND key=?2
 AND expires_at>?3 AND value IS NOT NULL AND (version IS NULL OR ?4 IS NULL OR version=CAST(?4 AS BLOB))`

func (p SQLite) Get(ctx context.Context, key string) (value []byte, found bool, failure error) {
	ctx, op := begin(ctx, Read, 1)
	defer op.read(&found, &failure)
	var data []byte
	err := p.DB.QueryRowContext(ctx, "SELECT value"+sqliteHit, p.Namespace, entryKey(key), sqliteNow{}, p.revision()).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if data == nil {
		data = []byte{}
	}
	return data, true, nil
}

func (p SQLite) Exists(ctx context.Context, key string) (found bool, failure error) {
	ctx, op := begin(ctx, Exists, 1)
	defer op.read(&found, &failure)
	var hit bool
	err := p.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1"+sqliteHit+")", p.Namespace, entryKey(key), sqliteNow{}, p.revision()).Scan(&hit)
	return hit, err
}

// Share the same clock sample between creation and expiry. Zero TTL is
// unbounded. Bind the time and TTL in microseconds first.
const sqliteExpiry = "CASE WHEN ?2=0 THEN 9223372036854775807 ELSE ?1+?2 END"

const sqliteSet = `INSERT INTO grail_cache_entries(namespace,key,value,version,created_at,expires_at)
 VALUES(?3,?4,coalesce(?5,x''),CAST(?6 AS BLOB),?1,` + sqliteExpiry + `)
 ON CONFLICT(namespace,key) DO UPDATE SET value=excluded.value,version=excluded.version,
 expires_at=excluded.expires_at,refresh_token=NULL,refresh_until=NULL`

func (p SQLite) Set(ctx context.Context, key string, value []byte, ttl time.Duration) (failure error) {
	ctx, op := begin(ctx, Write, 1)
	defer op.finish(&failure)
	if err := validateTTL(ttl); err != nil {
		return err
	}
	_, err := p.DB.ExecContext(ctx, sqliteSet, sqliteNow{}, ttl.Microseconds(), p.Namespace, entryKey(key), value, p.revision())
	return err
}

// A deferred transaction only holds a connection. Reserve the writer
// before sampling the application clock without changing any rows.
const sqliteReserveWriter = "UPDATE grail_cache_entries SET value=value WHERE 0"

func (p SQLite) SetIfAbsent(ctx context.Context, key string, value []byte, ttl time.Duration) (found bool, failure error) {
	ctx, op := begin(ctx, Write, 1)
	defer op.changed(&found, &failure)
	if err := validateTTL(ttl); err != nil {
		return false, err
	}
	tx, err := p.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer sqlrow.Rollback(tx, &failure)
	if _, execErr := tx.ExecContext(ctx, sqliteReserveWriter); execErr != nil {
		return false, execErr
	}
	result, err := tx.ExecContext(ctx, sqliteSet+" WHERE expires_at<=excluded.created_at", sqliteNow{}, ttl.Microseconds(), p.Namespace, entryKey(key), value, p.revision())
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return n == 1, nil
}

func (p SQLite) affected(ctx context.Context, query string, args ...any) (int64, error) {
	result, err := p.DB.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// Reuse one prepared statement per batch in a single snapshot. SQLite runs
// in-process, so this avoids both a bind limit and variable-sized SQL.
// Read-only batches must not reserve the writer on immediate-mode pools.
func (p SQLite) batch(ctx context.Context, opts *sql.TxOptions, query string, run func(*sql.Stmt) error) (failure error) {
	tx, err := p.DB.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer sqlrow.Rollback(tx, &failure)
	if query == sqliteSet {
		if _, execErr := tx.ExecContext(ctx, sqliteReserveWriter); execErr != nil {
			return execErr
		}
	}
	if err := runPrepared(ctx, tx, query, run); err != nil {
		return err
	}
	return tx.Commit()
}

// Close the statement while a close failure can still abort the batch.
func runPrepared(ctx context.Context, tx *sql.Tx, query string, run func(*sql.Stmt) error) (failure error) {
	stmt, err := tx.PrepareContext(ctx, query)
	if err != nil {
		return err
	}
	defer func() { errtree.Append(&failure, stmt.Close()) }()
	return run(stmt)
}

func (p SQLite) SetMulti(ctx context.Context, values map[string][]byte, ttl time.Duration) (failure error) {
	ctx, op := begin(ctx, WriteMulti, len(values))
	defer op.finish(&failure)
	return writeSQLite(ctx, p, values, ttl)
}

func (p SQLite) SetVersions(ctx context.Context, values map[string]Versioned[[]byte], ttl time.Duration) (failure error) {
	ctx, op := begin(ctx, WriteMulti, len(values))
	defer op.finish(&failure)
	return writeSQLite(ctx, p, values, ttl)
}

func writeSQLite[V []byte | Versioned[[]byte]](ctx context.Context, p SQLite, values map[string]V, ttl time.Duration) error {
	if err := validateTTL(ttl); err != nil || len(values) == 0 {
		return err
	}
	return p.batch(ctx, nil, sqliteSet, func(stmt *sql.Stmt) error {
		now := time.Now().UnixMicro()
		for k, item := range values {
			var value []byte
			revision := p.revision()
			switch v := any(item).(type) {
			case []byte:
				value = v
			case Versioned[[]byte]:
				value, revision = v.Value, v.Version
			}
			if _, err := stmt.ExecContext(ctx, now, ttl.Microseconds(), p.Namespace, entryKey(k), value, revision); err != nil {
				return err
			}
		}
		return nil
	})
}

func (p SQLite) GetMulti(ctx context.Context, keys ...string) (map[string][]byte, error) {
	return p.read(ctx, keys, nil)
}

func (p SQLite) GetVersions(ctx context.Context, versions map[string]string) (map[string][]byte, error) {
	return p.read(ctx, versionKeys(versions), versions)
}

func (p SQLite) read(ctx context.Context, keys []string, versions map[string]string) (entries map[string][]byte, failure error) {
	ctx, op := begin(ctx, ReadMulti, len(keys))
	defer batchRead(op, &entries, &failure)
	hits := make(map[string][]byte)
	if len(keys) == 0 {
		return hits, nil
	}
	err := p.batch(ctx, &sql.TxOptions{ReadOnly: true}, "SELECT value"+sqliteHit, func(stmt *sql.Stmt) error {
		now := time.Now().UnixMicro()
		for _, key := range keys {
			revision := p.revision()
			if versions != nil {
				revision = versions[key]
			}
			var data []byte
			//grail:ignore query-in-loop Bind each key and its revision to the same prepared SQLite statement.
			err := stmt.QueryRowContext(ctx, p.Namespace, entryKey(key), now, revision).Scan(&data)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if data == nil {
				data = []byte{}
			}
			hits[key] = data
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return hits, nil
}

const sqliteDelete = "DELETE FROM grail_cache_entries WHERE namespace=? AND key=?"

func (p SQLite) Delete(ctx context.Context, key string) (found bool, failure error) {
	ctx, op := begin(ctx, Delete, 1)
	defer op.changed(&found, &failure)
	n, err := p.affected(ctx, sqliteDelete, p.Namespace, entryKey(key))
	return n == 1, err
}

func (p SQLite) DeleteMulti(ctx context.Context, keys ...string) (affected int64, failure error) {
	ctx, op := begin(ctx, DeleteMulti, len(keys))
	defer op.removed(&affected, &failure)
	if len(keys) == 0 {
		return 0, nil
	}
	var total int64
	err := p.batch(ctx, nil, sqliteDelete, func(stmt *sql.Stmt) error {
		for _, key := range keys {
			result, err := stmt.ExecContext(ctx, p.Namespace, entryKey(key))
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			total += n
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}

func (p SQLite) Clear(ctx context.Context) (affected int64, failure error) {
	ctx, op := begin(ctx, Clear, 0)
	defer op.removed(&affected, &failure)
	return p.affected(ctx, "DELETE FROM grail_cache_entries WHERE namespace=?", p.Namespace)
}

// OpenSQLiteMemory returns an isolated store with the same codecs, leases, expiry,
// counters and request views as a file-backed  Close store.DB when
// done. The database lives on its sole connection for the store's lifetime.
func OpenSQLiteMemory(ctx context.Context) (SQLite, error) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return SQLite{}, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := installMemory(ctx, db); err != nil {
		return SQLite{}, errors.Join(err, db.Close())
	}
	return SQLite{DB: db}, nil
}

func installMemory(ctx context.Context, db *sql.DB) error {
	scripts := SQLiteMigrations()
	names, err := fs.Glob(scripts, "*.sql")
	if err != nil {
		return err
	}
	for _, name := range names {
		script, err := fs.ReadFile(scripts, name)
		if err != nil {
			return err
		}
		up, _, ok := strings.Cut(string(script), "---- create above / drop below ----")
		if !ok {
			return errors.New("cache: missing migration separator in " + name)
		}
		if _, err = db.ExecContext(ctx, up); err != nil {
			return err
		}
	}
	return nil
}
