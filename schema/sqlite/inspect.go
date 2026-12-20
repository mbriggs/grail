// Package sqlite reads the main SQLite catalog into Grail schema metadata.
package sqlite

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/internal/sqlrow"
	"github.com/mbriggs/grail/schema"
	_ "modernc.org/sqlite"
)

//go:embed catalog.sql
var catalog string

// Inspect accepts an open database, connection or transaction, including in-memory files.
func Inspect(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) ([]schema.Table, error) {
	var data []byte
	if err := sqlrow.Scan(ctx, db, catalog, nil, &data); err != nil {
		return nil, err
	}
	return decode(data)
}

// InspectFile opens the literal filename read-only using the embedded driver.
func InspectFile(ctx context.Context, path string) (tables []schema.Table, err error) {
	db, err := sqlitefile.Open(path, true)
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&err, db.Close()) }()
	return Inspect(ctx, db)
}

type table struct {
	Name, Kind, Definition string
	Columns                []struct {
		Name, SQLType, Default     string
		Required, Position, Hidden int
	}
	Indexes []struct {
		Name, Definition, Origin string
		Columns, Collations      []string
		IsUnique, Partial        int
	}
	References []struct {
		Target, Local, Remote, OnDelete, OnUpdate string
		ID                                        int
	}
	Strict, WithoutRowID int
}

func decode(data []byte) ([]schema.Table, error) {
	var raw []table
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("SQLite catalog: %w", err)
	}
	tables := make([]schema.Table, len(raw))
	for i, r := range raw {
		tables[i] = r.describe()
	}
	byName := make(map[string]*schema.Table, len(tables))
	for i := range tables {
		byName[identifier(tables[i].Name)] = &tables[i]
	}
	for i, r := range raw {
		t := &tables[i]
		last := -1
		for _, ref := range r.References {
			if last != ref.ID {
				last = ref.ID
				t.ForeignKeys = append(t.ForeignKeys, schema.ForeignKey{ReferencedTable: ref.Target, OnDelete: ref.OnDelete, OnUpdate: ref.OnUpdate})
			}
			f := &t.ForeignKeys[len(t.ForeignKeys)-1]
			f.Columns = append(f.Columns, ref.Local)
			f.ReferencedColumns = append(f.ReferencedColumns, ref.Remote)
		}
		resolveReferences(t, byName)
	}
	return tables, nil
}

// SQLite folds ASCII identifiers. REFERENCES may retain the spelling in the
// declaration, while generated key accessors use the actual column name.
func identifier(name string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, name)
}

func (r table) describe() schema.Table {
	var t schema.Table
	t.Engine = schema.SQLite
	t.Name, t.Kind = r.Name, r.Kind
	t.Definition, t.Strict, t.WithoutRowID = r.Definition, r.Strict == 1, r.WithoutRowID == 1
	hasPKIndex := false
	for _, idx := range r.Indexes {
		primary := idx.Origin == "pk"
		hasPKIndex = hasPKIndex || primary
		index := schema.Index{Name: idx.Name, Method: "btree", Definition: idx.Definition, Primary: primary, Unique: idx.IsUnique == 1, Valid: true, Partial: idx.Partial == 1, Columns: idx.Columns, Collations: idx.Collations, Keys: slices.Clone(idx.Columns)}
		indexTarget(&index)
		t.Indexes = append(t.Indexes, index)
	}
	for _, c := range r.Columns {
		if c.Position > 0 {
			for len(t.PrimaryKey) < c.Position {
				t.PrimaryKey = append(t.PrimaryKey, "")
			}
			t.PrimaryKey[c.Position-1] = c.Name
		}
	}
	for _, c := range r.Columns {
		typ := strings.ToUpper(strings.TrimSpace(c.SQLType))
		col := schema.Column{Name: c.Name, SQLType: c.SQLType, DeclaredType: c.SQLType, Type: typ, Nullable: c.Required == 0, Default: c.Default}
		// INTEGER PRIMARY KEY DESC and WITHOUT ROWID tables have a separate PK index.
		if c.Position == 1 && len(t.PrimaryKey) == 1 && typ == "INTEGER" && !hasPKIndex {
			col.Identity = "by default"
			col.Nullable = false
		}
		switch c.Hidden {
		case 2:
			col.Generated = "virtual"
		case 3:
			col.Generated = "stored"
		}
		t.Columns = append(t.Columns, col)
	}
	return t
}

func resolveReferences(t *schema.Table, byName map[string]*schema.Table) {
	for j := range t.ForeignKeys {
		f := &t.ForeignKeys[j]
		parent := byName[identifier(f.ReferencedTable)]
		if parent == nil {
			continue
		}
		f.ReferencedTable = parent.Name
		if f.ReferencedColumns[0] == "" && len(parent.PrimaryKey) == len(f.Columns) {
			f.ReferencedColumns = slices.Clone(parent.PrimaryKey)
		}
		for i, name := range f.ReferencedColumns {
			for _, col := range parent.Columns {
				if identifier(name) == identifier(col.Name) {
					f.ReferencedColumns[i] = col.Name
					break
				}
			}
		}
	}
}
