package cache

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/mbriggs/grail/record"
)

func (p Store) claim(ctx context.Context, key string, token string, options FetchOptions, invalid []byte) (bool, error) {
	if _, ok := p.DB.(record.Tx); ok {
		return false, errors.New("cache: Fetch requires a database outside a transaction")
	}
	if p.isSQLite() {
		return p.sqliteClaim(ctx, key, token, options, invalid)
	}
	start := time.Now()
	n, err := p.DB.Exec(ctx, `INSERT INTO grail_cache.entries AS e(namespace,key,expires_at,refresh_token,refresh_until)
 VALUES($1,$2,'-infinity',$3,clock_timestamp()+$4::interval)
 ON CONFLICT(namespace,key) DO UPDATE SET refresh_token=excluded.refresh_token,refresh_until=clock_timestamp()+$4::interval
 WHERE ($6::boolean OR e.expires_at<=clock_timestamp() OR e.version<>$5::bytea OR e.value=$7::bytea) AND (e.refresh_until IS NULL OR e.refresh_until<=clock_timestamp())`,
		p.Namespace, entryKey(key), token, options.Lease, p.version.bytes(), options.Force, invalid)
	// A concurrent insert can roll back after VALUES computed its deadline.
	// Recheck ownership after a slow claim before running any loader.
	if err == nil && n == 1 && time.Since(start) >= options.Lease/2 {
		n, err = p.DB.Exec(ctx, `UPDATE grail_cache.entries SET refresh_until=clock_timestamp()+$4::interval
 WHERE namespace=$1 AND key=$2 AND refresh_token=$3`, p.Namespace, entryKey(key), token, options.Lease)
		if err != nil {
			return false, releaseLease(ctx, p, key, token, err)
		}
	}
	return n == 1, err
}

func (p Store) inspect(ctx context.Context, key string, options FetchOptions) (refreshState, error) {
	if p.isSQLite() {
		return p.sqliteInspect(ctx, key, options)
	}
	var entry refreshState
	err := record.ScanRow(ctx, p.DB, `SELECT
         CASE WHEN (version IS NULL OR $4::bytea IS NULL OR version=$4) AND
          (expires_at>statement_timestamp() OR
          (refresh_until>statement_timestamp() AND expires_at>statement_timestamp()-$3::interval))
          THEN value END,
         coalesce(refresh_until>statement_timestamp(),false), expires_at<=statement_timestamp()
         FROM grail_cache.entries WHERE namespace=$1 AND key=$2`, []any{p.Namespace, entryKey(key), options.StaleFor, p.version.bytes()}, &entry.Value, &entry.Refreshing, &entry.Expired)
	if errors.Is(err, sql.ErrNoRows) {
		return refreshState{}, nil
	}
	return entry, err
}

func (p Store) release(ctx context.Context, key string, token string) error {
	if p.isSQLite() {
		return p.sqliteRelease(ctx, key, token)
	}
	_, err := p.DB.Exec(ctx, `WITH removed AS (
 DELETE FROM grail_cache.entries WHERE namespace=$1 AND key=$2 AND refresh_token=$3 AND value IS NULL)
 UPDATE grail_cache.entries SET refresh_token=NULL,refresh_until=NULL
 WHERE namespace=$1 AND key=$2 AND refresh_token=$3 AND value IS NOT NULL`, p.Namespace, entryKey(key), token)
	return err
}

func (p Store) publish(ctx context.Context, key string, token string, value []byte, write WriteOptions) (bool, error) {
	if p.isSQLite() {
		return p.sqlitePublish(ctx, key, token, value, write)
	}
	p.version = write.revision
	n, err := p.DB.Exec(ctx, `UPDATE grail_cache.entries SET value=$3,version=$6,expires_at=coalesce($7::timestamptz,`+expirySQL+`),
 refresh_token=NULL,refresh_until=NULL WHERE namespace=$1 AND key=$4 AND refresh_token=$5`, p.Namespace, write.ttl.Microseconds(), value, entryKey(key), token, p.version.bytes(), write.at)
	return n == 1, err
}
