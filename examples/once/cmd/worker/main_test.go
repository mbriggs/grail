package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/migrate"
)

func TestWorkerCheck(t *testing.T) {
	t.Chdir("../..")
	path := filepath.Join(t.TempDir(), "campfire.db")
	runner := migrate.Runner{SQLitePath: path, Sources: []fs.FS{os.DirFS("db/migrate")}}
	if err := runner.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GRAIL_SQLITE_PATH", path)
	t.Setenv("RESET_KEY", "")
	if err := run([]string{"check"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RESET_KEY", strings.Repeat("ad", 32))
	t.Setenv("RESET_OUTBOX", t.TempDir())
	t.Setenv("RESET_FROM", "campfire@example.org")
	t.Setenv("RESET_ORIGIN", "https://campfire.example")
	args := os.Args
	defer func() { os.Args = args }()
	os.Args = []string{args[0], "check"}
	main()
	for _, name := range []string{"RESET_FROM", "RESET_ORIGIN", "RESET_KEY", "RESET_OUTBOX", "GRAIL_SQLITE_PATH"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "invalid")
			if err := run([]string{"check"}); err == nil {
				t.Fatal("accepted invalid configuration")
			}
		})
	}
}
