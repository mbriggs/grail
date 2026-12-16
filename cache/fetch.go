package cache

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"time"
)

// FetchOptions controls the stored lifetime and concurrent regeneration.
// StaleFor allows other Fetch callers to read a recently expired value
// while a loader runs. A zero Lease gives the loader one minute.
type FetchOptions struct {
	TTL      time.Duration
	StaleFor time.Duration
	Lease    time.Duration
	Force    bool // Always run the loader, even on a hit.
	SkipNil  bool // Return a nil loader result without caching it.
}

// Fetch coordinates misses across processes. Use a pool or an autocommit
// connection. Loaders may run again after the lease expires. A loader whose
// claim was replaced returns its result without overwriting the newer entry.
func (p Postgres) Fetch(ctx context.Context, key string, options FetchOptions, load func(context.Context) ([]byte, error)) ([]byte, error) {
	return fetch(ctx, p, key, options, load)
}

// FetchWith is like Fetch but lets the loader set the stored expiry and version.
func (p Postgres) FetchWith(ctx context.Context, key string, options FetchOptions, load func(context.Context, *WriteOptions) ([]byte, error)) ([]byte, error) {
	return fetchWith(ctx, p, key, options, load)
}

func fetch(ctx context.Context, p refreshStore, key string, options FetchOptions, load func(context.Context) ([]byte, error)) ([]byte, error) {
	return fetchWith(ctx, p, key, options, fixed(load))
}

func fetchWith(ctx context.Context, p refreshStore, key string, options FetchOptions, load loader[[]byte]) ([]byte, error) {
	if err := options.normalize(); err != nil {
		return nil, err
	}
	if load == nil {
		return nil, errors.New("cache: missing loader")
	}
	if !options.Force {
		inner, op := fetchPhase(ctx, Read, Fetch, 1)
		value, hit, err := p.Get(inner, key)
		op.fetched(hit, err)
		if hit || err != nil {
			return value, err
		}
	}
	return refreshChecked(ctx, Fetch, p, key, options, load, nil, nil)
}

func (options *FetchOptions) normalize() error {
	if options.Lease == 0 {
		options.Lease = time.Minute
	}
	for _, d := range []time.Duration{options.TTL, options.StaleFor, options.Lease} {
		if err := validateTTL(d); err != nil {
			return err
		}
	}
	return nil
}

type refreshState struct {
	Value      *[]byte
	Refreshing bool
	Expired    bool
}

// Transactions and SQL stay in the store. No database handle is held by the loader.
type refreshStore interface {
	binding() (string, version)
	Get(context.Context, string) ([]byte, bool, error)
	claim(context.Context, string, string, FetchOptions, []byte) (bool, error)
	inspect(context.Context, string, FetchOptions) (refreshState, error)
	release(context.Context, string, string) error
	publish(context.Context, string, string, []byte, WriteOptions) (bool, error)
}

// A typed reader may reject a live value. Claim that exact payload only,
// and validate values supplied by other workers before returning them.
func refreshChecked(ctx context.Context, during EventKind, p refreshStore, key string, options FetchOptions, load loader[[]byte], invalid []byte, accept func([]byte) (bool, error)) ([]byte, error) {
	token := rand.Text()
	claimed, err := p.claim(ctx, key, token, options, invalid)
	if err != nil {
		return nil, err
	}
	if !claimed {
		data, won, err := waitForLease(ctx, during, p, key, token, options, invalid, accept)
		if err != nil || !won {
			return data, err
		}
	}
	return fill(ctx, during, p, key, token, options, load)
}

// A competing writer can publish between the initial read and claim.
// Report the entire wait once, including immediate handoffs, before loading.
func waitForLease(ctx context.Context, during EventKind, p refreshStore, key, token string, options FetchOptions, invalid []byte, accept func([]byte) (bool, error)) (value []byte, claimed bool, err error) {
	_, op := fetchPhase(ctx, LeaseWait, during, 1)
	defer op.finish(&err)
	delay := 5 * time.Millisecond
	for {
		// Avoid taking a row lock or generating WAL on every poll.
		if op != nil {
			op.Polls++
		}
		entry, err := p.inspect(ctx, key, options)
		if err != nil {
			return nil, false, err
		}
		if !options.Force && entry.Value != nil {
			data := *entry.Value
			ok := accept == nil
			if !ok && (invalid == nil || !bytes.Equal(data, invalid)) {
				ok, err = accept(data)
				if err != nil {
					return nil, false, err
				}
				invalid = data
			}
			if ok {
				if op != nil {
					op.Hits = 1
					op.Stale = entry.Expired
				}
				return data, false, nil
			}
		}
		if !entry.Refreshing {
			claimed, err = p.claim(ctx, key, token, options, invalid)
			if claimed || err != nil {
				return nil, claimed, err
			}
			// A new owner won between inspection and claim. Back off
			// just as if we had observed its lease during inspection.
		}
		select {
		case <-ctx.Done():
			return nil, false, ctx.Err()
		case <-time.After(delay):
			delay = min(2*delay, 100*time.Millisecond)
		}
	}
}

