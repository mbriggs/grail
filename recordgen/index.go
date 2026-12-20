package recordgen

import (
	"fmt"

	"github.com/mbriggs/grail/schema"
)

// Keep lookup data on the store so records and relation copies stay small.
func (g *generator) uniqueIndexes(t schema.Table) {
	started := false
	for _, idx := range t.Indexes {
		if !idx.Valid || !idx.Unique || idx.Deferrable || idx.Name == "" || idx.ConflictTarget == "" && idx.Constraint == "" {
			continue
		}
		if !started {
			if g.compact {
				g.body.WriteString("Indexes:[]record.UniqueIndex{\n")
			} else {
				g.body.WriteString(".WithUniqueIndexes(\n")
			}
			started = true
		}
		fmt.Fprintf(&g.body, "record.UniqueIndex{Name:%q, Columns:%#v,", idx.Name, idx.Columns)
		if idx.Constraint != "" {
			fmt.Fprintf(&g.body, "Constraint:%q", idx.Constraint)
		} else {
			g.imports["github.com/mbriggs/grail/arel"] = true
			dialect := "PostgreSQL"
			if t.Engine == schema.SQLite {
				dialect = "SQLite"
			}
			fmt.Fprintf(&g.body, "Dialect:arel.%s,TargetSQL:%q", dialect, idx.ConflictTarget)
		}
		g.body.WriteString("},\n")
	}
	if started {
		if g.compact {
			g.body.WriteString("},\n")
		} else {
			g.body.WriteString(")")
		}
	}
}
