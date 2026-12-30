package testdb

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"os"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testcases"
)

func TestAdvisoryCleanup(t *testing.T) {
	db := Postgres(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	key := rand.Text()
	err := withAdvisoryLock(ctx, db, key, func(*pgxpool.Conn) error {
		cancel()
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	// The canceled caller must not leave a session lock behind.
	checkLock := func() {
		t.Helper()
		var held bool
		if lockErr := db.QueryRow(t.Context(), `SELECT EXISTS (
 SELECT FROM pg_locks WHERE locktype='advisory' AND database=(SELECT oid FROM pg_database WHERE datname=current_database())
 AND granted)`).Scan(&held); lockErr != nil || held {
			t.Fatal("advisory lock survived callback", held, lockErr)
		}
	}
	checkLock()
	work := errors.New("failed setup")
	var owner *pgx.Conn
	err = withAdvisoryLock(t.Context(), db, key, func(conn *pgxpool.Conn) error {
		owner = conn.Conn()
		if _, unlockErr := conn.Exec(t.Context(), "SELECT pg_advisory_unlock_all()"); unlockErr != nil {
			return unlockErr
		}
		return work
	})
	if !errors.Is(err, work) || !errors.Is(err, errLockLost) || !owner.IsClosed() {
		t.Fatalf("missing unlock was hidden or connection reused: %v", err)
	}
	checkLock()
}

type shortHash struct{ remaining int }

func (h *shortHash) Write(data []byte) (int, error) {
	if h.remaining == 0 {
		return len(data) - 1, nil
	}
	h.remaining--
	return len(data), nil
}

func TestMigrationKeyWrites(t *testing.T) {
	tree := fstest.MapFS{"1.sql": {Data: []byte("SELECT 1")}}
	for index := range 4 {
		if err := hashFS(&shortHash{index}, tree); !errors.Is(err, io.ErrShortWrite) {
			t.Fatalf("short write %d produced a partial migration key: %v", index, err)
		}
	}
}

func TestClosePools(t *testing.T) {
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("requires GRAIL_TEST_URL")
	}
	t.Cleanup(ClosePools)
	first, err := getAdminState(t.Context(), raw)
	if err != nil {
		t.Fatal(err)
	}
	ClosePools()
	if pingErr := first.pool.Ping(t.Context()); pingErr == nil {
		t.Fatal("closed admin pool still accepts connections")
	}
	next, err := getAdminState(t.Context(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := next.pool.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func enableEphemeralForTest(t *testing.T, track func() []string) {
	t.Helper()
	wasEphemeral := os.Getenv("GRAIL_TEST_EPHEMERAL") == "1"
	t.Setenv("GRAIL_TEST_EPHEMERAL", "1")
	if wasEphemeral {
		return
	}
	raw := os.Getenv("GRAIL_TEST_URL")
	t.Cleanup(func() {
		if raw == "" {
			return
		}
		ctx := context.Background()
		conn, err := pgx.Connect(ctx, raw)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.Close(ctx) }()
		for _, name := range track() {
			if name == "" {
				continue
			}
			_, _ = conn.Exec(ctx, "DELETE FROM grail_testdb_idle WHERE db_name = $1", name)
			_, _ = conn.Exec(ctx, "DELETE FROM grail_testdb_templates WHERE db_name = $1", name)
			if _, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
				t.Error(err)
			}
		}
		_, _ = conn.Exec(ctx, "DROP TABLE IF EXISTS grail_testdb_idle, grail_testdb_templates")
		ClosePools()
		poolsMu.Lock()
		clear(pools)
		poolsMu.Unlock()
	})
}

func TestEphemeralPoolIsolation(t *testing.T) {
	migrations := fstest.MapFS{
		"001_items.sql": {Data: []byte(`
CREATE TABLE items (id bigserial PRIMARY KEY, name text NOT NULL);
CREATE SEQUENCE "custom start" START WITH 51;
CREATE FUNCTION touch_item() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$;
CREATE TRIGGER trg_items BEFORE INSERT ON items FOR EACH ROW EXECUTE FUNCTION touch_item();
`)},
	}
	var created []string
	key, err := sourcesKey([]fs.FS{migrations})
	if err != nil {
		t.Fatal(err)
	}
	enableEphemeralForTest(t, func() []string {
		return append(created, "grail_tmpl_"+key[:16])
	})

	var firstDB string
	t.Run("first", func(t *testing.T) {
		db := Postgres(t, migrations)
		firstDB = db.Config().ConnConfig.Database
		created = append(created, firstDB)
		var id int64
		if err := db.QueryRow(t.Context(), "INSERT INTO items(name) VALUES ('a') RETURNING id").Scan(&id); err != nil || id != 1 {
			t.Fatal(id, err)
		}
		if _, err := db.Exec(t.Context(), "ANALYZE items"); err != nil {
			t.Fatal(err)
		}
	})

	// A later test must not inherit planner statistics from the previous rows.
	t.Run("reused_after_dml_and_analyze", func(t *testing.T) {
		db := Postgres(t, migrations)
		if got := db.Config().ConnConfig.Database; got != firstDB {
			t.Fatalf("expected pooled database %q, got %q", firstDB, got)
		}
		var count int
		if err := db.QueryRow(t.Context(), "SELECT count(*) FROM items").Scan(&count); err != nil || count != 0 {
			t.Fatalf("stale rows after reuse: count=%d err=%v", count, err)
		}
		if err := db.QueryRow(t.Context(), "SELECT count(*) FROM pg_stats WHERE schemaname='public' AND tablename='items'").Scan(&count); err != nil || count != 0 {
			t.Errorf("inherited %d planner statistics: %v", count, err)
		}
		var id int64
		if err := db.QueryRow(t.Context(), "INSERT INTO items(name) VALUES ('b') RETURNING id").Scan(&id); err != nil || id != 1 {
			t.Fatalf("sequence not reset: id=%d err=%v", id, err)
		}
	})

	// Rolled-back INSERT advances sequence with 0 rows in table; sequence must still reset.
	t.Run("reused_after_rolled_back_sequence", func(t *testing.T) {
		db := Postgres(t, migrations)
		if got := db.Config().ConnConfig.Database; got != firstDB {
			t.Fatalf("expected pooled database %q, got %q", firstDB, got)
		}
		tx, err := db.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(t.Context(), "INSERT INTO items(name) VALUES ('rolled_back')"); err != nil {
			t.Fatal(err)
		}
		if err := tx.Rollback(t.Context()); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("uncalled_sequences", func(t *testing.T) {
		db := Postgres(t, migrations)
		var size int64
		if err := db.QueryRow(t.Context(), "SELECT pg_relation_size('items')").Scan(&size); err != nil || size != 0 {
			t.Errorf("inherited %d bytes after rollback: %v", size, err)
		}
		var next int64
		if err := db.QueryRow(t.Context(), "SELECT nextval('items_id_seq')").Scan(&next); err != nil || next != 1 {
			t.Fatalf("rolled back insert leaked sequence state: next=%d err=%v", next, err)
		}
		if _, err := db.Exec(t.Context(), `SELECT setval('items_id_seq',999,false),setval('"custom start"',123,false)`); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("reuse_uncalled_sequences", func(t *testing.T) {
		db := Postgres(t, migrations)
		var owned, standalone int64
		if err := db.QueryRow(t.Context(), `SELECT nextval('items_id_seq'),nextval('"custom start"')`).Scan(&owned, &standalone); err != nil || owned != 1 || standalone != 51 {
			t.Errorf("next values %d, %d, want 1, 51: %v", owned, standalone, err)
		}
	})

	// Strictly additive test fixtures (helper tables with PK, triggers, constraints, indexes)
	// are dropped on release and verified against the template fingerprint.
	t.Run("additive_ddl_cleaned_and_reused", func(t *testing.T) {
		db := Postgres(t, migrations)
		if got := db.Config().ConnConfig.Database; got != firstDB {
			t.Fatalf("expected pooled database %q, got %q", firstDB, got)
		}
		if _, err := db.Exec(t.Context(), `
			CREATE TABLE helper_audit(id int PRIMARY KEY);
			CREATE INDEX idx_items_name_tmp ON items(name);
			ALTER TABLE items ADD CONSTRAINT reject_bad CHECK (name <> 'bad');
			CREATE FUNCTION fail_tmp() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'boom'; END $$;
			CREATE TRIGGER trg_fail_tmp BEFORE INSERT ON items FOR EACH ROW EXECUTE FUNCTION fail_tmp();
		`); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("sequence_reset_and_fingerprint_detects_ddl", func(t *testing.T) {
		db := Postgres(t, migrations)
		if got := db.Config().ConnConfig.Database; got != firstDB {
			t.Fatalf("expected pooled database %q after additive DDL cleanup, got %q", firstDB, got)
		}
		if _, err := db.Exec(t.Context(), "SELECT 1 FROM helper_audit"); err == nil {
			t.Fatal("leaked helper_audit table after cleanup")
		}
		var id int64
		if err := db.QueryRow(t.Context(), "INSERT INTO items(name) VALUES ('bad') RETURNING id").Scan(&id); err != nil || id != 1 {
			t.Fatalf("leaked constraint/trigger or sequence not reset: id=%d err=%v", id, err)
		}

		// Verify every schema and metadata mutation changes the catalog fingerprint.
		var baseFP string
		if err := db.QueryRow(t.Context(), "SELECT "+fingerprintExpr).Scan(&baseFP); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name string
			sql  string
		}{
			{"comment", "COMMENT ON COLUMN items.name IS 'changed'"},
			{"default_acl", "ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO PUBLIC"},
			{"rename_table", "ALTER TABLE items RENAME TO items_renamed"},
			{"create_index", "CREATE INDEX idx_items_name ON items(name)"},
			{"replace_function", "CREATE OR REPLACE FUNCTION touch_item() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM 1; RETURN NEW; END $$"},
			{"disable_trigger", "ALTER TABLE items DISABLE TRIGGER trg_items"},
			{"alter_sequence", "ALTER SEQUENCE items_id_seq INCREMENT BY 2"},
			{"create_view", "CREATE VIEW v_items AS SELECT id FROM items"},
			{"mutate_migrations", "DELETE FROM public.schema_migrations"},
			{"force_rls", "ALTER TABLE items FORCE ROW LEVEL SECURITY"},
			{"policy", "CREATE POLICY deny_all ON items USING (false)"},
			{"grant_table", "GRANT SELECT ON items TO PUBLIC"},
			{"grant_schema", "GRANT CREATE ON SCHEMA public TO PUBLIC"},
			{"revoke_function", "REVOKE EXECUTE ON FUNCTION touch_item() FROM PUBLIC"},
			{"extended_statistics", "CREATE STATISTICS item_stats ON name,id FROM items"},
			{"collation", `CREATE COLLATION local_c FROM "C"`},
			{"enable_rls", "ALTER TABLE items ENABLE ROW LEVEL SECURITY"},
			{"set_reloptions", "ALTER TABLE items SET (fillfactor = 70)"},
			{"replica_identity", "ALTER TABLE items REPLICA IDENTITY FULL"},
		} {
			tx, err := db.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(t.Context(), tc.sql); err != nil {
				_ = tx.Rollback(t.Context())
				t.Fatalf("%s: %v", tc.name, err)
			}
			var gotFP string
			if err := tx.QueryRow(t.Context(), "SELECT "+fingerprintExpr).Scan(&gotFP); err != nil {
				_ = tx.Rollback(t.Context())
				t.Fatalf("%s fingerprint: %v", tc.name, err)
			}
			_ = tx.Rollback(t.Context())
			if gotFP == baseFP {
				t.Errorf("fingerprint missed DDL %s", tc.name)
			}
		}

		// Mutate an existing table so release() rebuilds the schema in place.
		if _, err := db.Exec(t.Context(), "ALTER TABLE items ADD COLUMN extra text"); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("rebuilt_after_schema_mutation", func(t *testing.T) {
		db := Postgres(t, migrations)
		if got := db.Config().ConnConfig.Database; got != firstDB {
			t.Fatalf("expected in-place rebuilt database %q, got %q", firstDB, got)
		}
		if _, err := db.Exec(t.Context(), "SELECT extra FROM items"); err == nil {
			t.Fatal("leaked DDL column into rebuilt database")
		}
		var id int64
		if err := db.QueryRow(t.Context(), "INSERT INTO items(name) VALUES ('rebuilt') RETURNING id").Scan(&id); err != nil || id != 1 {
			t.Fatalf("rebuilt database sequence not at 1: id=%d err=%v", id, err)
		}
	})

	// Confirm the rebuilt database's refreshed metadata supports fast-path reuse,
	// then set a database-level parameter so release() must discard firstDB.
	t.Run("reused_after_rebuild_then_discarded_on_db_setting", func(t *testing.T) {
		db := Postgres(t, migrations)
		if got := db.Config().ConnConfig.Database; got != firstDB {
			t.Fatalf("expected pooled database %q after rebuild, got %q", firstDB, got)
		}
		var count int
		if err := db.QueryRow(t.Context(), "SELECT count(*) FROM items").Scan(&count); err != nil || count != 0 {
			t.Fatalf("stale rows after rebuild reuse: count=%d err=%v", count, err)
		}
		if _, err := db.Exec(t.Context(), "ALTER DATABASE "+pgx.Identifier{firstDB}.Sanitize()+" SET work_mem = '8MB'"); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("after_db_setting_discarded", func(t *testing.T) {
		db := Postgres(t, migrations)
		got := db.Config().ConnConfig.Database
		created = append(created, got)
		if got == firstDB {
			t.Fatalf("reused database %q with altered pg_db_role_setting", firstDB)
		}
	})
}

func TestEphemeralEmptyPoolIsolation(t *testing.T) {
	var created []string
	enableEphemeralForTest(t, func() []string { return created })

	t.Run("lease_and_release", func(t *testing.T) {
		db := Postgres(t)
		created = append(created, db.Config().ConnConfig.Database)
		if _, err := db.Exec(t.Context(), "CREATE SCHEMA custom; CREATE TABLE custom.t(id int); CREATE TABLE public.scratch(id int)"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("reused_clean", func(t *testing.T) {
		db := Postgres(t)
		created = append(created, db.Config().ConnConfig.Database)
		if _, err := db.Exec(t.Context(), "SELECT 1 FROM public.scratch"); err == nil {
			t.Fatal("leaked public table into reused empty DB")
		}
		if _, err := db.Exec(t.Context(), "SELECT 1 FROM custom.t"); err == nil {
			t.Fatal("leaked custom schema into reused empty DB")
		}
		if _, err := db.Exec(t.Context(), "CREATE TABLE public.fresh(id int)"); err != nil {
			t.Fatalf("recreated public schema unusable: %v", err)
		}
	})
	t.Run("reset_wipes_user_schemas", func(t *testing.T) {
		db := Postgres(t)
		created = append(created, db.Config().ConnConfig.Database)
		if _, err := db.Exec(t.Context(), "CREATE SCHEMA custom; CREATE TABLE custom.t(id int); CREATE TABLE public.scratch(id int)"); err != nil {
			t.Fatal(err)
		}
		entry := &pooledDB{name: db.Config().ConnConfig.Database, url: db.Config().ConnString()}
		if !resetEmptyDatabase(t.Context(), entry) {
			t.Fatal("resetEmptyDatabase returned false")
		}
		if _, err := db.Exec(t.Context(), "SELECT 1 FROM public.scratch"); err == nil {
			t.Fatal("leaked public table after resetEmptyDatabase")
		}
		if _, err := db.Exec(t.Context(), "SELECT 1 FROM custom.t"); err == nil {
			t.Fatal("leaked custom schema after resetEmptyDatabase")
		}
		if _, err := db.Exec(t.Context(), "CREATE TABLE public.fresh(id int)"); err != nil {
			t.Fatalf("recreated public schema unusable: %v", err)
		}
	})
}

func TestNonEphemeralDropsDatabase(t *testing.T) {
	t.Setenv("GRAIL_TEST_EPHEMERAL", "")
	migrations := fstest.MapFS{
		"001_items.sql": {Data: []byte("CREATE TABLE items (id bigserial PRIMARY KEY);")},
	}
	var dbName string
	t.Run("create", func(t *testing.T) {
		if raw := os.Getenv("GRAIL_TEST_URL"); raw != "" {
			u, err := parseBaseURL(raw)
			if err != nil {
				t.Fatal(err)
			}
			q := u.Query()
			q.Set("application_name", "fresh_"+rand.Text())
			u.RawQuery = q.Encode()
			t.Setenv("GRAIL_TEST_URL", u.String())
		}
		db := Postgres(t, migrations)
		dbName = db.Config().ConnConfig.Database
		// pgx sends Terminate without waiting for the backend to exit.
		// Observe fresh snapshots while the test pool is still open.
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		for {
			var held int
			if err := db.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
				WHERE application_name = current_setting('application_name') AND datname <> current_database()`).Scan(&held); err != nil {
				t.Fatal(err)
			}
			if held == 0 {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatalf("admin connections still present: %d (%v)", held, ctx.Err())
			case <-time.After(time.Millisecond):
			}
		}
	})
	// Confirm database was dropped on cleanup.
	admin := Postgres(t)
	var exists bool
	if err := admin.QueryRow(t.Context(), "SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname=$1)", dbName).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatalf("non-ephemeral database %q was not dropped", dbName)
	}
}

func TestEphemeralSeededMigrationPreserved(t *testing.T) {
	migrations := fstest.MapFS{
		"001_seeded.sql": {Data: []byte(`
CREATE TABLE roles (code text PRIMARY KEY);
INSERT INTO roles(code) VALUES ('admin'), ('member');
`)},
	}
	var created []string
	key, err := sourcesKey([]fs.FS{migrations})
	if err != nil {
		t.Fatal(err)
	}
	enableEphemeralForTest(t, func() []string {
		return append(created, "grail_tmpl_"+key[:16])
	})

	var firstDB string
	t.Run("mutate_seeded_table", func(t *testing.T) {
		db := Postgres(t, migrations)
		firstDB = db.Config().ConnConfig.Database
		created = append(created, firstDB)
		if _, err := db.Exec(t.Context(), "DELETE FROM roles WHERE code = 'member'; INSERT INTO roles(code) VALUES ('guest')"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("seed_rows_restored_on_reuse", func(t *testing.T) {
		db := Postgres(t, migrations)
		created = append(created, db.Config().ConnConfig.Database)
		if got := db.Config().ConnConfig.Database; got != firstDB {
			t.Fatalf("expected rebuilt pooled database %q, got %q", firstDB, got)
		}
		var count int
		if err := db.QueryRow(t.Context(), "SELECT count(*) FROM roles WHERE code IN ('admin', 'member')").Scan(&count); err != nil || count != 2 {
			t.Fatalf("lost migration seed rows after reuse: count=%d err=%v", count, err)
		}
		var total int
		if err := db.QueryRow(t.Context(), "SELECT count(*) FROM roles").Scan(&total); err != nil || total != 2 {
			t.Fatalf("leaked extra rows after reuse: total=%d err=%v", total, err)
		}
	})
}

// Neither migration has ordinary seed rows. Both have state that
// TRUNCATE RESTART IDENTITY cannot reconstruct.
func TestEphemeralNonTableSeeds(t *testing.T) {
	var created []string
	enableEphemeralForTest(t, func() []string { return created })
	for _, tc := range []struct{ name, setup, mutate, check string }{
		{"sequence", "CREATE SEQUENCE ticket; SELECT setval('ticket', 77, false)", "SELECT nextval('ticket')", "SELECT nextval('ticket')=77"},
		{"materialized", "CREATE TABLE source(id int); CREATE MATERIALIZED VIEW snapshot AS SELECT id FROM source", "INSERT INTO source VALUES (1); REFRESH MATERIALIZED VIEW snapshot", "SELECT NOT EXISTS(SELECT FROM snapshot)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			migrations := fstest.MapFS{"001_non_table.sql": {Data: []byte(tc.setup + ";\n")}}
			key, err := sourcesKey([]fs.FS{migrations})
			if err != nil {
				t.Fatal(err)
			}
			created = append(created, "grail_tmpl_"+key[:16])
			var first string
			t.Run("mutate", func(t *testing.T) {
				db := Postgres(t, migrations)
				first = db.Config().ConnConfig.Database
				created = append(created, first)
				if _, err := db.Exec(t.Context(), tc.mutate); err != nil {
					t.Fatal(err)
				}
			})
			t.Run("reuse", func(t *testing.T) {
				db := Postgres(t, migrations)
				if name := db.Config().ConnConfig.Database; name != first {
					created = append(created, name)
					t.Fatal("did not exercise reuse")
				}
				var ok bool
				if err := db.QueryRow(t.Context(), tc.check).Scan(&ok); err != nil || !ok {
					t.Fatal("migration state not restored", err)
				}
			})
		})
	}
}

func TestDiscardFailedDatabases(t *testing.T) {
	var names []string
	enableEphemeralForTest(t, func() []string { return names })
	observer := Postgres(t)
	names = append(names, observer.Config().ConnConfig.Database)
	ctx := t.Context()
	checkDropped := func(t *testing.T, name string) {
		t.Helper()
		var exists bool
		if err := observer.QueryRow(ctx, "SELECT EXISTS(SELECT FROM pg_database WHERE datname=$1)", name).Scan(&exists); err != nil || exists {
			t.Errorf("database %q survived failed setup or reset: exists=%v err=%v", name, exists, err)
		}
	}
	for _, sources := range [][]fs.FS{nil, {fstest.MapFS{"1_seed.sql": {Data: []byte("CREATE TABLE seeded AS SELECT 1 AS id")}}}} {
		if len(sources) > 0 {
			key, err := sourcesKey(sources)
			if err != nil {
				t.Fatal(err)
			}
			names = append(names, "grail_tmpl_"+key[:16])
		}
		var name string
		t.Run("reset", func(t *testing.T) {
			db := Postgres(t, sources...)
			name = db.Config().ConnConfig.Database
			names = append(names, name)
			if _, err := db.Exec(t.Context(), "ALTER DATABASE "+pgx.Identifier{name}.Sanitize()+" SET work_mem='8MB'"); err != nil {
				t.Fatal(err)
			}
		})
		checkDropped(t, name)
	}
	raw := os.Getenv("GRAIL_TEST_URL")
	base, err := parseBaseURL(raw)
	if err != nil {
		t.Fatal(err)
	}
	st, err := getAdminState(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	bad := []fs.FS{fstest.MapFS{"1_bad.sql": {Data: []byte("SELECT 1/0")}}}
	key, err := sourcesKey(bad)
	if err != nil {
		t.Fatal(err)
	}
	name := "grail_tmpl_" + key[:16]
	names = append(names, name)
	mp := migrationPool{sources: bad, key: key}
	if err := mp.buildOrLoadTemplate(ctx, st, base); err == nil {
		t.Fatal("accepted bad migration")
	}
	checkDropped(t, name)
}

// Freeze the activity snapshot after listing the inspector but before
// signaling it. Closing pgx does not wait for PostgreSQL to exit.
func TestTemplateInspectorExit(t *testing.T) {
	t.Run("exited", func(t *testing.T) { inspectorExit(t, false) })
	t.Run("replacement", func(t *testing.T) { inspectorExit(t, true) })
}

func inspectorExit(t *testing.T, replacement bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	db := Postgres(t)
	name := db.Config().ConnConfig.Database
	if err := db.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	admin, err := getAdminState(ctx, os.Getenv("GRAIL_TEST_URL"))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := admin.pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer Rollback(t, tx)
	const active = "SELECT EXISTS(SELECT FROM pg_stat_activity WHERE datname=$1)"
	var held bool
	if scanErr := tx.QueryRow(ctx, active, name).Scan(&held); scanErr != nil || !held {
		t.Fatal("missing inspector", scanErr)
	}
	db.Close()
	for held {
		if scanErr := admin.pool.QueryRow(ctx, active, name).Scan(&held); scanErr != nil {
			t.Fatal(scanErr)
		}
		if held {
			time.Sleep(time.Millisecond)
		}
	}
	if scanErr := tx.QueryRow(ctx, active, name).Scan(&held); scanErr != nil || !held {
		t.Fatal("lost frozen snapshot", scanErr)
	}
	if replacement {
		other, connectConfigErr := pgx.ConnectConfig(ctx, db.Config().ConnConfig)
		if connectConfigErr != nil {
			t.Fatal(connectConfigErr)
		}
		defer testcases.CloseContext(t, other)
	}
	err = closeTemplateConnections(ctx, conn, name)
	if (err != nil) != replacement {
		t.Fatalf("replacement=%v, termination error=%v", replacement, err)
	}
}
