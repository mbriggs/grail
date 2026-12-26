package mcpdb_test

import (
	"io/fs"
	"testing"

	"github.com/mbriggs/grail/internal/mcpdb"
)

func TestMigrations(t *testing.T) {
	t.Parallel()
	for name, files := range map[string]fs.FS{"postgres": mcpdb.Postgres(), "sqlite": mcpdb.SQLite()} {
		if list, err := fs.Glob(files, "*.sql"); err != nil || len(list) == 0 {
			t.Error(name, list, err)
		}
	}
}
