package testdb

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
)

func connectReset(ctx context.Context, dbURL string) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig(dbURL)
	if err != nil {
		return nil, err
	}
	cfg.RuntimeParams["application_name"] = "grail_testdb_reset"
	return pgx.ConnectConfig(ctx, cfg)
}

func resetEmptyDatabase(ctx context.Context, entry *pooledDB) (clean bool) {
	conn, err := connectReset(ctx, entry.url)
	if err != nil {
		return false
	}
	defer func() {
		if closeAdmin(ctx, conn) != nil {
			clean = false
		}
	}()
	if !terminateAndCheckSafe(ctx, conn) {
		return false
	}
	_, err = conn.Exec(ctx, resetEmptySQL)
	return err == nil
}

func terminateAndCheckSafe(ctx context.Context, conn *pgx.Conn) (clean bool) {
	var b pgx.Batch
	b.Queue(terminateOthersSQL)
	b.Queue(emptySafetySQL)
	br := conn.SendBatch(ctx, &b)
	defer func() {
		if br.Close() != nil {
			clean = false
		}
	}()
	if err := checkTerminated(br.QueryRow()); err != nil {
		return false
	}
	return br.QueryRow().Scan(&clean) == nil && clean
}

func checkTerminated(row pgx.Row) error {
	var ok bool
	if err := row.Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return errors.New("testdb: could not terminate database connections")
	}
	return nil
}

const terminateOthersSQL = `SELECT coalesce(bool_and(pg_terminate_backend(pid, 5000)), true)
FROM pg_stat_activity
WHERE datname = current_database() AND pid <> pg_backend_pid()`

const emptySafetySQL = `SELECT
  NOT EXISTS (SELECT 1 FROM pg_db_role_setting s JOIN pg_database db ON db.oid = s.setdatabase WHERE db.datname = current_database())
  AND NOT EXISTS (SELECT 1 FROM pg_prepared_xacts WHERE database = current_database())
  AND NOT EXISTS (SELECT 1 FROM pg_event_trigger)
  AND NOT EXISTS (SELECT 1 FROM pg_extension WHERE extname <> 'plpgsql')`

const resetEmptySQL = `DO $$
DECLARE r record;
BEGIN
  FOR r IN
    SELECT nspname FROM pg_namespace
    WHERE nspname NOT IN ('pg_catalog', 'information_schema', 'public')
      AND nspname NOT LIKE 'pg_toast%' AND nspname NOT LIKE 'pg_temp%'
  LOOP
    EXECUTE 'DROP SCHEMA ' || quote_ident(r.nspname) || ' CASCADE';
  END LOOP;
  DROP SCHEMA IF EXISTS public CASCADE;
  CREATE SCHEMA public;
END $$;`

func (mp *migrationPool) resetDatabase(ctx context.Context, entry *pooledDB) bool {
	conn, err := connectReset(ctx, entry.url)
	if err != nil {
		return false
	}
	if entry.meta.HasSeeds {
		return mp.rebuildDatabase(ctx, conn, entry)
	}
	fp, dirtyTables, dirtySeqs, err := checkState(ctx, conn, entry.meta.checkSQL)
	if err == nil && fp != entry.meta.Fingerprint && cleanupAddedObjects(ctx, conn, entry.meta.MaxOID) {
		err = conn.QueryRow(ctx, "SELECT "+fingerprintExpr).Scan(&fp)
	}
	if err == nil && fp == entry.meta.Fingerprint {
		clean := clearState(ctx, conn, &entry.meta, dirtyTables, dirtySeqs) == nil
		return closeAdmin(ctx, conn) == nil && clean
	}
	return mp.rebuildDatabase(ctx, conn, entry)
}

func (mp *migrationPool) rebuildDatabase(ctx context.Context, conn *pgx.Conn, entry *pooledDB) bool {
	if !terminateAndCheckSafe(ctx, conn) {
		_ = conn.Close(ctx)
		return false
	}
	if _, err := conn.Exec(ctx, resetEmptySQL); err != nil {
		_ = conn.Close(ctx)
		return false
	}
	if closeAdmin(ctx, conn) != nil {
		return false
	}

	runner := migrate.Runner{Connect: migratepg.Connect, URL: entry.url, Environment: "test", Sources: mp.sources}
	if err := runner.Migrate(ctx); err != nil {
		return false
	}
	meta, err := inspectDatabase(ctx, entry.url)
	if err != nil {
		return false
	}
	entry.meta = meta
	return true
}

