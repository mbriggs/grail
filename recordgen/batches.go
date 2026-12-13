package recordgen

import (
	"fmt"
	"slices"

	"grail/schema"
)

// Batch readers are separate from the row so no cursor state is carried in
// each scanned record. A unique index must prove uniqueness for every page.
func (g *generator) batchSchema(t schema.Table, model string) {
	g.imports["grail/record"] = true
	fmt.Fprintf(&g.body, "var batches%s = record.BatchSchema[%s]{Keys:[]record.BatchKey{\n", model, model)
	primaryIndex := false
	for _, idx := range t.Indexes {
		primaryIndex = primaryIndex || idx.Primary
		if !idx.Valid || !idx.Unique || idx.Partial || idx.Predicate != "" || idx.NonstandardOrder || len(idx.Columns) == 0 || slices.Contains(idx.Columns, "") {
			continue
		}
		fmt.Fprintf(&g.body, "{Columns:%#v,", idx.Columns)
		if idx.Primary {
			fmt.Fprint(&g.body, "Primary:true,")
		}
		if len(idx.Collations) > 0 {
			fmt.Fprintf(&g.body, "Collations:%#v,", idx.Collations)
		}
		fmt.Fprintln(&g.body, "},")
	}
	// SQLite INTEGER PRIMARY KEY aliases rowid without a separate index.
	if !primaryIndex && len(t.PrimaryKey) > 0 {
		fmt.Fprintf(&g.body, "{Columns:%#v,Primary:true},\n", t.PrimaryKey)
	}
	fmt.Fprintf(&g.body, "},Columns:map[string]func(*%s)any{\n", model)
	var identity []string
	for _, c := range t.Columns {
		if c.Nullable {
			continue
		}
		native := g.backend.column(c)
		if c.Array || !native.cursor {
			if native.identity && slices.Contains(t.PrimaryKey, c.Name) {
				identity = append(identity, c.Name)
			}
			continue
		}
		if native.scalar == "pgtype.Numeric" {
			// Numeric's coefficient is a mutable pointer shared by a value copy.
			g.imports["math/big"] = true
			fmt.Fprintf(&g.body, "%q:func(row *%s)any{v:=row.%s;if v.Int!=nil{v.Int=new(big.Int).Set(v.Int)};return v},\n", c.Name, model, GoName(c.Name))
			continue
		}
		fmt.Fprintf(&g.body, "%q:func(row *%s)any{return row.%s},\n", c.Name, model, GoName(c.Name))
	}
	if len(identity) > 0 {
		fmt.Fprintf(&g.body, "},IdentityColumns:map[string]func(*%s)any{\n", model)
		for _, name := range identity {
			fmt.Fprintf(&g.body, "%q:func(row *%s)any{return row.%s},\n", name, model, GoName(name))
		}
	}
	fmt.Fprintln(&g.body, "}}")
}
