package cache

import (
	"context"
	"sync"
	"time"

	"github.com/mbriggs/grail/cache/internal/counter"
)

// Local keeps one request's reads and writes in memory. Make a new view for
// each request and pass it explicitly. Copies share entries, including misses.
// Only writes made through this view update its entries.
type Local struct {
	backend backendStore
	state   *localState
	version version
}

func (l Local) Stats(ctx context.Context) (Stats, error) { return l.backend.Stats(ctx) }
func (l Local) binding() (string, version)               { return l.backend.binding() }
func (l Local) release(ctx context.Context, key, token string) error {
	return l.backend.release(ctx, key, token)
}

type backendStore interface {
	valueStore
	Exists(context.Context, string) (bool, error)
	atVersion(string) backendStore
	readLocal(context.Context, []string) (map[string]localEntry, error)
	Prune(context.Context, Limits, int) (int64, error)
}

type localState struct {
	entries    map[string]localEntry
	generation uint64
	mu         sync.Mutex
}

type localEntry struct {
	expires time.Time
	data    string
	version version
	missing bool
}

func newLocal(store backendStore, v version) Local {
	return Local{store, &localState{entries: make(map[string]localEntry)}, v}
}

func (p Store) Local() Local                    { return newLocal(p, p.version) }
func (p Store) atVersion(v string) backendStore { return p.WithVersion(v) }

func (l Local) WithVersion(v string) Local {
	l.version = version{v, true}
	l.backend = l.backend.atVersion(v)
	return l
}

func (l Local) Get(ctx context.Context, key string) (value []byte, found bool, failure error) {
	ctx, op := begin(ctx, Read, 1)
	defer op.read(&found, &failure)
	hits, err := l.lookup(ctx, []string{key}, nil, true)
	data, ok := hits[key]
	return data, ok, err
}

func (l Local) Exists(ctx context.Context, key string) (found bool, failure error) {
	ctx, op := begin(ctx, Exists, 1)
	defer op.read(&found, &failure)
	_, ok, err := l.Get(ctx, key)
	return ok, err
}

func (l Local) GetMulti(ctx context.Context, keys ...string) (map[string][]byte, error) {
	return l.read(ctx, keys, nil)
}

func (l Local) GetVersions(ctx context.Context, versions map[string]string) (map[string][]byte, error) {
	return l.read(ctx, versionKeys(versions), versions)
}

func (l Local) read(ctx context.Context, keys []string, versions map[string]string) (entries map[string][]byte, failure error) {
	ctx, op := begin(ctx, ReadMulti, len(keys))
	defer batchRead(op, &entries, &failure)
	return l.lookup(ctx, keys, versions, false)
}

func (l Local) lookup(ctx context.Context, keys []string, versions map[string]string, single bool) (map[string][]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	hits := make(map[string][]byte)
	requested := func(k string) version {
		if versions != nil {
			return version{versions[k], true}
		}
		return l.version
	}
	s := l.state
	pending, epoch := s.localHits(keys, requested, single, hits)
	observeLocalHits(ctx, hits, pending)
	if len(pending) == 0 {
		return hits, nil
	}
	rows, err := l.backend.readLocal(ctx, pending)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for _, k := range pending {
		e, ok := rows[k]
		if !ok {
			e.missing = true
		}
		if s.generation == epoch {
			if !ok && !single {
				delete(s.entries, k)
			} else {
				s.entries[k] = e
			}
		}
		if ok && e.matches(requested(k), now) {
			hits[k] = []byte(e.data)
		}
	}
	return hits, nil
}

func (e localEntry) matches(v version, now time.Time) bool {
	return (!v.present || !e.version.present || v == e.version) && (e.expires.IsZero() || now.Before(e.expires))
}

// Avoid holding a lock over database calls or loaders. If writes overlap,
// discard uncertain entries and let the next read resolve database order.
func (s *localState) snapshot() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generation
}

func (s *localState) finish(epoch uint64, updates map[string]localEntry, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, e := range updates {
		if ok && s.generation == epoch {
			s.entries[k] = e
		} else {
			delete(s.entries, k)
		}
	}
	s.generation++
}

func (l Local) remember(key string, data []byte, ttl time.Duration) map[string]localEntry {
	return map[string]localEntry{key: localValue(data, l.version, ttl)}
}

func localValue(data []byte, v version, ttl time.Duration) localEntry {
	e := localEntry{data: string(data), version: v}
	if ttl > 0 {
		e.expires = time.Now().Add(ttl.Truncate(time.Microsecond))
	}
	return e
}

func (l Local) Set(ctx context.Context, key string, data []byte, ttl time.Duration) error {
	epoch := l.state.snapshot()
	updates := l.remember(key, data, ttl)
	err := l.backend.Set(ctx, key, data, ttl)
	l.state.finish(epoch, updates, err == nil)
	return err
}

func (l Local) SetIfAbsent(ctx context.Context, key string, data []byte, ttl time.Duration) (bool, error) {
	return l.insert(ctx, key, data, insertion{ttl: ttl})
}

func (l Local) insert(ctx context.Context, key string, data []byte, opts insertion) (bool, error) {
	if opts.deadline != nil {
		// Invalidate even on conflict. A competing writer may have filled a local miss.
		defer l.state.forget(key)
		return l.backend.insert(ctx, key, data, opts)
	}
	epoch := l.state.snapshot()
	updates := l.remember(key, data, opts.ttl)
	ok, err := l.backend.insert(ctx, key, data, opts)
	l.state.finish(epoch, updates, ok && err == nil)
	return ok, err
}

