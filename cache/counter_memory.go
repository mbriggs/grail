package cache

import (
	"context"
	"errors"
	"math"
	"time"
)

// MemoryCounters is a process-local LRU. Eviction can reset a live counter.
// Use a shared database when enforcing a limit across requests or processes.
type MemoryCounters struct{ *memoryState[int64] }

func NewMemoryCounters(maxBytes int) *MemoryCounters {
	return &MemoryCounters{newMemoryState[int64](maxBytes)}
}

func (m *MemoryCounters) ReadCounter(ctx context.Context, key string) (value int64, found bool, failure error) {
	ctx, op := begin(ctx, Read, 1)
	defer op.read(&found, &failure)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	item := m.lookup(key, version{}, time.Now())
	if item == nil {
		return 0, false, nil
	}
	return item.value, true, nil
}

func (m *MemoryCounters) DeleteCounter(ctx context.Context, key string) (removed bool, failure error) {
	ctx, op := begin(ctx, Delete, 1)
	defer op.changed(&removed, &failure)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return m.delete(key), nil
}

func (m *MemoryCounters) WriteCounter(ctx context.Context, key string, value int64, ttl time.Duration) error {
	_, _, err := applyCounter(ctx, m, key, value, ttl, replaceCounter)
	return err
}

func (m *MemoryCounters) WriteCounterIfAbsent(ctx context.Context, key string, value int64, ttl time.Duration) (bool, error) {
	_, wrote, err := applyCounter(ctx, m, key, value, ttl, initializeCounter)
	return wrote, err
}

func (m *MemoryCounters) Increment(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	return m.Add(ctx, key, 1, ttl)
}
func (m *MemoryCounters) Decrement(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	return m.Add(ctx, key, -1, ttl)
}

func (m *MemoryCounters) Add(ctx context.Context, key string, amount int64, ttl time.Duration) (int64, error) {
	n, _, err := applyCounter(ctx, m, key, amount, ttl, adjustCounter)
	return n, err
}

func (m *MemoryCounters) changeCounter(ctx context.Context, key string, value int64, ttl time.Duration, change counterChange) (int64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	now := time.Now()
	if current := m.lookup(key, version{}, now); current != nil {
		switch change {
		case initializeCounter:
			return 0, false, nil
		case replaceCounter:
			// Install a new entry below, with a fresh expiration.
		case adjustCounter:
			if (value > 0 && current.value > math.MaxInt64-value) || (value < 0 && current.value < math.MinInt64-value) {
				return 0, false, errors.New("cache: counter overflow")
			}
			current.value += value
			return current.value, true, nil
		}
	}
	item := &entry[int64]{key: key, value: value, size: overhead + len(key) + 8}
	if item.size > m.limit {
		return 0, false, errors.New("cache: counter exceeds memory budget")
	}
	if ttl > 0 {
		item.expires = now.Add(ttl.Truncate(time.Microsecond))
	}
	m.put(item)
	return value, true, nil
}
