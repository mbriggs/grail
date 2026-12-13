package cache

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"
)

// Shards have independent transactions. Visit the affected shards in name
// order, attempting each even if another failed. Stop on cancellation.
func (s Sharded) visit(ctx context.Context, indices []int, fn func(int, backendStore) error) error {
	var failures []error
	for _, i := range indices {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(failures, err)...)
		}
		if err := fn(i, s.backend(i)); err != nil {
			failures = append(failures, s.wrap(i, err))
		}
	}
	return errors.Join(failures...)
}

func (s Sharded) grouped(ctx context.Context, keys []string, fn func(backendStore, []string) error) error {
	groups := make(map[int][]string)
	for _, key := range keys {
		i := s.index(key)
		groups[i] = append(groups[i], key)
	}
	return s.visit(ctx, slices.Sorted(maps.Keys(groups)), func(i int, p backendStore) error {
		return fn(p, groups[i])
	})
}

func (s Sharded) GetMulti(ctx context.Context, keys ...string) (map[string][]byte, error) {
	return s.read(ctx, keys, nil)
}

func (s Sharded) GetVersions(ctx context.Context, versions map[string]string) (map[string][]byte, error) {
	return s.read(ctx, versionKeys(versions), versions)
}

func (s Sharded) read(ctx context.Context, keys []string, versions map[string]string) (entries map[string][]byte, failure error) {
	ctx, op := begin(ctx, ReadMulti, len(keys))
	defer batchRead(op, &entries, &failure)
	hits := make(map[string][]byte)
	err := s.grouped(ctx, keys, func(p backendStore, batch []string) error {
		rows, err := p.read(ctx, batch, versions)
		maps.Copy(hits, rows)
		return err
	})
	if err != nil {
		return nil, err
	}
	return hits, nil
}

func (s Sharded) readLocal(ctx context.Context, keys []string) (map[string]localEntry, error) {
	hits := make(map[string]localEntry)
	err := s.grouped(ctx, keys, func(p backendStore, batch []string) error {
		rows, err := p.readLocal(ctx, batch)
		maps.Copy(hits, rows)
		return err
	})
	if err != nil {
		return nil, err
	}
	return hits, nil
}

func (s Sharded) SetMulti(ctx context.Context, values map[string][]byte, ttl time.Duration) (failure error) {
	ctx, op := begin(ctx, WriteMulti, len(values))
	defer op.finish(&failure)
	return writeShards(ctx, s, values, ttl, backendStore.SetMulti)
}

func (s Sharded) SetVersions(ctx context.Context, values map[string]VersionedValue, ttl time.Duration) (failure error) {
	ctx, op := begin(ctx, WriteMulti, len(values))
	defer op.finish(&failure)
	return writeShards(ctx, s, values, ttl, backendStore.SetVersions)
}

func writeShards[V any](ctx context.Context, s Sharded, values map[string]V, ttl time.Duration, write func(backendStore, context.Context, map[string]V, time.Duration) error) error {
	if err := validateTTL(ttl); err != nil {
		return err
	}
	groups := make(map[int]map[string]V)
	for key, value := range values {
		i := s.index(key)
		if groups[i] == nil {
			groups[i] = make(map[string]V)
		}
		groups[i][key] = value
	}
	return s.visit(ctx, slices.Sorted(maps.Keys(groups)), func(i int, p backendStore) error {
		return write(p, ctx, groups[i], ttl)
	})
}

func (s Sharded) DeleteMulti(ctx context.Context, keys ...string) (affected int64, failure error) {
	ctx, op := begin(ctx, DeleteMulti, len(keys))
	defer op.removed(&affected, &failure)
	var total int64
	err := s.grouped(ctx, keys, func(p backendStore, batch []string) error {
		n, err := p.DeleteMulti(ctx, batch...)
		total += n
		return err
	})
	return total, err
}

func (s Sharded) indices() []int {
	indices := make([]int, len(s.shards.stores))
	for i := range indices {
		indices[i] = i
	}
	return indices
}

func (s Sharded) all(ctx context.Context, fn func(backendStore) (int64, error)) (int64, error) {
	var total int64
	err := s.visit(ctx, s.indices(), func(_ int, p backendStore) error {
		n, err := fn(p)
		total += n
		return err
	})
	return total, err
}

func (s Sharded) Clear(ctx context.Context) (affected int64, failure error) {
	ctx, op := begin(ctx, Clear, 0)
	defer op.removed(&affected, &failure)
	return s.all(ctx, func(p backendStore) (int64, error) { return p.Clear(ctx) })
}

// Prune applies limits and the batch bound independently on each shard.
func (s Sharded) Prune(ctx context.Context, limits Limits, batch int) (affected int64, failure error) {
	ctx, op := begin(ctx, Prune, 0)
	defer op.removed(&affected, &failure)
	return s.all(ctx, func(p backendStore) (int64, error) { return p.Prune(ctx, limits, batch) })
}

func (s Sharded) Maintain(ctx context.Context, limits Limits, batch int, interval time.Duration) error {
	return maintain(ctx, limits, batch, interval, s.Prune)
}