func (l Local) SetMulti(ctx context.Context, values map[string][]byte, ttl time.Duration) error {
	epoch := l.state.snapshot()
	updates := make(map[string]localEntry, len(values))
	for k, data := range values {
		updates[k] = localValue(data, l.version, ttl)
	}
	err := l.backend.SetMulti(ctx, values, ttl)
	l.state.finish(epoch, updates, err == nil)
	return err
}

func (l Local) SetVersions(ctx context.Context, values map[string]Versioned[[]byte], ttl time.Duration) error {
	epoch := l.state.snapshot()
	updates := make(map[string]localEntry, len(values))
	for k, v := range values {
		updates[k] = localValue(v.Value, version{v.Version, true}, ttl)
	}
	err := l.backend.SetVersions(ctx, values, ttl)
	l.state.finish(epoch, updates, err == nil)
	return err
}

func (l Local) Delete(ctx context.Context, key string) (found bool, failure error) {
	ctx, op := begin(ctx, Delete, 1)
	defer op.changed(&found, &failure)
	n, err := l.DeleteMulti(ctx, key)
	return n == 1, err
}

func (l Local) DeleteMulti(ctx context.Context, keys ...string) (int64, error) {
	defer l.state.forget(keys...)
	return l.backend.DeleteMulti(ctx, keys...)
}

func (s *localState) forget(keys ...string) {
	s.mu.Lock()
	for _, key := range keys {
		delete(s.entries, key)
	}
	s.generation++
	s.mu.Unlock()
}

// Reset discards only this request's entries.
func (l Local) Reset() {
	s := l.state
	s.mu.Lock()
	clear(s.entries)
	s.generation++
	s.mu.Unlock()
}

func (l Local) Clear(ctx context.Context) (int64, error) {
	defer l.Reset()
	return l.backend.Clear(ctx)
}

func (l Local) Prune(ctx context.Context, limits Limits, batch int) (int64, error) {
	defer l.Reset()
	return l.backend.Prune(ctx, limits, batch)
}

func (l Local) Fetch(ctx context.Context, key string, options FetchOptions, load func(context.Context) ([]byte, error)) ([]byte, error) {
	return fetch(ctx, l, key, options, load)
}

// FetchWith is like Fetch but lets the loader set the stored expiry and version.
func (l Local) FetchWith(ctx context.Context, key string, options FetchOptions, load func(context.Context, *WriteOptions) ([]byte, error)) ([]byte, error) {
	return fetchWith(ctx, l, key, options, load)
}

func (l Local) FetchMulti(ctx context.Context, keys []string, options FetchOptions, load func(context.Context, string) ([]byte, error)) (map[string][]byte, error) {
	return fetchMany(ctx, l, keys, nil, options, load)
}

func (l Local) FetchVersions(ctx context.Context, versions map[string]string, options FetchOptions, load func(context.Context, string) ([]byte, error)) (map[string][]byte, error) {
	return fetchMany(ctx, l, versionKeys(versions), versions, options, load)
}

func (l Local) publish(ctx context.Context, key, token string, value []byte, write WriteOptions) (bool, error) {
	epoch := l.state.snapshot()
	entry := localValue(value, write.revision, write.ttl)
	if write.at != nil {
		entry.expires = *write.at
	}
	updates := map[string]localEntry{key: entry}
	ok, err := l.backend.publish(ctx, key, token, value, write)
	l.state.finish(epoch, updates, ok && err == nil)
	return ok, err
}

// A claim bypasses the request view. Invalidate earlier reads, including
// ones still in flight, before competing for the lease.
func (l Local) claim(ctx context.Context, key, token string, options FetchOptions, invalid []byte) (bool, error) {
	l.state.forget(key)
	return l.backend.claim(ctx, key, token, options, invalid)
}

func (l Local) inspect(ctx context.Context, key string, options FetchOptions) (refreshState, error) {
	entry, err := l.backend.inspect(ctx, key, options)
	if entry.Value != nil && !options.Force {
		// Another read may have remembered a miss during the wait.
		// Let Get read the winner's real deadline and version.
		l.state.forget(key)
	}
	return entry, err
}

func (s *localState) localHits(keys []string, requested func(string) version, single bool, hits map[string][]byte) ([]string, uint64) {
	var pending []string
	s.mu.Lock()
	epoch := s.generation
	now := time.Now()
	for _, k := range keys {
		e, ok := s.entries[k]
		switch {
		case ok && e.missing && single:
			continue
		case !ok || e.missing || !e.matches(requested(k), now):
			pending = append(pending, k)
		default:
			hits[k] = []byte(e.data)
		}
	}
	s.mu.Unlock()
	return pending, epoch

}

func observeLocalHits(ctx context.Context, hits map[string][]byte, pending []string) {
	if op, _ := ctx.Value(counter.Key{}).(*operation); op != nil {
		op.LocalHits = len(hits)
		if len(hits) > 0 && len(pending) > 0 {
			op.localKeys = make([]string, 0, len(hits))
			for k := range hits {
				op.localKeys = append(op.localKeys, k)
			}
		}
	}

}
