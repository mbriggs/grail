package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"grail/cache"
	"grail/job"
	"grail/migrate"
)

func TestInstall(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	original, err := fs.ReadFile(job.Migrations(), "001_create_jobs.sql")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "001_create_jobs.sql")
	if err := os.WriteFile(path, original, 0644); err != nil {
		t.Fatal(err)
	}
	expected := 0
	for _, src := range []fs.FS{job.Migrations(), cache.Migrations()} {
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
	if err := os.WriteFile(path, []byte("SELECT 1;"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := generate(dir, []string{"install", "job"}); err == nil {
		t.Fatal("adopted a conflicting migration")
	}
}

func TestStoreInstall(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"install", "cable"}, []string{"CREATE SCHEMA grail_cable", "CREATE FUNCTION grail_cable.broadcast"}},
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
			sql, err := os.ReadFile(filepath.Join(dir, entries[i].Name()))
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
	if err := os.MkdirAll(migDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(migDir, "001_products.sql"), []byte("CREATE TABLE products(id INTEGER PRIMARY KEY);"), 0644); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := generate(migDir, []string{"install", "--sqlite", "cache", "cable"}); err != nil {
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
			if err := os.WriteFile(filepath.Join(dir, "grail.json"), []byte(cfg), 0644); err != nil {
				t.Fatal(err)
			}
		}
		if err := app.sqliteRecords(t.Context(), path, "db:generate", false); err != nil {
			t.Fatal(err)
		}
		src, err := os.ReadFile(filepath.Join(dir, "domain/records.gen.go"))
		if err != nil {
			t.Fatal(err)
		}
		s := string(src)
		if !strings.Contains(s, "type Product struct") || strings.Contains(s, "GrailCable") || strings.Contains(s, "GrailCacheCounter") || strings.Contains(s, "GrailCacheEntry") != explicit {
			t.Fatal(s)
		}
	}
}

func TestJobReinstall(t *testing.T) {
	for _, app := range []string{"store", "campfire"} {
		t.Run(app, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if err := os.CopyFS(dir, os.DirFS("../../examples/"+app+"/db/migrate")); err != nil {
				t.Fatal(err)
			}
			if paths, err := migrate.Copy(dir, "job", job.Migrations()); err != nil || len(paths) != 0 {
				t.Fatal(paths, err)
			}
		})
	}
}

func BenchmarkJobReinstall(b *testing.B) {
	dir := b.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../examples/campfire/db/migrate")); err != nil {
		b.Fatal(err)
	}
	src := job.Migrations()
	b.ReportAllocs()
	for b.Loop() {
		if paths, err := migrate.Copy(dir, "job", src); err != nil || len(paths) != 0 {
			b.Fatal(paths, err)
		}
	}
}
