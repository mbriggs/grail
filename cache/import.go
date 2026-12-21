package cache

import (
	"context"
	"math"
	"time"
)

// Import decodes trusted source bytes and writes them using the destination
// format, compression and encryption. A nil source selects the destination
// codec. Only physically absent keys are inserted, even during a refresh.
// A scoped destination requires a matching explicit source version.
func (v Values[T]) Import(ctx context.Context, key string, payload []byte, version *string, expiresAt time.Time, source Codec[T]) (inserted bool, err error) {
	ctx, op := begin(ctx, Write, 1)
	defer op.changed(&inserted, &err)
	_, revision := v.store.binding()
	if revision.present && (version == nil || *version != revision.value) {
		return false, nil
	}
	if version != nil {
		v = v.WithVersion(*version)
	}
	if !expiresAt.IsZero() {
		if !expiresAt.After(time.Now()) {
			return false, nil
		}
		if expiresAt.UTC().Year() > 9999 {
			return false, ErrCorrupt
		}
	}
	if len(payload) > v.MaxBytes {
		return false, ErrTooLarge
	}
	if source == nil {
		source = v.codec
	}
	value, err := source.Decode(payload)
	if err != nil {
		return false, err
	}
	data, err := v.encodeEntry(key, value)
	if err != nil {
		return false, err
	}
	return v.store.insert(ctx, key, data, insertion{deadline: &expiresAt})
}

func (p Store) sqliteInsertEntry(ctx context.Context, key string, data []byte, expires time.Time) (bool, error) {
	until := int64(math.MaxInt64)
	if !expires.IsZero() {
		until = expires.UnixMicro()
	}
	n, err := p.DB.Exec(ctx, `INSERT INTO grail_cache_entries(namespace,key,value,version,created_at,expires_at)
 SELECT ?1,?2,?3,CAST(?4 AS BLOB),?5,?6 WHERE ?6>?5
 ON CONFLICT(namespace,key) DO NOTHING`, p.Namespace, entryKey(key), data, p.revision(), sqliteNow{}, until)
	return n == 1, err
}