// A failed renewal or loader still owns the committed claim unless
// another writer replaced its token. Release even on cancellation.
func releaseLease(ctx context.Context, p refreshStore, key, token string, cause error) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	return errors.Join(cause, p.release(cleanup, key, token))
}

func fill(ctx context.Context, during EventKind, p refreshStore, key string, token string, options FetchOptions, load loader[[]byte]) (value []byte, err error) {
	published := false
	defer func() {
		if !published {
			err = releaseLease(ctx, p, key, token, err)
		}
	}()
	_, revision := p.binding()
	write := WriteOptions{ttl: options.TTL, revision: revision}
	value, err = generate(ctx, during, func(ctx context.Context) ([]byte, error) { return load(ctx, &write) })
	if err != nil {
		return nil, err
	}
	if value == nil && options.SkipNil {
		return nil, nil
	}
	if value == nil {
		value = []byte{}
	}
	// Even a zeroed options value cannot remove a store's version scope.
	if !write.revision.present {
		write.revision = revision
	}
	if err := write.validate(); err != nil {
		return nil, err
	}
	inner, op := fetchPhase(ctx, Write, during, 1)
	stored, err := p.publish(inner, key, token, value, write)
	op.changed(&stored, &err)
	published = err == nil
	return value, err
}

// FetchMulti reads hits in one statement and refreshes each distinct miss in
// input order. Each successful refresh publishes independently under its lease.
func (p Postgres) FetchMulti(ctx context.Context, keys []string, options FetchOptions, load func(context.Context, string) ([]byte, error)) (map[string][]byte, error) {
	return fetchMany(ctx, p, keys, nil, options, load)
}

// FetchVersions uses a separate requested revision for each key.
func (p Postgres) FetchVersions(ctx context.Context, versions map[string]string, options FetchOptions, load func(context.Context, string) ([]byte, error)) (map[string][]byte, error) {
	keys := versionKeys(versions)
	return fetchMany(ctx, p, keys, versions, options, load)
}

func (p SQLite) Fetch(ctx context.Context, key string, options FetchOptions, load func(context.Context) ([]byte, error)) ([]byte, error) {
	return fetch(ctx, p, key, options, load)
}

// FetchWith is like Fetch but lets the loader set the stored expiry and version.
func (p SQLite) FetchWith(ctx context.Context, key string, options FetchOptions, load func(context.Context, *WriteOptions) ([]byte, error)) ([]byte, error) {
	return fetchWith(ctx, p, key, options, load)
}

// FetchMulti reads hits in one batch and refreshes each distinct miss in
// input order. Each successful refresh publishes independently under its lease.
func (p SQLite) FetchMulti(ctx context.Context, keys []string, options FetchOptions, load func(context.Context, string) ([]byte, error)) (map[string][]byte, error) {
	return fetchMany(ctx, p, keys, nil, options, load)
}

// FetchVersions uses a separate requested revision for each key.
func (p SQLite) FetchVersions(ctx context.Context, versions map[string]string, options FetchOptions, load func(context.Context, string) ([]byte, error)) (map[string][]byte, error) {
	keys := versionKeys(versions)
	return fetchMany(ctx, p, keys, versions, options, load)
}

func fetchMany[S interface {
	refreshStore
	WithVersion(string) S
	read(context.Context, []string, map[string]string) (map[string][]byte, error)
}](ctx context.Context, p S, keys []string, versions map[string]string, options FetchOptions, load func(context.Context, string) ([]byte, error)) (map[string][]byte, error) {
	if err := options.normalize(); err != nil {
		return nil, err
	}
	if load == nil {
		return nil, errors.New("cache: missing loader")
	}
	hits := make(map[string][]byte)
	if !options.Force {
		var err error
		inner, op := fetchPhase(ctx, ReadMulti, FetchMulti, len(keys))
		hits, err = p.read(inner, keys, versions)
		batchRead(op, &hits, &err)
		if err != nil {
			return nil, err
		}
	}
	for _, key := range keys {
		if _, ok := hits[key]; ok {
			continue
		}
		store := p
		if versions != nil {
			store = p.WithVersion(versions[key])
		}
		value, err := refreshChecked(ctx, FetchMulti, store, key, options, func(ctx context.Context, _ *WriteOptions) ([]byte, error) { return load(ctx, key) }, nil, nil)
		if err != nil {
			return nil, err
		}
		hits[key] = value
	}
	return hits, nil
}
