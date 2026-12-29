package main

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/migrate"
)

func TestInstall(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	original, err := fs.ReadFile(job.Migrations(), "001_job_baseline.sql")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "001_job_baseline.sql")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	expected := 0
	for _, src := range []fs.FS{job.Migrations(), deliveries.Migrations(), cache.Migrations()} {
		files, err := fs.Glob(src, "*.sql")
		if err != nil || len(files) == 0 {
			t.Fatal(files, err)
		}
		expected += len(files)
	}
	for range 2 {
		if err := generate(dir, []string{"install", "job", "cache"}); err != nil {
			t.Fatal(err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != expected {
			t.Fatal(entries, err)
		}
	}
	if err := os.WriteFile(path, []byte("SELECT 1;"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := generate(dir, []string{"install", "job"}); err == nil {
		t.Fatal("adopted a conflicting migration")
	}
}

func TestInstallPackageConflict(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"install", "job", "cable"}, {"install", "--sqlite", "job", "cable"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			dir := t.TempDir()
			const name = "001_create_cable.sql"
			if err := os.WriteFile(filepath.Join(dir, name), []byte("SELECT 1;"), 0600); err != nil {
				t.Fatal(err)
			}
			before := migrationContents(t, dir)
			if err := generate(dir, args); err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("expected cable conflict, got %v", err)
			}
			if after := migrationContents(t, dir); !maps.Equal(before, after) {
				t.Fatalf("cable conflict changed the history from %d to %d files", len(before), len(after))
			}
		})
	}
}

func TestStoreInstall(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"install", "mailbox"}, []string{"CREATE TABLE grail_mailbox.inbound_emails", "inbound_emails(processed_at, id)"}},
		{[]string{"install", "cable"}, []string{"CREATE SCHEMA grail_cable", "CREATE FUNCTION grail_cable.broadcast"}},
		{[]string{"install", "--sqlite", "mailbox"}, []string{"CREATE TABLE grail_mailbox_inbound_emails"}},
		{[]string{"install", "--sqlite", "job"}, []string{"CREATE TABLE grail_jobs_pending", "CREATE TABLE grail_jobs_pauses", "CREATE TABLE grail_jobs_clears", "CREATE INDEX grail_jobs_priority", "CREATE TRIGGER grail_jobs_admit", "ADD COLUMN retry_counts", "CREATE TABLE grail_jobs_recurring_tasks", "CREATE TABLE grail_jobs_batches", "ADD COLUMN continuation", "ADD COLUMN enqueued_at", "ADD COLUMN environment", "CREATE TABLE grail_jobs_processes", "ADD COLUMN dispatcher", "SET capacity=new.capacity", "NOT NULL)<old.capacity", "WHERE key_digest=CASE WHEN new.capacity", "CREATE TABLE grail_jobs_task_successes", "ADD COLUMN registered_at", "CREATE TABLE grail_jobs_effects", "ADD COLUMN start_within_ms", "CREATE TABLE grail_jobs_rates", "CREATE TRIGGER grail_jobs_mark_claimed", "ADD COLUMN started_at", "ADD COLUMN lost_turn", "CREATE TABLE grail_jobs_deliveries", "ADD COLUMN headers TEXT"}},
		{[]string{"install", "--sqlite", "cable"}, []string{"CREATE TRIGGER grail_cable_advance"}},
		{[]string{"install", "cache"}, []string{"CREATE SCHEMA grail_cache", "CREATE TABLE grail_cache.entries", "ADD COLUMN version", "CREATE INDEX entries_age"}},
		{[]string{"install", "--sqlite", "cache"}, []string{"CREATE TABLE grail_cache_entries", "CREATE INDEX grail_cache_age"}},
	} {
		dir := t.TempDir()
		for range 2 {
			if err := generate(dir, tc.args); err != nil {
				t.Fatal(err)
			}
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != len(tc.want) {
			t.Fatal(entries, err)
		}
		for i, want := range tc.want {
			sql, err := readSource(dir, entries[i].Name())
			if err != nil || !strings.Contains(string(sql), want) {
				t.Fatal(string(sql), err)
			}
		}
	}
}

