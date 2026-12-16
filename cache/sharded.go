package cache

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"
)

// Sharded routes a namespace over a fixed set of caller-owned cache databases.
// Construct it with NewSharded. All processes must use the same shard names.
type Sharded struct {
	shards  *distribution
	version version
}

type distribution struct {
	names  []string
	stores []backendStore
	slots  maglev
	prefix string
}

// NewSharded copies the configuration. Each database needs its own cache
// migrations. Apply revisions to the resulting view.
func NewSharded[S Postgres | SQLite](stores map[string]S) (Sharded, error) {
	if len(stores) == 0 || len(stores) > tableSize {
		return Sharded{}, fmt.Errorf("cache: expected 1 to %d shards", tableSize)
	}
	d := &distribution{names: slices.Sorted(maps.Keys(stores))}
	var namespace string
	for i, name := range d.names {
		if name == "" {
			return Sharded{}, errors.New("cache: empty shard name")
		}
		var store backendStore
		var ns string
		var revision version
		var missing bool
		switch p := any(stores[name]).(type) {
		case Postgres:
			store, ns, revision, missing = p, p.Namespace, p.version, isNil(p.DB)
		case SQLite:
			store, ns, revision, missing = p, p.Namespace, p.version, p.DB == nil
		}
		if missing {
			return Sharded{}, fmt.Errorf("cache: missing database for shard %q", name)
		}
		if revision.present {
			return Sharded{}, fmt.Errorf("cache: shard %q already has a version", name)
		}
		if i > 0 && ns != namespace {
			return Sharded{}, fmt.Errorf("cache: inconsistent namespace for shard %q", name)
		}
		namespace = ns
		d.stores = append(d.stores, store)
	}
	if namespace != "" {
		d.prefix = namespace + ":"
	}
	d.slots = newMaglev(d.names)
	return Sharded{shards: d}, nil
}

func (s Sharded) WithVersion(v string) Sharded {
	s.version = version{v, true}
	return s
}

func (s Sharded) atVersion(v string) backendStore { return s.WithVersion(v) }

func (s Sharded) Local() Local { return newLocal(s, s.version) }

// ShardFor reports the destination without contacting a database.
func (s Sharded) ShardFor(key string) string { return s.shards.names[s.index(key)] }

func (s Sharded) index(key string) int { return s.shards.slots.index(s.shards.prefix, key) }

func (s Sharded) backend(i int) backendStore {
	p := s.shards.stores[i]
	if s.version.present {
		return p.atVersion(s.version.value)
	}
	return p
}

// ShardError identifies a failed database operation without including its key.
type ShardError struct {
	Name string
	Err  error
}

func (e *ShardError) Error() string { return fmt.Sprintf("cache shard %q: %v", e.Name, e.Err) }

func (e *ShardError) Unwrap() error { return e.Err }

func (s Sharded) wrap(i int, err error) error {
	if err == nil {
		return nil
	}
	return &ShardError{Name: s.shards.names[i], Err: err}
}

func (s Sharded) Get(ctx context.Context, key string) ([]byte, bool, error) {
	i := s.index(key)
	data, ok, err := s.backend(i).Get(ctx, key)
	return data, ok, s.wrap(i, err)
}

func (s Sharded) Exists(ctx context.Context, key string) (bool, error) {
	i := s.index(key)
	ok, err := s.backend(i).Exists(ctx, key)
	return ok, s.wrap(i, err)
}

func (s Sharded) Set(ctx context.Context, key string, data []byte, ttl time.Duration) error {
	i := s.index(key)
	return s.wrap(i, s.backend(i).Set(ctx, key, data, ttl))
}

func (s Sharded) SetIfAbsent(ctx context.Context, key string, data []byte, ttl time.Duration) (bool, error) {
	i := s.index(key)
	ok, err := s.backend(i).SetIfAbsent(ctx, key, data, ttl)
	return ok, s.wrap(i, err)
}

func (s Sharded) Delete(ctx context.Context, key string) (bool, error) {
	i := s.index(key)
	ok, err := s.backend(i).Delete(ctx, key)
	return ok, s.wrap(i, err)
}

func (s Sharded) ReadCounter(ctx context.Context, key string) (int64, bool, error) {
	i := s.index(key)
	n, found, err := s.backend(i).ReadCounter(ctx, key)
	return n, found, s.wrap(i, err)
}

func (s Sharded) WriteCounter(ctx context.Context, key string, n int64, ttl time.Duration) error {
	i := s.index(key)
	return s.wrap(i, s.backend(i).WriteCounter(ctx, key, n, ttl))
}

func (s Sharded) WriteCounterIfAbsent(ctx context.Context, key string, n int64, ttl time.Duration) (bool, error) {
	i := s.index(key)
	wrote, err := s.backend(i).WriteCounterIfAbsent(ctx, key, n, ttl)
	return wrote, s.wrap(i, err)
}

func (s Sharded) DeleteCounter(ctx context.Context, key string) (bool, error) {
	i := s.index(key)
	removed, err := s.backend(i).DeleteCounter(ctx, key)
	return removed, s.wrap(i, err)
}

func (s Sharded) Add(ctx context.Context, key string, amount int64, ttl time.Duration) (int64, error) {
	i := s.index(key)
	n, err := s.backend(i).Add(ctx, key, amount, ttl)
	return n, s.wrap(i, err)
}

func (s Sharded) Increment(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	return s.Add(ctx, key, 1, ttl)
}

func (s Sharded) Decrement(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	return s.Add(ctx, key, -1, ttl)
}

func (s Sharded) Fetch(ctx context.Context, key string, options FetchOptions, load func(context.Context) ([]byte, error)) ([]byte, error) {
	return fetch(ctx, s, key, options, load)
}

// FetchWith is like Fetch but lets the loader set the stored expiry and version.
func (s Sharded) FetchWith(ctx context.Context, key string, options FetchOptions, load func(context.Context, *WriteOptions) ([]byte, error)) ([]byte, error) {
	return fetchWith(ctx, s, key, options, load)
}

func (s Sharded) FetchMulti(ctx context.Context, keys []string, options FetchOptions, load func(context.Context, string) ([]byte, error)) (map[string][]byte, error) {
	return fetchMany(ctx, s, keys, nil, options, load)
}

func (s Sharded) FetchVersions(ctx context.Context, versions map[string]string, options FetchOptions, load func(context.Context, string) ([]byte, error)) (map[string][]byte, error) {
	return fetchMany(ctx, s, versionKeys(versions), versions, options, load)
}

func (s Sharded) claim(ctx context.Context, key, token string, options FetchOptions, invalid []byte) (bool, error) {
	i := s.index(key)
	claimed, err := s.backend(i).claim(ctx, key, token, options, invalid)
	return claimed, s.wrap(i, err)
}

func (s Sharded) inspect(ctx context.Context, key string, options FetchOptions) (refreshState, error) {
	i := s.index(key)
	state, err := s.backend(i).inspect(ctx, key, options)
	return state, s.wrap(i, err)
}

func (s Sharded) release(ctx context.Context, key, token string) error {
	i := s.index(key)
	return s.wrap(i, s.backend(i).release(ctx, key, token))
}

func (s Sharded) publish(ctx context.Context, key, token string, data []byte, write WriteOptions) (bool, error) {
	i := s.index(key)
	published, err := s.backend(i).publish(ctx, key, token, data, write)
	return published, s.wrap(i, err)
}
