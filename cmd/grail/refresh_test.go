package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A server keeps running after Grail is updated. It must not write records with the
// generator that it was built with.
func TestRefreshAfterUpdate(t *testing.T) {
	t.Parallel()
	app, write, read := queryApp(t)
	app.env = map[string]string{"GRAIL_ENV": "development", "GOFLAGS": "-mod=mod", "GOWORK": "off"}
	write("-- name: lookupLabel :one\nSELECT name FROM items")
	if tool := app.newerTool(t.Context()); tool != "" {
		t.Fatal("an app without the tool found one", tool)
	}
	updated := func(body string) {
		t.Helper()
		for name, text := range map[string]string{
			"go.mod":        "module shop\n\ngo 1.26\n\ntool shop/grail\n",
			"grail/main.go": "package main\n\nimport \"os\"\n\nfunc main() { " + body + " }\n",
		} {
			if err := os.MkdirAll(filepath.Dir(app.path(name)), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(app.path(name), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// This server can't tell that the newer format is up to date, so it says to restart.
	updated(`if os.WriteFile("store/records.gen.go", []byte("newer "+os.Args[1]), 0o600) != nil { os.Exit(1) }`)
	if err := app.refreshQueries(t.Context()); !errors.Is(err, errOldServer) || read() != "newer db:generate" {
		t.Fatal("the old generator ran", err, read())
	}
	updated("os.Exit(3)")
	if err := app.refreshQueries(t.Context()); err == nil || !strings.Contains(err.Error(), "exit status 3") || read() != "newer db:generate" {
		t.Fatal("hid the generator's failure", err)
	}
	if exe, err := os.Executable(); err != nil || !sameFile(exe, exe) || sameFile(exe, app.path("go.mod")) || sameFile("missing", exe) {
		t.Fatal("compared the wrong files", err)
	}
}
