package cache

import (
	"context"
	"database/sql"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

// Store shares values and fixed-window counters in one cache database.
// The caller owns DB except with OpenSQLiteMemory and OwnSQLite.
type Store struct {
	DB        record.DB
	Namespace string
	owned     *sql.DB
	version   version
}

// Close releases an owned SQLite database. Borrowed pools stay open.
func (p Store) Close() error {
	if p.owned != nil {
		return p.owned.Close()
	}
	return nil
}

func (p Store) isSQLite() bool { return p.DB.Dialect() == arel.SQLite }

type scanRow func(...any) error

func (r scanRow) Scan(dest ...any) error { return r(dest...) }
func (p Store) row(ctx context.Context, query string, args ...any) record.Scanner {
	return scanRow(func(dest ...any) error { return record.ScanRow(ctx, p.DB, query, args, dest...) })
}

// Backend is the shared byte-cache API of Store, Sharded and
// Local. Its private methods keep refresh leases and conditional writes
// inside the cache package. Use Typed to configure application values once.
type Backend interface {
	valueStore
	Exists(context.Context, string) (bool, error)
	GetMulti(context.Context, ...string) (map[string][]byte, error)
	GetVersions(context.Context, map[string]string) (map[string][]byte, error)
	Fetch(context.Context, string, FetchOptions, func(context.Context) ([]byte, error)) ([]byte, error)
	FetchMulti(context.Context, []string, FetchOptions, func(context.Context, string) ([]byte, error)) (map[string][]byte, error)
	Local() Local
	versioned(string) Backend
}

func (p Store) versioned(key string) Backend   { return p.WithVersion(key) }
func (s Sharded) versioned(key string) Backend { return s.WithVersion(key) }
func (l Local) versioned(key string) Backend   { return l.WithVersion(key) }

// Local starts a fresh request view of the same underlying store.
func (l Local) Local() Local { return newLocal(l.backend, l.version) }

// Local preserves the codec, encryption keys, versions and size limits
// while starting an independent request cache. Copies share request state.
func (v Values[T]) Local() Values[T] {
	v.store = v.store.Local()
	return v
}
