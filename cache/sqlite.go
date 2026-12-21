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
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// Bind revisions as strings and cast to BLOB in SQLite. This preserves
// explicit empty revisions even with drivers that bind empty slices as NULL.
func (p Store) revision() any {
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

func (p Store) sqliteGet(ctx context.Context, key string) (value []byte, found bool, failure error) {
	ctx, op := begin(ctx, Read, 1)
	defer op.read(&found, &failure)
	var data []byte
	err := p.row(ctx, "SELECT value"+sqliteHit, p.Namespace, entryKey(key), sqliteNow{}, p.revision()).Scan(&data)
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

func (p Store) sqliteExists(ctx context.Context, key string) (found bool, failure error) {
	ctx, op := begin(ctx, Exists, 1)
	defer op.read(&found, &failure)
	var hit bool
	err := p.row(ctx, "SELECT EXISTS(SELECT 1"+sqliteHit+")", p.Namespace, entryKey(key), sqliteNow{}, p.revision()).Scan(&hit)
	return hit, err
}

// Share the same clock sample between creation and expiry. Zero TTL is
// unbounded. Bind the time and TTL in microseconds first.
const sqliteExpiry = "CASE WHEN ?2=0 THEN 9223372036854775807 ELSE ?1+?2 END"

const sqliteSet = `INSERT INTO grail_cache_entries(namespace,key,value,version,created_at,expires_at)
 VALUES(?3,?4,coalesce(?5,x''),CAST(?6 AS BLOB),?1,` + sqliteExpiry + `)
 ON CONFLICT(namespace,key) DO UPDATE SET value=excluded.value,version=excluded.version,
 expires_at=excluded.expires_at,refresh_token=NULL,refresh_until=NULL`

func (p Store) sqliteSet(ctx context.Context, key string, value []byte, ttl time.Duration) (failure error) {
	ctx, op := begin(ctx, Write, 1)
	defer op.finish(&failure)
	if err := validateTTL(ttl); err != nil {
		return err
	}
	_, err := p.DB.Exec(ctx, sqliteSet, sqliteNow{}, ttl.Microseconds(), p.Namespace, entryKey(key), value, p.revision())
	return err
}

// A deferred transaction only holds a connection. Reserve the writer
// before sampling the application clock without changing any rows.
const sqliteReserveWriter = "UPDATE grail_cache_entries SET value=value WHERE 0"

func (p Store) sqliteSetIfAbsent(ctx context.Context, key string, value []byte, ttl time.Duration) (found bool, failure error) {
	ctx, op := begin(ctx, Write, 1)
	defer op.changed(&found, &failure)
	if err := validateTTL(ttl); err != nil {
		return false, err
	}
	return record.Transaction(ctx, p.DB, func(tx record.Tx) (bool, error) {
		if _, err := tx.Exec(ctx, sqliteReserveWriter); err != nil {
			return false, err
		}
		n, err := tx.Exec(ctx, sqliteSet+" WHERE expires_at<=excluded.created_at", sqliteNow{}, ttl.Microseconds(), p.Namespace, entryKey(key), value, p.revision())
		return n == 1, err
	})
}

// Reuse one prepared statement per batch in a single snapshot. SQLite runs
// in-process, so this avoids both a bind limit and variable-sized SQL.
// Read-only batches must not reserve the writer on immediate-mode pools.
func (p Store) batch(ctx context.Context, opts *sql.TxOptions, query string, run func(*sql.Stmt) error) (failure error) {
	if managed, ok := p.DB.(record.Tx); ok {
		return managed.Transaction(ctx, func(tx record.Tx) error {
			native, err := sqlite.Unwrap(tx)
			if err != nil {
				return err
			}
			return runBatch(ctx, native, query, run)
		})
	}
	db, err := sqlite.UnwrapPool(p.DB)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer sqlrow.Rollback(tx, &failure)
	if err := runBatch(ctx, tx, query, run); err != nil {
		return err
	}
	return tx.Commit()
}

func runBatch(ctx context.Context, tx *sql.Tx, query string, run func(*sql.Stmt) error) error {
	if query == sqliteSet {
		if _, execErr := tx.ExecContext(ctx, sqliteReserveWriter); execErr != nil {
			return execErr
		}
	}
	return runPrepared(ctx, tx, query, run)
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

func writeSQLite[V []byte | Versioned[[]byte]](ctx context.Context, p Store, values map[string]V, ttl time.Duration) error {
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

func (p Store) sqliteRead(ctx context.Context, keys []string, versions map[string]string) (entries map[string][]byte, failure error) {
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

func (p Store) sqliteDelete(ctx context.Context, key string) (found bool, failure error) {
	ctx, op := begin(ctx, Delete, 1)
	defer op.changed(&found, &failure)
	n, err := p.DB.Exec(ctx, sqliteDelete, p.Namespace, entryKey(key))
	return n == 1, err
}

func (p Store) sqliteDeleteMulti(ctx context.Context, keys ...string) (affected int64, failure error) {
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

func (p Store) sqliteClear(ctx context.Context) (affected int64, failure error) {
	ctx, op := begin(ctx, Clear, 0)
	defer op.removed(&affected, &failure)
	return p.DB.Exec(ctx, "DELETE FROM grail_cache_entries WHERE namespace=?", p.Namespace)
}

// OpenSQLiteMemory returns an isolated store with the same codecs, leases, expiry,
// counters and request views as a file-backed store. Call store.Close when
// done. The database lives on its sole connection for the store's lifetime.
func OpenSQLiteMemory(ctx context.Context) (Store, error) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return Store{}, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := installMemory(ctx, db); err != nil {
		return Store{}, errors.Join(err, db.Close())
	}
	return OwnSQLite(db, ""), nil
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

// OwnSQLite transfers ownership of a SQLite pool to a Store. Close the
// returned store once all requests using the pool have completed.
func OwnSQLite(db *sql.DB, namespace string) Store {
	return Store{DB: sqlite.Wrap(db), Namespace: namespace, owned: db}
}
