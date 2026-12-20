package webtest_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/mbriggs/grail/web/webtest"
)

func TestFiles(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "shop")
	for name, dir := range map[string]string{"outer": root, "shop": app} {
		if err := os.MkdirAll(filepath.Join(dir, "web", "views"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+name+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "web", "views", "index.html.grail"), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, pkg := range []string{".", "web", "web/controllers", "web/controllers/users/web"} {
		dir := filepath.Join(app, pkg)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		t.Chdir(dir)
		files := webtest.Files(t)
		t.Chdir(root)
		got, err := fs.ReadFile(files, "views/index.html.grail")
		if err != nil || string(got) != "shop" {
			t.Fatalf("from %s read %q, want shop (error %v)", pkg, got, err)
		}
	}
}
