package migrate_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
)

func TestMigrationBoundaries(t *testing.T) {
	t.Parallel()
	runCase := testcases.Expect(t, 2)
	const header = "-- copied migration\n---- tern: disable-tx ----\n"
	runCase("sqlite", func(t *testing.T) {
		files := fstest.MapFS{"1_bad.sql": sql(header + "INSERT INTO missing VALUES (1)")}
		r := sqliteRunner(t, files)
		if err := r.Migrate(t.Context()); err == nil {
			t.Fatal("accepted missing table")
		}
		if n := sqliteInt(t, r, "SELECT count(*) FROM sqlite_schema WHERE name IN ('schema_migrations','grail_metadata')"); n != 0 {
			t.Fatal("initialized after failure", n)
		}
		files["1_bad.sql"] = sql(header + "VACUUM")
		must(t, r.Migrate(t.Context()))
		must(t, r.Check(t.Context()))
	})
	runCase("snapshot", func(t *testing.T) {
		files := fstest.MapFS{"1_view.sql": sql("CREATE VIEW answer AS SELECT 42 AS n -- trailing comment\n;")}
		r := sqliteRunner(t, files)
		must(t, r.Migrate(t.Context()))
		path := filepath.Join(t.TempDir(), "schema.sql")
		must(t, r.Dump(t.Context(), path))
		copy := sqliteRunner(t, files)
		must(t, copy.Load(t.Context(), path))
		if n := sqliteInt(t, copy, "SELECT n FROM answer"); n != 42 {
			t.Fatal(n)
		}
	})
}

func TestCopyLateConflict(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const original = "SELECT 'local'"
	must(t, os.WriteFile(filepath.Join(dir, "1_callbacks.sql"), []byte(original), 0600))
	src := fstest.MapFS{
		"1_jobs.sql":      sql("SELECT 1"),
		"2_callbacks.sql": sql("SELECT 2"),
	}
	paths, err := migrate.Copy(dir, "queue", src)
	if err == nil {
		t.Fatal("accepted a conflicting unscoped migration")
	}
	entries, err := os.ReadDir(dir)
	must(t, err)
	if len(paths) != 0 || len(entries) != 1 {
		t.Fatalf("partial install: %v, %v", paths, entries)
	}
	data, err := fs.ReadFile(os.DirFS(dir), "1_callbacks.sql")
	must(t, err)
	if string(data) != original {
		t.Fatal("overwrote local SQL")
	}
}

func TestCopyPackages(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	blog := migrate.Package{Scope: "blog", Source: fstest.MapFS{"1_posts.sql": sql("SELECT 1")}}
	chat := migrate.Package{Scope: "chat", Source: fstest.MapFS{"1_rooms.sql": sql("SELECT 2")}}
	conflict := migrate.Package{Scope: "other", Source: blog.Source}
	if _, err := migrate.CopyPackages(dir, blog, chat, conflict); err == nil {
		t.Fatal("two incoming scopes claimed posts")
	}
	entries, err := os.ReadDir(dir)
	must(t, err)
	if len(entries) != 0 {
		t.Fatal(entries)
	}
	paths, err := migrate.CopyPackages(dir, chat, blog, chat)
	must(t, err)
	if len(paths) != 2 || paths[0] >= paths[1] || !strings.HasSuffix(paths[0], "_rooms.chat.sql") || !strings.HasSuffix(paths[1], "_posts.blog.sql") {
		t.Fatal(paths)
	}
}

func TestCopyScopedHistory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := fstest.MapFS{"1_posts.sql": sql("SELECT 1")}
	for _, invalid := range []string{"", "../other", "blog.posts", "Bad"} {
		if _, err := migrate.Copy(dir, invalid, src); err == nil {
			t.Errorf("accepted scope %q", invalid)
		}
		if _, err := migrate.Create(dir, invalid, "SELECT 1", ""); err == nil {
			t.Errorf("accepted name %q", invalid)
		}
	}
	paths, err := migrate.Copy(dir, "blog", src)
	must(t, err)
	if len(paths) != 1 {
		t.Fatal(paths)
	}
	if _, copyErr := migrate.Copy(dir, "other", src); copyErr == nil {
		t.Fatal("another scope claimed posts")
	}
	if _, createErr := migrate.Create(dir, "posts", "SELECT 1", ""); createErr == nil {
		t.Fatal("local migration claimed posts")
	}
	src["1_posts.sql"] = sql("SELECT 2")
	src["2_notes.sql"] = sql("SELECT 3")
	src["3_comments.sql"] = sql("SELECT 4")
	newPaths, err := migrate.Copy(dir, "blog", src)
	must(t, err)
	if len(newPaths) != 2 || paths[0] >= newPaths[0] || newPaths[0] >= newPaths[1] {
		t.Fatal(paths, newPaths)
	}
	for i, path := range append(paths, newPaths...) {
		data, err := fs.ReadFile(os.DirFS(filepath.Dir(path)), filepath.Base(path))
		must(t, err)
		if string(data) != fmt.Sprintf("-- From blog (%d)\nSELECT %d", i+1, []int{1, 3, 4}[i]) {
			t.Fatalf("%s: %q", path, data)
		}
	}
}

func TestCreateTimestampLimit(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(500 * time.Millisecond)
		last := time.Now().UTC().Add(24*time.Hour - time.Second)
		must(t, os.WriteFile(filepath.Join(dir, last.Format("20060102150405")+"_last.sql"), []byte("SELECT 1"), 0600))
		if _, err := migrate.Create(dir, "next", "SELECT 2", ""); err == nil {
			t.Fatal("created an undiscoverable migration")
		}
		time.Sleep(500 * time.Millisecond)
		_, err := migrate.Create(dir, "next", "SELECT 2", "")
		must(t, err)
	})
}

func TestRepeatedRevert(t *testing.T) {
	for _, marker := range []string{"---- grail: sqlite-rebuild ----", "---- tern: disable-tx ----"} {
		dir := t.TempDir()
		up := marker + "\nCREATE TABLE items(id INTEGER PRIMARY KEY);"
		down := marker + "\nDROP TABLE items;"
		must(t, os.WriteFile(filepath.Join(dir, "1_items.sql"), []byte(up+split+down), 0600))
		path, err := migrate.Revert(dir, 1, 1)
		if err != nil {
			t.Error(err)
			continue
		}
		reverted, err := fs.ReadFile(os.DirFS(filepath.Dir(path)), filepath.Base(path))
		must(t, err)
		if strings.Count(string(reverted), marker) != 2 || strings.Count(string(reverted), "DROP TABLE items") != 1 || strings.Count(string(reverted), "CREATE TABLE items") != 1 {
			t.Fatal(string(reverted))
		}
	}
}
