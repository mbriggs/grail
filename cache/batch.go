package cache

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"

	"github.com/mbriggs/grail/internal/assert"
)

// FetchBatch calls load once with the distinct misses owned by this caller,
// in sorted order. The loader must return exactly those keys. A complete
// hit skips it. Writes publish independently under per-key refresh leases.
// Size the lease for the entire batch including contention and publication.
func (v Values[T]) FetchBatch(ctx context.Context, keys []string, options FetchOptions, load func(context.Context, []string) (map[string]T, error)) (result map[string]T, err error) {
	if err = options.normalize(); err != nil {
		return nil, err
	}
	if load == nil {
		return nil, errors.New("cache: missing loader")
	}
	hits := make(map[string]T, len(keys))
	var rows map[string][]byte
	if !options.Force {
		inner, op := fetchPhase(ctx, ReadMulti, FetchMulti, len(keys))
		hits, rows, err = v.lookupMany(inner, keys, nil)
		batchRead(op, &hits, &err)
		if err != nil {
			return nil, err
		}
	}
	// Acquire in a stable order so overlapping batches never wait on
	// each other in opposite order. Release on callback panic as well.
	sorted := slices.Clone(keys)
	slices.Sort(sorted)
	claims := map[string]string{}
	defer func() {
		// One deadline for all of them. What it leaves expires with its lease.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTime)
		defer cancel()
		for k, token := range claims {
			failure := cleanup.Err()
			if failure == nil {
				failure = v.store.release(cleanup, k, token)
			}
			if failure != nil {
				result = nil
				err = errors.Join(err, failure)
			}
			if cleanup.Err() != nil && failure != nil {
				return
			}
		}
	}()
	var missing []string
	unique := slices.Compact(sorted)
	for _, key := range unique {
		if _, hit := hits[key]; hit {
			continue
		}
		token := rand.Text()
		won, claimErr := v.claimBatchKey(ctx, key, token, options, rows[key], hits)
		if claimErr != nil {
			return nil, claimErr
		}
		if won {
			claims[key] = token
			missing = append(missing, key)
		}
	}
	assert.Equal(len(hits)+len(missing), len(unique), "cache: incomplete claim partition")
	if len(missing) == 0 {
		return hits, nil
	}
	loaded, err := loadBatch(ctx, missing, load)
	if err != nil {
		return nil, err
	}
	frames, err := v.encodeBatch(missing, loaded, options.SkipNil)
	if err != nil {
		return nil, err
	}
	if err = v.publishBatch(ctx, missing, loaded, frames, claims, hits, options); err != nil {
		return nil, err
	}
	assert.Equal(len(hits), len(unique), "cache: incomplete batch publication")
	return hits, nil
}

func (v Values[T]) publishBatch(ctx context.Context, missing []string, loaded map[string]T, frames map[string][]byte, claims map[string]string, hits map[string]T, options FetchOptions) error {
	_, revision := v.store.binding()
	write := WriteOptions{ttl: options.TTL, revision: revision}
	for _, key := range missing {
		hits[key] = loaded[key]
		data, ok := frames[key]
		if !ok {
			continue
		}
		inner, op := fetchPhase(ctx, Write, FetchMulti, 1)
		assert.That(claims[key] != "", "cache: missing batch publication token")
		stored, err := v.store.publish(inner, key, claims[key], data, write)
		op.changed(&stored, &err)
		if err != nil {
			return err
		}
		delete(claims, key)
	}
	return nil
}

func (v Values[T]) claimBatchKey(ctx context.Context, key, token string, options FetchOptions, invalid []byte, hits map[string]T) (bool, error) {
	won, err := v.store.claim(ctx, key, token, options, invalid)
	if err != nil || won {
		return won, err
	}
	_, won, err = waitForLease(ctx, FetchMulti, v.store, key, token, options, invalid, func(data []byte) (bool, error) {
		value, ok, decodeErr := v.decodeEntry(key, data)
		if ok {
			hits[key] = value
		}
		return ok, decodeErr
	})
	return won, err
}

func loadBatch[T any](ctx context.Context, keys []string, load func(context.Context, []string) (map[string]T, error)) (values map[string]T, err error) {
	_, op := fetchPhase(ctx, Generate, FetchMulti, len(keys))
	if op != nil {
		op.Failed = true
		defer op.finish(&err)
	}
	values, err = load(ctx, slices.Clone(keys))
	if op != nil {
		op.Failed = err != nil
	}
	return values, err
}

func (v Values[T]) encodeBatch(keys []string, values map[string]T, skipNil bool) (map[string][]byte, error) {
	mismatch := errors.New("cache: batch loader must return exactly the requested keys")
	if len(keys) != len(values) {
		return nil, mismatch
	}
	frames := make(map[string][]byte, len(keys))
	for _, key := range keys {
		value, ok := values[key]
		if !ok {
			return nil, mismatch
		}
		if skipNil && isNil(value) {
			continue
		}
		data, err := v.encodeEntry(key, value)
		if err != nil {
			return nil, err
		}
		frames[key] = data
	}
	return frames, nil
}
