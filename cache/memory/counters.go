package memory

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/mbriggs/grail/cache/internal/counter"
)

// Counters is a process-local LRU. Eviction can reset a live counter.
// Use a shared database when enforcing a limit across requests or processes.
type Counters struct{ *memoryState[int64] }

func NewCounters(maxBytes int) *Counters {
	return &Counters{newMemoryState[int64](maxBytes)}
}

func (m *Counters) ReadCounter(ctx context.Context, key string) (value int64, found bool, failure error) {
	defer counter.Report(ctx, "read")(&found, &failure)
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

func (m *Counters) DeleteCounter(ctx context.Context, key string) (removed bool, failure error) {
	defer counter.Report(ctx, "delete")(&removed, &failure)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return m.delete(key), nil
}

func (m *Counters) WriteCounter(ctx context.Context, key string, value int64, ttl time.Duration) error {
	_, _, err := m.changeCounter(ctx, key, value, ttl, counter.Replace)
	return err
}

func (m *Counters) WriteCounterIfAbsent(ctx context.Context, key string, value int64, ttl time.Duration) (bool, error) {
	_, wrote, err := m.changeCounter(ctx, key, value, ttl, counter.Initialize)
	return wrote, err
}

func (m *Counters) Increment(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	return m.Add(ctx, key, 1, ttl)
}
func (m *Counters) Decrement(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	return m.Add(ctx, key, -1, ttl)
}

func (m *Counters) Add(ctx context.Context, key string, amount int64, ttl time.Duration) (int64, error) {
	n, _, err := m.changeCounter(ctx, key, amount, ttl, counter.Adjust)
	return n, err
}

func (m *Counters) changeCounter(ctx context.Context, key string, value int64, ttl time.Duration, change counter.Change) (result int64, wrote bool, failure error) {
	defer counter.Report(ctx, change.Kind(value))(&wrote, &failure)
	if err := counter.ValidateTTL(ttl); err != nil {
		return 0, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	now := time.Now()
	if current := m.lookup(key, version{}, now); current != nil {
		switch change {
		case counter.Initialize:
			return 0, false, nil
		case counter.Replace:
			// Install a new entry below, with a fresh expiration.
		case counter.Adjust:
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
