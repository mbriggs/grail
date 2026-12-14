package cache

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Short keys and digested keys have disjoint representations. The bound
// keeps arbitrary binary strings within PostgreSQL's B-tree tuple limit.
func entryKey(key string) []byte {
	if len(key) <= 1024 {
		return append([]byte{0}, key...)
	}
	hash := sha256.Sum256([]byte(key))
	return append([]byte{1}, hash[:]...)
}

func validateTTL(ttl time.Duration) error {
	if ttl < 0 || (ttl > 0 && ttl < time.Microsecond) {
		return errors.New("cache: expiry must be zero or at least a microsecond")
	}
	return nil
}

const expirySQL = "CASE WHEN $2::bigint=0 THEN 'infinity'::timestamptz ELSE statement_timestamp()+$2::bigint*interval '1 microsecond' END"

// Get returns a hit separately from the value so empty data remains cacheable.
func (p Postgres) Get(ctx context.Context, key string) (value []byte, found bool, failure error) {
	ctx, op := begin(ctx, Read, 1)
	defer op.read(&found, &failure)
	rows, err := p.DB.Query(ctx, `SELECT value FROM grail_cache.entries
 WHERE namespace=$1 AND key=$2 AND expires_at>statement_timestamp() AND value IS NOT NULL
 AND (version IS NULL OR $3::bytea IS NULL OR version=$3)`, p.Namespace, entryKey(key), p.version.bytes())
	if err != nil {
		return nil, false, err
	}
	value, err = pgx.CollectExactlyOneRow(rows, pgx.RowTo[[]byte])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	return value, err == nil, err
}

func (p Postgres) Exists(ctx context.Context, key string) (found bool, failure error) {
	ctx, op := begin(ctx, Exists, 1)
	defer op.read(&found, &failure)
	rows, err := p.DB.Query(ctx, `SELECT EXISTS(SELECT FROM grail_cache.entries
 WHERE namespace=$1 AND key=$2 AND expires_at>statement_timestamp() AND value IS NOT NULL
 AND (version IS NULL OR $3::bytea IS NULL OR version=$3))`, p.Namespace, entryKey(key), p.version.bytes())
	if err != nil {
		return false, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowTo[bool])
}

// Set stores bytes with a relative TTL. Zero means no time-based expiration.
// A nil slice is stored as an empty value.
func (p Postgres) Set(ctx context.Context, key string, value []byte, ttl time.Duration) (failure error) {
	ctx, op := begin(ctx, Write, 1)
	defer op.finish(&failure)
	return p.SetMulti(ctx, map[string][]byte{key: value}, ttl)
}

// SetIfAbsent atomically replaces a missing or expired entry.
func (p Postgres) SetIfAbsent(ctx context.Context, key string, value []byte, ttl time.Duration) (found bool, failure error) {
	ctx, op := begin(ctx, Write, 1)
	defer op.changed(&found, &failure)
	n, err := write(ctx, p, map[string][]byte{key: value}, ttl, true)
	return n == 1, err
}

func (p Postgres) SetMulti(ctx context.Context, values map[string][]byte, ttl time.Duration) (failure error) {
	ctx, op := begin(ctx, WriteMulti, len(values))
	defer op.finish(&failure)
	_, err := write(ctx, p, values, ttl, false)
	return err
}

