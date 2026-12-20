package deliveries

import (
	"embed"
	"io/fs"
)

//go:embed migrations/*/*.sql
var scripts embed.FS

// Migrations upgrades the original PostgreSQL job baseline for mail capture.
func Migrations() fs.FS { return migrations("postgres") }

// SQLiteMigrations installs the SQLite capture table.
func SQLiteMigrations() fs.FS { return migrations("sqlite") }

func migrations(engine string) fs.FS {
	files, err := fs.Sub(scripts, "migrations/"+engine)
	if err != nil {
		panic(err)
	}
	return files
}
