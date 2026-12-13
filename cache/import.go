package cache

import (
	"context"
	"math"
	"time"
)

// ImportEntry holds source bytes before Grail framing. A nil Version is
// unversioned. Zero ExpiresAt means the source has no expiration.
type ImportEntry struct {
	Payload   []byte
	Version   *string
	ExpiresAt time.Time
}

// Import decodes trusted source bytes and writes them using the destination
// format, compression and encryption. A nil source selects the destination
// codec. Only physically absent keys are inserted, even during a refresh.
// A scoped destination requires a matching explicit source version.
func (v Values[T]) Import(ctx context.Context, key string, entry ImportEntry, source Codec[T]) (inserted bool, err error) {
	ctx, op := begin(ctx, Write, 1)
	defer op.changed(&inserted, &err)
	_, revision := v.store.binding()
	if revision.present && (entry.Version == nil || *entry.Version != revision.value) {
		return false, nil
	}
	if entry.Version != nil {
		v = v.WithVersion(*entry.Version)
	}
	if !entry.ExpiresAt.IsZero() {
		if !entry.ExpiresAt.After(time.Now()) {
			return false, nil
		}
		if entry.ExpiresAt.UTC().Year() > 9999 {
			return false, ErrCorrupt
		}
	}
	if len(entry.Payload) > v.MaxBytes {
		return false, ErrTooLarge
	}
	if source == nil {
		source = v.codec
	}
	value, err := source.Decode(entry.Payload)
	if err != nil {
		return false, err
	}
	data, err := v.encodeEntry(key, value)
	if err != nil {
		return false, err
	}
	return v.store.insertEntry(ctx, key, data, entry.ExpiresAt)
}

func (p Postgres) insertEntry(ctx context.Context, key string, data []byte, expires time.Time) (bool, error) {
	var until *time.Time
	if !expires.IsZero() {
		until = &expires
	}
	n, err := p.affected(ctx, `INSERT INTO grail_cache.entries(namespace,key,value,version,expires_at)
 SELECT $1,$2,$3,$4,coalesce($5::timestamptz,'infinity')
 WHERE $5 IS NULL OR $5>statement_timestamp()
 ON CONFLICT(namespace,key) DO NOTHING`, p.Namespace, entryKey(key), data, p.version.bytes(), until)
	return n == 1, err
}

func (p SQLite) insertEntry(ctx context.Context, key string, data []byte, expires time.Time) (bool, error) {
	until := int64(math.MaxInt64)
	if !expires.IsZero() {
		until = expires.UnixMicro()
	}
	n, err := p.affected(ctx, `INSERT INTO grail_cache_entries(namespace,key,value,version,created_at,expires_at)
 SELECT ?1,?2,?3,CAST(?4 AS BLOB),?5,?6 WHERE ?6>?5
 ON CONFLICT(namespace,key) DO NOTHING`, p.Namespace, entryKey(key), data, p.revision(), time.Now().UnixMicro(), until)
	return n == 1, err
}

func (s Sharded) insertEntry(ctx context.Context, key string, data []byte, expires time.Time) (bool, error) {
	i := s.index(key)
	ok, err := s.backend(i).insertEntry(ctx, key, data, expires)
	return ok, s.wrap(i, err)
}

func (l Local) insertEntry(ctx context.Context, key string, data []byte, expires time.Time) (bool, error) {
	// Invalidate even on conflict. A competing writer may have filled a local miss.
	defer l.state.forget(key)
	return l.backendStore.insertEntry(ctx, key, data, expires)
}