func write[V []byte | VersionedValue](ctx context.Context, p Postgres, values map[string]V, ttl time.Duration, unlessExists bool) (int64, error) {
	if err := validateTTL(ttl); err != nil {
		return 0, err
	}
	if len(values) == 0 {
		return 0, nil
	}
	keys := make([][]byte, 0, len(values))
	data := make([][]byte, 0, len(values))
	revisions := make([][]byte, 0, len(values))
	shared := p.version.bytes()
	for key, item := range values {
		var value []byte
		switch v := any(item).(type) {
		case []byte:
			value = v
			revisions = append(revisions, shared)
		case VersionedValue:
			value = v.Value
			revisions = append(revisions, []byte(v.Version))
		}
		keys = append(keys, entryKey(key))
		if value == nil {
			value = []byte{}
		}
		data = append(data, value)
	}
	// Acquire conflicting keys in a consistent order for overlapping batches.
	return p.affected(ctx, `INSERT INTO grail_cache.entries AS e(namespace,key,value,version,expires_at)
 SELECT $1,k,v,revision,`+expirySQL+` FROM unnest($3::bytea[],$4::bytea[],$6::bytea[]) input(k,v,revision) ORDER BY k
 ON CONFLICT(namespace,key) DO UPDATE SET value=excluded.value,version=excluded.version,
 expires_at=CASE WHEN $5::boolean AND $2::bigint<>0 THEN clock_timestamp()+$2::bigint*interval '1 microsecond'
                 ELSE excluded.expires_at END,
 refresh_token=NULL,refresh_until=NULL
 WHERE NOT $5::boolean OR e.expires_at<=clock_timestamp()`, p.Namespace, ttl.Microseconds(), keys, data, unlessExists, revisions)
}

func (p Postgres) affected(ctx context.Context, sql string, args ...any) (int64, error) {
	rows, err := p.DB.Query(ctx, sql, args...)
	if err != nil {
		return 0, err
	}
	rows.Close()
	return rows.CommandTag().RowsAffected(), rows.Err()
}

// GetMulti returns only hits under the original keys.
func (p Postgres) GetMulti(ctx context.Context, keys ...string) (map[string][]byte, error) {
	return p.read(ctx, keys, nil)
}

func (p Postgres) read(ctx context.Context, keys []string, versions map[string]string) (entries map[string][]byte, failure error) {
	ctx, op := begin(ctx, ReadMulti, len(keys))
	defer batchRead(op, &entries, &failure)
	hits := make(map[string][]byte)
	if len(keys) == 0 {
		return hits, nil
	}
	revisions := make([][]byte, len(keys))
	shared := p.version.bytes()
	encoded := make([][]byte, len(keys))
	for i, key := range keys {
		encoded[i] = entryKey(key)
		if versions == nil {
			revisions[i] = shared
		} else {
			revisions[i] = []byte(versions[key])
		}
	}
	rows, err := p.DB.Query(ctx, `SELECT i.n,e.value FROM unnest($2::bytea[],$3::bytea[]) WITH ORDINALITY i(k,revision,n)
 JOIN grail_cache.entries e ON e.namespace=$1 AND e.key=i.k
 WHERE e.expires_at>statement_timestamp() AND e.value IS NOT NULL AND (e.version IS NULL OR i.revision IS NULL OR e.version=i.revision)`, p.Namespace, encoded, revisions)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var index int
		var value []byte
		if err := rows.Scan(&index, &value); err != nil {
			return nil, err
		}
		hits[keys[index-1]] = value
	}
	return hits, rows.Err()
}

func (p Postgres) Delete(ctx context.Context, key string) (found bool, failure error) {
	ctx, op := begin(ctx, Delete, 1)
	defer op.changed(&found, &failure)
	n, err := p.DeleteMulti(ctx, key)
	return n == 1, err
}

func (p Postgres) DeleteMulti(ctx context.Context, keys ...string) (affected int64, failure error) {
	ctx, op := begin(ctx, DeleteMulti, len(keys))
	defer op.removed(&affected, &failure)
	if len(keys) == 0 {
		return 0, nil
	}
	encoded := make([][]byte, len(keys))
	for i, key := range keys {
		encoded[i] = entryKey(key)
	}
	return p.affected(ctx, "DELETE FROM grail_cache.entries WHERE namespace=$1 AND key=ANY($2::bytea[])", p.Namespace, encoded)
}

// Clear removes values and outstanding refreshes in this namespace.
// Rate-limit counters have an independent lifecycle.
func (p Postgres) Clear(ctx context.Context) (affected int64, failure error) {
	ctx, op := begin(ctx, Clear, 0)
	defer op.removed(&affected, &failure)
	return p.affected(ctx, "DELETE FROM grail_cache.entries WHERE namespace=$1", p.Namespace)
}
