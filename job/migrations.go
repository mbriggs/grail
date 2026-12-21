//go:build !grail_sqlite

package job

import (
	"embed"
	"io/fs"

	"github.com/mbriggs/grail/internal/assert"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Migrations returns the versioned PostgreSQL installation scripts.
func Migrations() fs.FS {
	files, err := fs.Sub(migrations, "migrations")
	assert.That(err == nil, "embedded migration directory is missing")
	return files
}
