package webtest

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// Files returns the web directory of the nearest Go module. Controller
// tests can load the application's views and assets from any subpackage.
// Call it before changing to a directory outside the application.
func Files(t testing.TB) fs.FS {
	t.Helper()
	start, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for dir := start; ; dir = filepath.Dir(dir) {
		_, err := os.Stat(filepath.Join(dir, "go.mod"))
		if err == nil {
			return os.DirFS(filepath.Join(dir, "web"))
		}
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		if filepath.Dir(dir) == dir {
			t.Fatalf("webtest: no go.mod in %s or its parents", start)
		}
	}
}
