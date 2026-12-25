package queryfiles

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestRead(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"queries.sql", "artists.queries.sql", "artists.sql", "myqueries.sql", "fixture.sql"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "old.queries.sql"), 0o700); err != nil {
		t.Fatal(err)
	}
	files, err := Read(dir)
	if err != nil || len(files) != 2 || files[0] != (File{"artists.queries.sql", "artists.queries.sql"}) || files[1].Name != Default {
		t.Fatal(files, err)
	}
	if files, err = Read(filepath.Join(dir, "missing")); err != nil || files != nil {
		t.Fatal(files, err)
	}
	if _, err = Read(filepath.Join(dir, "artists.sql")); err == nil {
		t.Fatal("read a file as a directory")
	}
}

func TestDigest(t *testing.T) {
	alone := []File{{Default, "SELECT 1"}}
	if got := Digest(alone); got != fmt.Sprintf("%x", sha256.Sum256([]byte("SELECT 1"))) {
		t.Fatal("generated files of existing applications look stale", got)
	}
	if Digest(nil) != "" || Digest([]File{{Default, ""}, {"a.queries.sql", ""}}) != "" {
		t.Fatal("stamped empty files")
	}
	listed := []File{{"a.queries.sql", "SELECT 1"}, {Default, "SELECT 2"}, {"z.queries.sql", "SELECT 3"}}
	generated := []File{listed[1], listed[0], listed[2]}
	if Digest(listed) != Digest(generated) || listed[0].Name != "a.queries.sql" {
		t.Fatal("the linter and the generator disagree")
	}
	seen := map[string]bool{Digest(alone): true}
	for _, files := range [][]File{
		{{"a.queries.sql", "SELECT 1"}},
		{{"a.queries.sql", "SELECT 1"}, {Default, "SELECT 2"}},
		{{"a.queries.sql", "SELECT 2"}, {Default, "SELECT 1"}},
		{{"a.queries.sql", "SELECT 1SELECT 2"}, {Default, "x"}},
	} {
		if d := Digest(files); seen[d] {
			t.Fatal("missed a change", files)
		} else {
			seen[d] = true
		}
	}
}
