package cache

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"time"

	"github.com/mbriggs/grail/cache/internal/counter"
	"github.com/mbriggs/grail/record"
)

// Increment starts a fixed window on the first hit. The upsert serializes
// competing increments without extending an existing window. Collect a small
// batch of unrelated expired keys while here, skipping any being updated.
func (p Store) Increment(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	return p.Add(ctx, key, 1, ttl)
}

// Decrement subtracts one without extending an existing window.
func (p Store) Decrement(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	return p.Add(ctx, key, -1, ttl)
}

// Add adjusts a counter by a signed amount. A missing counter starts at zero.
func (p Store) Add(ctx context.Context, key string, amount int64, ttl time.Duration) (int64, error) {
	n, _, err := p.changeCounter(ctx, key, amount, ttl, counter.Adjust)
	return n, err
}

func (p Store) counterKey(key string) []byte {
	digest := sha256.Sum256([]byte(key))
	counterKey := digest[:]
	if p.Namespace != "" {
		ns := sha256.Sum256([]byte(p.Namespace))
		counterKey = append(ns[:], digest[:]...)
	}
	return counterKey
}

// VALUES runs before any unique-key wait. On conflict, sample the clock
// once under the row lock so the count and deadline use the same window.
const postgresCounterInsert = `WITH expired AS (
 SELECT key FROM grail_cache.counters
 WHERE expires_at <= statement_timestamp() AND key <> $1
 ORDER BY expires_at LIMIT 8 FOR UPDATE SKIP LOCKED
), pruned AS (
 DELETE FROM grail_cache.counters WHERE key IN (SELECT key FROM expired)
)
INSERT INTO grail_cache.counters AS c (key, value, expires_at)
VALUES ($1,$3,` + expirySQL + `)
ON CONFLICT (key) DO UPDATE SET (value,expires_at) = (
 SELECT CASE WHEN $4 AND c.expires_at > stamp THEN c.value + excluded.value ELSE excluded.value END,
        CASE WHEN $4 AND c.expires_at > stamp THEN c.expires_at
             WHEN $2::bigint=0 THEN 'infinity'::timestamptz
             ELSE stamp + $2::bigint * interval '1 microsecond' END
 FROM (SELECT clock_timestamp() AS stamp) AS locked
)`

// ReadCounter returns a live value and whether it exists. A miss creates no window.
func (p Store) ReadCounter(ctx context.Context, key string) (value int64, found bool, failure error) {
	if p.isSQLite() {
		return p.sqliteReadCounter(ctx, key)
	}
	ctx, op := begin(ctx, Read, 1)
	defer op.read(&found, &failure)
	err := record.ScanRow(ctx, p.DB, "SELECT value FROM grail_cache.counters WHERE key=$1 AND expires_at>statement_timestamp()", []any{p.counterKey(key)}, &value)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return value, err == nil, err
}

// WriteCounter replaces the value and window. A zero TTL means no expiration.
func (p Store) WriteCounter(ctx context.Context, key string, value int64, ttl time.Duration) error {
	_, _, err := p.changeCounter(ctx, key, value, ttl, counter.Replace)
	return err
}

// WriteCounterIfAbsent initializes a missing or expired counter atomically.
func (p Store) WriteCounterIfAbsent(ctx context.Context, key string, value int64, ttl time.Duration) (bool, error) {
	_, wrote, err := p.changeCounter(ctx, key, value, ttl, counter.Initialize)
	return wrote, err
}

func (p Store) changeCounter(ctx context.Context, key string, value int64, ttl time.Duration, change counter.Change) (result int64, wrote bool, failure error) {
	ctx, op := begin(ctx, EventKind(change.Kind(value)), 1)
	defer op.changed(&wrote, &failure)
	if err := validateTTL(ttl); err != nil {
		return 0, false, err
	}
	if p.isSQLite() {
		return p.sqliteChangeCounter(ctx, key, value, ttl, change)
	}
	query := postgresCounterInsert
	if change == counter.Initialize {
		query += " WHERE c.expires_at<=clock_timestamp()"
	}
	var n int64
	err := record.ScanRow(ctx, p.DB, query+" RETURNING value", []any{p.counterKey(key), ttl.Microseconds(), value, change == counter.Adjust}, &n)
	if change == counter.Initialize && errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return n, err == nil, err
}

