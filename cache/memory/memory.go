// Package memory provides bounded process-local caches for strings and counters.
package memory

import (
	"container/list"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/mbriggs/grail/internal/assert"
)

// Store is a bounded, process-local LRU for immutable strings, including
// named string types such as template.HTML. Versioned views share the same storage and budget.
type Store[V ~string] struct {
	*memoryState[V]
	version version
}

type version struct {
	value   string
	present bool
}

type memoryState[V any] struct {
	earliest    time.Time
	items       map[string]*list.Element
	order       list.List
	used, limit int
	mu          sync.Mutex
}

type entry[V any] struct {
	key     string
	value   V
	expires time.Time
	version version
	size    int
}

// Allow for map, list and entry bookkeeping in addition to payload bytes.
const overhead = 240

func newMemoryState[V any](maxBytes int) *memoryState[V] {
	return &memoryState[V]{limit: maxBytes, items: make(map[string]*list.Element)}
}

func New[V ~string](maxBytes int) *Store[V] {
	return &Store[V]{memoryState: newMemoryState[V](maxBytes)}
}

// WithVersion returns a view of the same LRU scoped to a revision.
func (m *Store[V]) WithVersion(revision string) *Store[V] {
	return &Store[V]{memoryState: m.memoryState, version: version{revision, true}}
}

// The caller holds mu for all internal LRU operations, including read-modify-write.
func (m *memoryState[V]) remove(e *list.Element) {
	assert.That(e != nil, "cache: eviction without a victim")
	item := e.Value.(*entry[V])
	assert.That(m.items[item.key] == e, "cache: wrong eviction owner")
	m.used -= item.size
	assert.That(m.used >= 0, "cache: negative LRU size")
	delete(m.items, item.key)
	m.order.Remove(e)
	count := m.order.Len()
	assert.That(count == len(m.items) && (count != 0 || m.used == 0), "cache: eviction accounting mismatch")
}

func (m *memoryState[V]) lookup(key string, rev version, now time.Time) *entry[V] {
	e := m.items[key]
	if e == nil {
		return nil
	}
	item := e.Value.(*entry[V])
	if !item.expires.IsZero() && !now.Before(item.expires) {
		m.remove(e)
		return nil
	}
	if rev.present && item.version.present && rev != item.version {
		return nil
	}
	m.order.MoveToFront(e)
	return item
}

// A removal can leave the lower bound early. Recompute it only under
// pressure, when at least one deadline may have passed.
func (m *memoryState[V]) trackExpiry(at time.Time) {
	if !at.IsZero() && (m.earliest.IsZero() || at.Before(m.earliest)) {
		m.earliest = at
	}
}

func (m *memoryState[V]) removeExpired(now time.Time) {
	if m.earliest.IsZero() || now.Before(m.earliest) {
		return
	}
	m.earliest = time.Time{}
	for _, e := range m.items {
		at := e.Value.(*entry[V]).expires
		if !at.IsZero() && !now.Before(at) {
			m.remove(e)
		} else {
			m.trackExpiry(at)
		}
	}
}

func (m *memoryState[V]) put(item *entry[V]) {
	assert.That(item.size >= 0 && m.used >= 0 && m.used <= m.limit, "cache: invalid LRU accounting")
	if old := m.items[item.key]; old != nil {
		m.remove(old)
	}
	if item.size > m.limit-m.used {
		m.removeExpired(time.Now())
		target := max(0, m.limit-m.limit/4-item.size)
		for m.used > target {
			m.remove(m.order.Back())
		}
	}
	item.key = strings.Clone(item.key)
	m.trackExpiry(item.expires)
	m.items[item.key] = m.order.PushFront(item)
	m.used += item.size
	assert.That(m.used >= 0 && m.used <= m.limit, "cache: LRU capacity exceeded")
}

func (m *memoryState[V]) delete(key string) bool {
	e := m.items[key]
	if e == nil {
		return false
	}
	m.remove(e)
	return true
}

func (m *Store[V]) Get(key string) (V, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	item := m.lookup(key, m.version, time.Now())
	if item == nil {
		return "", false
	}
	return item.value, true
}

// Set replaces any previous value. A zero TTL stores until eviction.
// A negative TTL rejects the write without changing the cache.
// An oversized replacement invalidates the old value and returns false.
func (m *Store[V]) Set(key string, value V, ttl time.Duration) bool {
	if ttl < 0 {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	size := overhead + len(key) + len(value) + len(m.version.value)
	if size > m.limit {
		m.delete(key)
		return false
	}
	// Avoid retaining a larger backing string through a short substring.
	item := &entry[V]{key: key, value: V(strings.Clone(string(value))), version: m.version, size: size}
	item.version.value = strings.Clone(item.version.value)
	if ttl > 0 {
		item.expires = time.Now().Add(ttl)
	}
	m.put(item)
	return true
}

func (m *Store[V]) Delete(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.delete(key)
}

// DeleteMatched removes matching entries across all versions and returns
// the number removed. It snapshots the keys and runs match without the LRU
// lock. Inserts and replacements after the snapshot survive the sweep.
func (m *Store[V]) DeleteMatched(match func(string) bool) int {
	if match == nil {
		return 0
	}
	m.mu.Lock()
	m.removeExpired(time.Now())
	candidates := maps.Clone(m.items)
	m.mu.Unlock()

	for key := range candidates {
		if !match(key) {
			delete(candidates, key)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	removed := 0
	for key, original := range candidates {
		if m.items[key] == original {
			m.remove(original)
			removed++
		}
	}
	return removed
}

func (m *Store[V]) Clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	clear(m.items)
	m.order.Init()
	m.used = 0
	m.earliest = time.Time{}
}