// cleanupAddedObjects drops strictly additive test fixtures (oid > cutoff)
// such as fault-injection triggers, check constraints, helper tables, and functions.
// The caller always re-verifies the full catalog fingerprint before reusing the DB.
func cleanupAddedObjects(ctx context.Context, conn *pgx.Conn, cutoff uint32) bool {
	stmt := fmt.Sprintf(dropAddedObjectsFmt, cutoff)
	_, err := conn.Exec(ctx, stmt)
	return err == nil
}

const dropAddedObjectsFmt = `DO $$
DECLARE
  cutoff oid := %d::oid;
  r record;
BEGIN
  IF EXISTS (SELECT FROM pg_event_trigger) THEN
    RETURN;
  END IF;
  FOR r IN
    SELECT t.tgname, quote_ident(n.nspname) || '.' || quote_ident(c.relname) AS tbl
    FROM pg_trigger t
    JOIN pg_class c ON c.oid = t.tgrelid
    JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE t.oid > cutoff AND t.tgrelid <= cutoff AND NOT t.tgisinternal
      AND n.nspname NOT IN ('pg_catalog', 'information_schema')
      AND n.nspname NOT LIKE 'pg_toast%%' AND n.nspname NOT LIKE 'pg_temp%%'
  LOOP
    EXECUTE 'DROP TRIGGER IF EXISTS ' || quote_ident(r.tgname) || ' ON ' || r.tbl;
  END LOOP;
  FOR r IN
    SELECT con.conname, quote_ident(n.nspname) || '.' || quote_ident(c.relname) AS tbl
    FROM pg_constraint con
    JOIN pg_class c ON c.oid = con.conrelid
    JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE con.oid > cutoff AND con.conrelid > 0 AND con.conrelid <= cutoff
      AND n.nspname NOT IN ('pg_catalog', 'information_schema')
      AND n.nspname NOT LIKE 'pg_toast%%' AND n.nspname NOT LIKE 'pg_temp%%'
    ORDER BY (con.contype = 'n')
  LOOP
    EXECUTE 'ALTER TABLE ' || r.tbl || ' DROP CONSTRAINT IF EXISTS ' || quote_ident(r.conname) || ' CASCADE';
  END LOOP;
  FOR r IN
    SELECT quote_ident(n.nspname) || '.' || quote_ident(ci.relname) AS name
    FROM pg_index idx
    JOIN pg_class ci ON ci.oid = idx.indexrelid
    JOIN pg_namespace n ON n.oid = ci.relnamespace
    WHERE idx.indexrelid > cutoff AND idx.indrelid <= cutoff
      AND n.nspname NOT IN ('pg_catalog', 'information_schema')
      AND n.nspname NOT LIKE 'pg_toast%%' AND n.nspname NOT LIKE 'pg_temp%%'
  LOOP
    EXECUTE 'DROP INDEX IF EXISTS ' || r.name || ' CASCADE';
  END LOOP;
  FOR r IN
    SELECT c.relkind, quote_ident(n.nspname) || '.' || quote_ident(c.relname) AS name
    FROM pg_class c
    JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE c.oid > cutoff AND c.relkind IN ('r', 'p', 'v', 'm', 'S')
      AND n.nspname NOT IN ('pg_catalog', 'information_schema')
      AND n.nspname NOT LIKE 'pg_toast%%' AND n.nspname NOT LIKE 'pg_temp%%'
  LOOP
    IF r.relkind = 'v' THEN
      EXECUTE 'DROP VIEW IF EXISTS ' || r.name || ' CASCADE';
    ELSIF r.relkind = 'm' THEN
      EXECUTE 'DROP MATERIALIZED VIEW IF EXISTS ' || r.name || ' CASCADE';
    ELSIF r.relkind = 'S' THEN
      EXECUTE 'DROP SEQUENCE IF EXISTS ' || r.name || ' CASCADE';
    ELSE
      EXECUTE 'DROP TABLE IF EXISTS ' || r.name || ' CASCADE';
    END IF;
  END LOOP;
  FOR r IN
    SELECT p.oid::regprocedure::text AS sig
    FROM pg_proc p
    JOIN pg_namespace n ON n.oid = p.pronamespace
    WHERE p.oid > cutoff
      AND n.nspname NOT IN ('pg_catalog', 'information_schema')
      AND n.nspname NOT LIKE 'pg_toast%%' AND n.nspname NOT LIKE 'pg_temp%%'
  LOOP
    EXECUTE 'DROP ROUTINE IF EXISTS ' || r.sig || ' CASCADE';
  END LOOP;
  FOR r IN
    SELECT quote_ident(n.nspname) || '.' || quote_ident(t.typname) AS name
    FROM pg_type t
    JOIN pg_namespace n ON n.oid = t.typnamespace
    WHERE t.oid > cutoff AND t.typtype IN ('e', 'd', 'c', 'r')
      AND n.nspname NOT IN ('pg_catalog', 'information_schema')
      AND n.nspname NOT LIKE 'pg_toast%%' AND n.nspname NOT LIKE 'pg_temp%%'
  LOOP
    EXECUTE 'DROP TYPE IF EXISTS ' || r.name || ' CASCADE';
  END LOOP;
  FOR r IN
    SELECT nspname FROM pg_namespace
    WHERE oid > cutoff
      AND nspname NOT IN ('pg_catalog', 'information_schema', 'public')
      AND nspname NOT LIKE 'pg_toast%%' AND nspname NOT LIKE 'pg_temp%%'
  LOOP
    EXECUTE 'DROP SCHEMA IF EXISTS ' || quote_ident(r.nspname) || ' CASCADE';
  END LOOP;
END $$;`

