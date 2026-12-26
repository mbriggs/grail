package mcp

import (
	"io/fs"

	"github.com/mbriggs/grail/internal/mcpdb"
)

// Migrations creates the PostgreSQL table, in the schema grail_mcp.
func Migrations() fs.FS { return mcpdb.Postgres() }

// SQLiteMigrations creates the SQLite table, whose name starts with grail_mcp_.
func SQLiteMigrations() fs.FS { return mcpdb.SQLite() }
