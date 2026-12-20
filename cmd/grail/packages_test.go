package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInvalidOwnership(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	app := cli{dir: dir}
	for _, targets := range []string{
		`{"package":"other","package":"shop","output":"shop/records.gen.go"}`,
		`{"package":"shop","output":"../shop/records.gen.go"}`,
		`{"package":"shop","output":"shop/records.gen.go","table":["products"]}`,
		`{"package":"shop","output":"shop/records.gen.go"},{"package":"people","output":"people/records.gen.go"}`,
		`{"package":"shop","output":"shop/records.gen.go","tables":["products"]},{"package":"people","output":"people/records.gen.go","tables":["products"]}`,
		`{"package":"shop","output":"shop/records.gen.go","tables":["products"]},{"package":"people","output":"shop/other.gen.go"}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, "grail.json"), []byte(`{"records":[`+targets+`]}`), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := app.readPackages(); err == nil {
			t.Errorf("accepted conflicting configuration %s", targets)
		}
	}
}
