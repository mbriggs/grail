package oauth

import (
	"embed"
	"io/fs"
)

//go:embed migrations/*/*.sql
var scripts embed.FS

// Migrations creates the PostgreSQL tables, in the schema grail_oauth.
func Migrations() fs.FS { return migrations("postgres") }

// SQLiteMigrations creates the SQLite tables, whose names start with grail_oauth_.
func SQLiteMigrations() fs.FS { return migrations("sqlite") }

func migrations(engine string) fs.FS {
	files, err := fs.Sub(scripts, "migrations/"+engine)
	if err != nil {
		panic(err)
	}
	return files
}
