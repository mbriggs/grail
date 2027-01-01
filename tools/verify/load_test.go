package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestApplyEdits(t *testing.T) {
	app := t.TempDir()
	path := filepath.Join(app, "routes.go")
	if err := os.WriteFile(path, []byte("one two two"), 0600); err != nil {
		t.Fatal(err)
	}
	type edit = struct{ file, old, new string }
	if err := applyEdits(app, []edit{{"routes.go", "one", "three"}}); err != nil {
		t.Fatal(err)
	}
	for _, old := range []string{"one", "two"} {
		if err := applyEdits(app, []edit{{"routes.go", old, "four"}}); err == nil {
			t.Errorf("edited %q, which isn't there once", old)
		}
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "three two two" { //nolint:gosec // The test's own file.
		t.Fatal(string(got), err)
	}
}
