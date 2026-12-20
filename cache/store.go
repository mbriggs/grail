package cache

import "context"

// Store is the shared byte-cache API of Postgres, SQLite, Sharded and
// Local. Its private methods keep refresh leases and conditional writes
// inside the cache package. Use Typed to configure application values once.
type Store interface {
	valueStore
	Exists(context.Context, string) (bool, error)
	GetMulti(context.Context, ...string) (map[string][]byte, error)
	GetVersions(context.Context, map[string]string) (map[string][]byte, error)
	Fetch(context.Context, string, FetchOptions, func(context.Context) ([]byte, error)) ([]byte, error)
	FetchMulti(context.Context, []string, FetchOptions, func(context.Context, string) ([]byte, error)) (map[string][]byte, error)
	Local() Local
	versioned(string) Store
}

func (p SQLite) versioned(key string) Store  { return p.WithVersion(key) }
func (s Sharded) versioned(key string) Store { return s.WithVersion(key) }
func (l Local) versioned(key string) Store   { return l.WithVersion(key) }

// Local starts a fresh request view of the same underlying store.
func (l Local) Local() Local { return newLocal(l.backendStore, l.version) }

// Local preserves the codec, encryption keys, versions and size limits
// while starting an independent request cache. Copies share request state.
func (v Values[T]) Local() Values[T] {
	v.store = v.store.Local()
	return v
}
