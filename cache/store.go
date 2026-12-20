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

func (s SQLite) versioned(key string) Store  { return s.WithVersion(key) }
func (s Sharded) versioned(key string) Store { return s.WithVersion(key) }
func (s Local) versioned(key string) Store   { return s.WithVersion(key) }

// Local starts a fresh request view of the same underlying store.
func (s Local) Local() Local { return newLocal(s.backendStore, s.version) }

// Local preserves the codec, encryption keys, versions and size limits
// while starting an independent request cache. Copies share request state.
func (v Values[T]) Local() Values[T] {
	v.store = v.store.Local()
	return v
}
