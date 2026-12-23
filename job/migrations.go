package job

import (
	"embed"
	"io/fs"

	"github.com/mbriggs/grail/internal/assert"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Migrations returns the versioned PostgreSQL installation scripts.
func Migrations() fs.FS { return scripts(migrations, "migrations") }

//go:embed migrations/sqlite/*.sql
var sqliteMigrations embed.FS

// SQLiteMigrations returns the versioned SQLite installation scripts.
// The CLI also installs local mail capture.
func SQLiteMigrations() fs.FS { return scripts(sqliteMigrations, "migrations/sqlite") }

func scripts(files embed.FS, dir string) fs.FS {
	sub, err := fs.Sub(files, dir)
	assert.That(err == nil, "embedded migration directory is missing")
	return sub
}