// DeleteCounter removes the counter without touching cached content.
func (p Store) DeleteCounter(ctx context.Context, key string) (removed bool, failure error) {
	if p.isSQLite() {
		return p.sqliteDeleteCounter(ctx, key)
	}
	ctx, op := begin(ctx, Delete, 1)
	defer op.changed(&removed, &failure)
	n, err := p.DB.Exec(ctx, "DELETE FROM grail_cache.counters WHERE key=$1", p.counterKey(key))
	return n == 1, err
}

const expirySQL = "CASE WHEN $2::bigint=0 THEN 'infinity'::timestamptz ELSE statement_timestamp()+$2::bigint*interval '1 microsecond' END"

// Get returns a hit separately from the value so empty data remains cacheable.
func (p Store) Get(ctx context.Context, key string) (value []byte, found bool, failure error) {
	if p.isSQLite() {
		return p.sqliteGet(ctx, key)
	}
	ctx, op := begin(ctx, Read, 1)
	defer op.read(&found, &failure)
	err := record.ScanRow(ctx, p.DB, `SELECT value FROM grail_cache.entries
 WHERE namespace=$1 AND key=$2 AND expires_at>statement_timestamp() AND value IS NOT NULL
 AND (version IS NULL OR $3::bytea IS NULL OR version=$3)`, []any{p.Namespace, entryKey(key), p.version.bytes()}, &value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	return value, err == nil, err
}

func (p Store) Exists(ctx context.Context, key string) (found bool, failure error) {
	if p.isSQLite() {
		return p.sqliteExists(ctx, key)
	}
	ctx, op := begin(ctx, Exists, 1)
	defer op.read(&found, &failure)
	err := record.ScanRow(ctx, p.DB, `SELECT EXISTS(SELECT FROM grail_cache.entries
 WHERE namespace=$1 AND key=$2 AND expires_at>statement_timestamp() AND value IS NOT NULL
 AND (version IS NULL OR $3::bytea IS NULL OR version=$3))`, []any{p.Namespace, entryKey(key), p.version.bytes()}, &found)
	return found, err
}

// Set stores bytes with a relative TTL. Zero means no time-based expiration.
// A nil slice is stored as an empty value.
func (p Store) Set(ctx context.Context, key string, value []byte, ttl time.Duration) (failure error) {
	if p.isSQLite() {
		return p.sqliteSet(ctx, key, value, ttl)
	}
	ctx, op := begin(ctx, Write, 1)
	defer op.finish(&failure)
	return p.SetMulti(ctx, map[string][]byte{key: value}, ttl)
}

// SetIfAbsent atomically replaces a missing or expired entry.
func (p Store) SetIfAbsent(ctx context.Context, key string, value []byte, ttl time.Duration) (found bool, failure error) {
	return p.insert(ctx, key, value, insertion{ttl: ttl})
}

// A relative TTL permits replacing expired entries. An absolute deadline
// preserves imported timestamps and requires a physically absent key.
type insertion struct {
	deadline *time.Time
	ttl      time.Duration
}

func (p Store) insert(ctx context.Context, key string, value []byte, opts insertion) (found bool, failure error) {
	if opts.deadline != nil {
		return p.insertEntry(ctx, key, value, *opts.deadline)
	}
	if p.isSQLite() {
		return p.sqliteSetIfAbsent(ctx, key, value, opts.ttl)
	}
	ctx, op := begin(ctx, Write, 1)
	defer op.changed(&found, &failure)
	n, err := write(ctx, p, map[string][]byte{key: value}, opts.ttl, true)
	return n == 1, err
}

func (p Store) SetMulti(ctx context.Context, values map[string][]byte, ttl time.Duration) (failure error) {
	ctx, op := begin(ctx, WriteMulti, len(values))
	defer op.finish(&failure)
	if p.isSQLite() {
		return writeSQLite(ctx, p, values, ttl)
	}
	_, err := write(ctx, p, values, ttl, false)
	return err
}

func write[V []byte | Versioned[[]byte]](ctx context.Context, p Store, values map[string]V, ttl time.Duration, unlessExists bool) (int64, error) {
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
		case Versioned[[]byte]:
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
	return p.DB.Exec(ctx, `INSERT INTO grail_cache.entries AS e(namespace,key,value,version,expires_at)
 SELECT $1,k,v,revision,`+expirySQL+` FROM unnest($3::bytea[],$4::bytea[],$6::bytea[]) input(k,v,revision) ORDER BY k
 ON CONFLICT(namespace,key) DO UPDATE SET value=excluded.value,version=excluded.version,
 expires_at=CASE WHEN $5::boolean AND $2::bigint<>0 THEN clock_timestamp()+$2::bigint*interval '1 microsecond'
                 ELSE excluded.expires_at END,
 refresh_token=NULL,refresh_until=NULL
 WHERE NOT $5::boolean OR e.expires_at<=clock_timestamp()`, p.Namespace, ttl.Microseconds(), keys, data, unlessExists, revisions)
}

// GetMulti returns only hits under the original keys.
func (p Store) GetMulti(ctx context.Context, keys ...string) (map[string][]byte, error) {
	return p.read(ctx, keys, nil)
}

func (p Store) read(ctx context.Context, keys []string, versions map[string]string) (entries map[string][]byte, failure error) {
	if p.isSQLite() {
		return p.sqliteRead(ctx, keys, versions)
	}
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
	err := record.VisitRows(ctx, p.DB, `SELECT i.n,e.value FROM unnest($2::bytea[],$3::bytea[]) WITH ORDINALITY i(k,revision,n)
 JOIN grail_cache.entries e ON e.namespace=$1 AND e.key=i.k
 WHERE e.expires_at>statement_timestamp() AND e.value IS NOT NULL AND (e.version IS NULL OR i.revision IS NULL OR e.version=i.revision)`, []any{p.Namespace, encoded, revisions}, func(row record.Scanner) error {
		var index int
		var value []byte
		if err := row.Scan(&index, &value); err != nil {
			return err
		}
		if index < 1 || index > len(keys) {
			return errors.New("cache: invalid batch row index")
		}
		hits[keys[index-1]] = value
		return nil
	})
	if err != nil {
		return nil, err
	}
	return hits, nil
}

func (p Store) Delete(ctx context.Context, key string) (found bool, failure error) {
	if p.isSQLite() {
		return p.sqliteDelete(ctx, key)
	}
	ctx, op := begin(ctx, Delete, 1)
	defer op.changed(&found, &failure)
	n, err := p.DeleteMulti(ctx, key)
	return n == 1, err
}

func (p Store) DeleteMulti(ctx context.Context, keys ...string) (affected int64, failure error) {
	if p.isSQLite() {
		return p.sqliteDeleteMulti(ctx, keys...)
	}
	ctx, op := begin(ctx, DeleteMulti, len(keys))
	defer op.removed(&affected, &failure)
	if len(keys) == 0 {
		return 0, nil
	}
	encoded := make([][]byte, len(keys))
	for i, key := range keys {
		encoded[i] = entryKey(key)
	}
	return p.DB.Exec(ctx, "DELETE FROM grail_cache.entries WHERE namespace=$1 AND key=ANY($2::bytea[])", p.Namespace, encoded)
}

// Clear removes values and outstanding refreshes in this namespace.
// Rate-limit counters have an independent lifecycle.
func (p Store) Clear(ctx context.Context) (affected int64, failure error) {
	if p.isSQLite() {
		return p.sqliteClear(ctx)
	}
	ctx, op := begin(ctx, Clear, 0)
	defer op.removed(&affected, &failure)
	return p.DB.Exec(ctx, "DELETE FROM grail_cache.entries WHERE namespace=$1", p.Namespace)
}

func (p Store) Stats(ctx context.Context) (Stats, error) {
	if p.isSQLite() {
		return p.sqliteStats(ctx)
	}
	return singleStats(scanStats(p.row(ctx, `SELECT count(value),
 count(value) FILTER (WHERE expires_at<=statement_timestamp()),
 count(*) FILTER (WHERE refresh_until>statement_timestamp()),
 coalesce(sum(octet_length(key)::bigint+coalesce(octet_length(version),0)+coalesce(octet_length(value),0)),0)::bigint,
 (extract(epoch FROM statement_timestamp()-(min(created_at) FILTER (WHERE value IS NOT NULL)))*1000000)::bigint
 FROM grail_cache.entries WHERE namespace=$1`, p.Namespace)))
}

// The server supplies remaining lifetime so skew between the application
// and PostgreSQL cannot extend an entry. Start before the round trip.
func (p Store) readLocal(ctx context.Context, keys []string) (map[string]localEntry, error) {
	if p.isSQLite() {
		return p.sqliteReadLocal(ctx, keys)
	}
	encoded := make([][]byte, len(keys))
	for i, key := range keys {
		encoded[i] = entryKey(key)
	}
	start := time.Now()
	entries := make(map[string]localEntry)
	err := record.VisitRows(ctx, p.DB, `SELECT i.n,e.value,e.version,
 CASE WHEN isfinite(e.expires_at) THEN (extract(epoch FROM e.expires_at-statement_timestamp())*1000000)::bigint END
 FROM unnest($2::bytea[]) WITH ORDINALITY i(k,n)
 JOIN grail_cache.entries e ON e.namespace=$1 AND e.key=i.k
 WHERE e.expires_at>statement_timestamp() AND e.value IS NOT NULL`, []any{p.Namespace, encoded}, func(row record.Scanner) error {
		var index int
		var value []byte
		var revision *[]byte
		var micros *int64
		if err := row.Scan(&index, &value, &revision, &micros); err != nil {
			return err
		}
		e := localEntry{data: string(value)}
		if revision != nil {
			e.version = version{string(*revision), true}
		}
		if micros != nil {
			e.expires = start.Add(durationMicros(*micros))
		}
		if index < 1 || index > len(keys) {
			return errors.New("cache: invalid batch row index")
		}
		entries[keys[index-1]] = e
		return nil
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}

// WithVersion scopes value reads and writes to a revision. Unversioned
// entries match any request. Deletes and counters ignore the revision.
func (p Store) WithVersion(revision string) Store {
	p.version = version{revision, true}
	return p
}

// SetVersions writes independent revisions in one batch. Each key has a
// single physical entry. Explicit revisions override the store's version.
func (p Store) SetVersions(ctx context.Context, values map[string]Versioned[[]byte], ttl time.Duration) (failure error) {
	ctx, op := begin(ctx, WriteMulti, len(values))
	defer op.finish(&failure)
	if p.isSQLite() {
		return writeSQLite(ctx, p, values, ttl)
	}
	_, err := write(ctx, p, values, ttl, false)
	return err
}

// GetVersions checks each key against its own revision in one batch.
func (p Store) GetVersions(ctx context.Context, versions map[string]string) (map[string][]byte, error) {
	keys := versionKeys(versions)
	return p.read(ctx, keys, versions)
}

// Prune removes up to batch expired entries, then the oldest excess entries.
// Active loaders are protected. Concurrent sweepers skip locked rows.
func (p Store) Prune(ctx context.Context, limits Limits, batch int) (affected int64, failure error) {
	if p.isSQLite() {
		return p.sqlitePrune(ctx, limits, batch)
	}
	ctx, op := begin(ctx, Prune, 0)
	defer op.removed(&affected, &failure)
	if !limits.valid(batch) {
		return 0, errors.New("cache: invalid maintenance limits")
	}
	// Keep the common TTL-only path indexable and avoid computing window
	// functions over the namespace unless capacity limits are enabled.
	if limits == (Limits{}) {
		return p.DB.Exec(ctx, `WITH victims AS (
 SELECT id FROM grail_cache.entries WHERE namespace=$1 AND expires_at<=statement_timestamp()
 AND (refresh_until IS NULL OR refresh_until<=statement_timestamp())
 ORDER BY expires_at LIMIT $2 FOR UPDATE SKIP LOCKED)
 DELETE FROM grail_cache.entries USING victims WHERE entries.id=victims.id`, p.Namespace, batch)
	}
	if limits.MaxEntries == 0 && limits.MaxBytes == 0 {
		return p.DB.Exec(ctx, pruneAge, p.Namespace, batch, limits.MaxAge)
	}
	// Lock expired rows first. Count live excess once, then walk FIFO
	// until the rows before this one cover both deficits. Rank before
	// SKIP LOCKED so a busy victim cannot displace a newer keeper.
	return p.DB.Exec(ctx, `WITH live AS NOT MATERIALIZED (
 SELECT id,xmin AS revision,
 CASE WHEN $5::bigint>0 THEN octet_length(key)::bigint+coalesce(octet_length(value),0)+coalesce(octet_length(version),0) END AS bytes
 FROM grail_cache.entries WHERE namespace=$1 AND (refresh_until IS NULL OR refresh_until<=statement_timestamp())
 AND expires_at>statement_timestamp() AND ($3::interval=interval '0' OR created_at>statement_timestamp()-$3::interval)
 ), expired AS MATERIALIZED (
 SELECT id FROM grail_cache.entries WHERE namespace=$1 AND (refresh_until IS NULL OR refresh_until<=statement_timestamp())
 AND (expires_at<=statement_timestamp() OR ($3::interval>interval '0' AND created_at<=statement_timestamp()-$3::interval))
 ORDER BY id LIMIT $2 FOR UPDATE SKIP LOCKED
 ), excess AS MATERIALIZED (
 SELECT count(*)-$4::bigint AS entries,sum(bytes)-$5 AS bytes FROM live
 ), ranked AS (
 SELECT id,revision,row_number() OVER fifo AS position,
 sum(bytes) OVER (fifo ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING) AS removed
 FROM live WHERE (SELECT ($4>0 AND entries>0) OR bytes>0 FROM excess)
 WINDOW fifo AS (ORDER BY id)
 ), victims AS (
 SELECT e.id FROM ranked r JOIN grail_cache.entries e USING(id) CROSS JOIN excess
 WHERE e.xmin=r.revision AND (($4>0 AND r.position<=entries) OR coalesce(r.removed,0)<excess.bytes)
 ORDER BY e.id LIMIT ($2-(SELECT count(*) FROM expired)) FOR UPDATE OF e SKIP LOCKED)
 DELETE FROM grail_cache.entries WHERE id=ANY(ARRAY(SELECT id FROM expired UNION ALL SELECT id FROM victims))`, p.Namespace, batch, limits.MaxAge, limits.MaxEntries, limits.MaxBytes)
}

func (p Store) insertEntry(ctx context.Context, key string, data []byte, expires time.Time) (bool, error) {
	if p.isSQLite() {
		return p.sqliteInsertEntry(ctx, key, data, expires)
	}
	var until *time.Time
	if !expires.IsZero() {
		until = &expires
	}
	n, err := p.DB.Exec(ctx, `INSERT INTO grail_cache.entries(namespace,key,value,version,expires_at)
 SELECT $1,$2,$3,$4,coalesce($5::timestamptz,'infinity')
 WHERE $5 IS NULL OR $5>statement_timestamp()
 ON CONFLICT(namespace,key) DO NOTHING`, p.Namespace, entryKey(key), data, p.version.bytes(), until)
	return n == 1, err
}

const lockAgeVictims = `AND namespace=$1
 AND (expires_at<=statement_timestamp() OR created_at<=statement_timestamp()-$3::interval)
 AND (refresh_until IS NULL OR refresh_until<=statement_timestamp())
 ORDER BY id LIMIT $2 FOR UPDATE SKIP LOCKED`

// Probe both deadline indexes before locking. Only a complete set can be
// sorted by ID safely. On overflow walk FIFO directly, since an older ID
// can have a later deadline. ANY keeps both lookups on the primary key
// even when a generic plan overestimates the number of victims.
const pruneAge = `WITH due AS MATERIALIZED (
 (SELECT id FROM grail_cache.entries WHERE namespace=$1 AND expires_at<=statement_timestamp() ORDER BY expires_at)
 UNION ALL
 (SELECT id FROM grail_cache.entries WHERE namespace=$1 AND created_at<=statement_timestamp()-$3::interval ORDER BY created_at)
 LIMIT 1025
), sparse AS (
 SELECT id FROM grail_cache.entries WHERE (SELECT count(*) FROM due)<=1024
 AND id=ANY(ARRAY(SELECT id FROM due)) ` + lockAgeVictims + `
), dense AS (
 SELECT id FROM grail_cache.entries WHERE (SELECT count(*) FROM due)>1024 ` + lockAgeVictims + `
)
 DELETE FROM grail_cache.entries WHERE id=ANY(ARRAY(SELECT id FROM sparse UNION ALL SELECT id FROM dense))`

func (v version) bytes() []byte {
	if !v.present {
		return nil
	}
	return []byte(v.value)
}
