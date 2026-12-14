package testdb

import (
	"context"
	"io/fs"
	"os"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
)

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
		adminMu.Lock()
		for k, st := range adminStates {
			st.pool.Close()
			delete(adminStates, k)
		}
		adminMu.Unlock()
		poolsMu.Lock()
		clear(pools)
		poolsMu.Unlock()
	})
}

func TestEphemeralPoolIsolation(t *testing.T) {
	migrations := fstest.MapFS{
		"001_items.sql": {Data: []byte(`
CREATE TABLE items (id bigserial PRIMARY KEY, name text NOT NULL);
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

	// Clean DML + ANALYZE returns the database to the pool with empty tables and reset sequences.
	t.Run("reused_after_dml_and_analyze", func(t *testing.T) {
		db := Postgres(t, migrations)
		if got := db.Config().ConnConfig.Database; got != firstDB {
			t.Fatalf("expected pooled database %q, got %q", firstDB, got)
		}
		var count int
		if err := db.QueryRow(t.Context(), "SELECT count(*) FROM items").Scan(&count); err != nil || count != 0 {
			t.Fatalf("stale rows after reuse: count=%d err=%v", count, err)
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
			{"rename_table", "ALTER TABLE items RENAME TO items_renamed"},
			{"create_index", "CREATE INDEX idx_items_name ON items(name)"},
			{"replace_function", "CREATE OR REPLACE FUNCTION touch_item() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM 1; RETURN NEW; END $$"},
			{"disable_trigger", "ALTER TABLE items DISABLE TRIGGER trg_items"},
			{"alter_sequence", "ALTER SEQUENCE items_id_seq INCREMENT BY 2"},
			{"create_view", "CREATE VIEW v_items AS SELECT id FROM items"},
			{"mutate_migrations", "DELETE FROM public.schema_migrations"},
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
				t.Fatalf("fingerprint missed DDL %s", tc.name)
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
		db := Postgres(t, migrations)
		dbName = db.Config().ConnConfig.Database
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