func closeBatch(br pgx.BatchResults, failure *error) {
	// pgx may return the same query error again when draining the batch.
	if err := br.Close(); err != nil && !errors.Is(*failure, err) {
		errtree.Append(failure, err)
	}
}

func checkState(ctx context.Context, conn *pgx.Conn, checkSQL string) (fp string, dirtyTables, dirtySeqs []bool, failure error) {
	var b pgx.Batch
	b.Queue(terminateOthersSQL)
	b.Queue(checkSQL)
	br := conn.SendBatch(ctx, &b)
	defer closeBatch(br, &failure)

	if err := checkTerminated(br.QueryRow()); err != nil {
		return "", nil, nil, err
	}
	if err := br.QueryRow().Scan(&fp, &dirtyTables, &dirtySeqs); err != nil {
		return "", nil, nil, err
	}
	return fp, dirtyTables, dirtySeqs, nil
}

func clearState(ctx context.Context, conn *pgx.Conn, meta *dbMeta, dirtyTables, dirtySeqs []bool) (failure error) {
	var b pgx.Batch
	truncSet := make(map[string]bool)
	var trunc []string
	for i, dirty := range dirtyTables {
		if dirty {
			tbl := meta.Tables[i]
			trunc = append(trunc, tbl)
			truncSet[tbl] = true
		}
	}
	if len(trunc) > 0 {
		b.Queue("TRUNCATE " + strings.Join(trunc, ", ") + " RESTART IDENTITY CASCADE")
	}
	var resets []string
	for i, dirty := range dirtySeqs {
		if dirty {
			seq := meta.Sequences[i]
			if seq.OwnerTable != "" && truncSet[seq.OwnerTable] {
				continue
			}
			resets = append(resets, fmt.Sprintf("setval(%s, %d, false)", pgLiteral(seq.Name), seq.Start))
		}
	}
	if len(resets) > 0 {
		b.Queue("SELECT " + strings.Join(resets, ", "))
	}
	if b.Len() == 0 {
		return nil
	}
	br := conn.SendBatch(ctx, &b)
	defer closeBatch(br, &failure)
	for range b.Len() {
		if _, err := br.Exec(); err != nil {
			return err
		}
	}
	return nil
}