func TestSQLiteStoreRecords(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	app := cli{dir: dir}
	migDir := filepath.Join(dir, "db/migrate")
	if err := os.MkdirAll(migDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(migDir, "001_products.sql"), []byte("CREATE TABLE products(id INTEGER PRIMARY KEY);"), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := generate(migDir, []string{"install", "--sqlite", "cache", "cable", "job", "mailbox"}); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "app.sqlite")
	r := migrate.Runner{SQLitePath: path, Sources: []fs.FS{os.DirFS(migDir)}}
	if err := r.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, explicit := range []bool{false, true} {
		if explicit {
			cfg := `{"records":[{"package":"domain","output":"domain/records.gen.go","tables":["products","grail_cache_entries"]}]}`
			if err := os.WriteFile(filepath.Join(dir, "grail.json"), []byte(cfg), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := app.sqliteRecords(t.Context(), path, "db:generate", false); err != nil {
			t.Fatal(err)
		}
		src, err := readSource(dir, "domain/records.gen.go")
		if err != nil {
			t.Fatal(err)
		}
		s := string(src)
		if !strings.Contains(s, "type Product struct") || strings.Contains(s, "GrailMailbox") || strings.Contains(s, "GrailJobs") || strings.Contains(s, "GrailCable") || strings.Contains(s, "GrailCacheCounter") || strings.Contains(s, "GrailCacheEntry") != explicit {
			t.Fatal(s)
		}
	}
}

func TestJobReinstall(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../examples/store/db/migrate")); err != nil {
		t.Fatal(err)
	}
	if paths, err := migrate.Copy(dir, "job", job.Migrations()); err != nil || len(paths) != 0 {
		t.Fatal(paths, err)
	}
}

// Campfire's launcher selects SQLite. Inventory passes the flag explicitly.
// Neither command should change the application's interleaved history.
func TestSQLiteReinstall(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"campfire", "sqlite"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			app := cli{dir: t.TempDir(), env: map[string]string{"GRAIL_SQLITE_PATH": ""}}
			dir := app.path("db/migrate")
			if err := os.CopyFS(dir, os.DirFS("../../examples/"+name+"/db/migrate")); err != nil {
				t.Fatal(err)
			}
			args := []string{"generate", "install"}
			if name == "campfire" {
				app.env["GRAIL_SQLITE_PATH"] = "db/development.sqlite3"
			} else {
				args = append(args, "--sqlite")
			}
			before := migrationContents(t, dir)
			if err := app.run(t.Context(), append(args, "job", "cable")); err != nil {
				t.Fatal(err)
			}
			if !maps.Equal(before, migrationContents(t, dir)) {
				t.Fatal("reinstall changed the migration history")
			}
		})
	}
}

func migrationContents(t *testing.T, dir string) map[string]string {
	t.Helper()
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	contents := make(map[string]string, len(files))
	for _, file := range files {
		body, err := readSource(dir, file.Name())
		if err != nil {
			t.Fatal(err)
		}
		contents[file.Name()] = string(body)
	}
	return contents
}

// Leave one slot too few, then let exactly one more timestamp become
// valid. A locally edited scoped migration needs no new slot.
func TestPackageInstallTimestampLimit(t *testing.T) {
	t.Parallel()
	t.Run("single", func(t *testing.T) { checkInstallLimit(t, []string{"install", "cache"}, 0) })
	t.Run("multiple", func(t *testing.T) {
		files, err := fs.Glob(job.Migrations(), "*.sql")
		if err != nil || len(files) == 0 {
			t.Fatal(files, err)
		}
		capture, err := fs.Glob(deliveries.Migrations(), "*.sql")
		if err != nil {
			t.Fatal(err)
		}
		checkInstallLimit(t, []string{"install", "job", "cache"}, len(files)+len(capture))
	})
}

func checkInstallLimit(t *testing.T, args []string, extra int) {
	dir := t.TempDir()
	files, err := fs.Glob(cache.Migrations(), "*.sql")
	if err != nil || len(files) < 2 {
		t.Fatal(files, err)
	}
	total := len(files) + extra
	synctest.Test(t, func(t *testing.T) {
		last := time.Now().UTC().Add(24*time.Hour - time.Duration(total-1)*time.Second)
		path := filepath.Join(dir, last.Format("20060102150405")+"_create_counters.cache.sql")
		const local = "-- local change"
		if err := os.WriteFile(path, []byte(local), 0600); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := generate(dir, args); err == nil {
				t.Error("installed a migration at the discovery cutoff")
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
				t.Fatalf("partial installation: %d files, %v", len(entries), err)
			}
			time.Sleep(500 * time.Millisecond)
		}
		for range 2 {
			if err := generate(dir, args); err != nil {
				t.Fatal(err)
			}
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != total {
			t.Fatal(len(entries), err)
		}
		if body, err := readSource(dir, filepath.Base(path)); err != nil || string(body) != local {
			t.Fatal(string(body), err)
		}
	})
}

func BenchmarkJobReinstall(b *testing.B) {
	b.Run("postgres", func(b *testing.B) {
		benchmarkJobReinstall(b, "../../examples/store/db/migrate", job.Migrations())
	})
	b.Run("sqlite", func(b *testing.B) {
		benchmarkJobReinstall(b, "../../examples/campfire/db/migrate", job.SQLiteMigrations())
	})
}

func benchmarkJobReinstall(b *testing.B, path string, src fs.FS) {
	dir := b.TempDir()
	if err := os.CopyFS(dir, os.DirFS(path)); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if paths, err := migrate.Copy(dir, "job", src); err != nil || len(paths) != 0 {
			b.Fatal(paths, err)
		}
	}
}
