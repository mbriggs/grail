// Package mcpdb holds the migrations of grail/mcp. The command installs them, and an
// application without agents shouldn't need the MCP SDK to run the command.
package mcpdb

import (
	"embed"
	"io/fs"
)

//go:embed migrations/*/*.sql
var scripts embed.FS

// Postgres creates the table, in the schema grail_mcp.
func Postgres() fs.FS { return migrations("postgres") }

// SQLite creates the table, whose name starts with grail_mcp_.
func SQLite() fs.FS { return migrations("sqlite") }

func migrations(engine string) fs.FS {
	files, err := fs.Sub(scripts, "migrations/"+engine)
	if err != nil {
		panic(err)
	}
	return files
}
