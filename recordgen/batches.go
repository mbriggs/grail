package recordgen

import (
	"fmt"
	"slices"

	"github.com/mbriggs/grail/schema"
)

// Batch readers are separate from the row so no cursor state is carried in
// each scanned record. A unique index must prove uniqueness for every page.
func (g *generator) batchSchema(t schema.Table, model string) {
	g.imports["github.com/mbriggs/grail/record"] = true
	fmt.Fprintf(&g.body, "var batches%s = record.BatchSchema[%s]{Keys:[]record.BatchKey{\n", model, model)
	g.batchKeys(t)
	g.batchReaders(t, model, "Columns")
	fmt.Fprintln(&g.body, "}")
}

func (g *generator) batchReaders(t schema.Table, model, field string) {
	fmt.Fprintf(&g.body, "},%s:map[string]func(*%s)any{\n", field, model)
	var identity []schema.Column
	for _, c := range t.Columns {
		native := g.backend.column(c)
		if c.Nullable || c.Array || !native.cursor {
			if native.identity && slices.Contains(t.PrimaryKey, c.Name) {
				identity = append(identity, c)
			}
			continue
		}
		g.batchColumn(model, c)
	}
	if len(identity) > 0 {
		fmt.Fprintf(&g.body, "},IdentityColumns:map[string]func(*%s)any{\n", model)
		for _, c := range identity {
			g.batchColumn(model, c)
		}
	}
	fmt.Fprint(&g.body, "}")
}

// An exclusion can survive a change to the source row, just as a batch
// boundary must survive a visitor editing the last row of a page.
func (g *generator) batchColumn(model string, c schema.Column) {
	field := "row." + GoName(c.Name)
	fmt.Fprintf(&g.body, "%q:func(row *%s)any{", c.Name, model)
	if c.Nullable {
		fmt.Fprintf(&g.body, "if %s==nil{return nil};", field)
		if g.pointerField(c) {
			field = "*" + field
		}
	}
	if snapshot := g.snapshotKey(c, "v"); snapshot != "" {
		fmt.Fprintf(&g.body, "v:=%s;%s", field, snapshot)
		field = "v"
	}
	fmt.Fprintf(&g.body, "return %s},\n", keyValue(c, field))
}

func batchIndex(idx schema.Index) bool {
	return idx.Valid && idx.Unique && !idx.Partial && idx.Predicate == "" && len(idx.Columns) > 0 && !slices.Contains(idx.Columns, "")
}

func (g *generator) batchKeys(t schema.Table) {
	primaryIndex := false
	for _, idx := range t.Indexes {
		primaryIndex = primaryIndex || idx.Primary
		if !batchIndex(idx) {
			continue
		}
		// Deferred uniqueness may be violated between statements. Nonstandard
		// index order need not agree with the cursor's comparison operators.
		identityOnly := idx.Deferrable || idx.NonstandardOrder || idx.NonstandardEquality
		if identityOnly && !idx.Primary {
			continue
		}
		fmt.Fprintf(&g.body, "{Columns:%#v,", idx.Columns)
		if idx.Primary {
			fmt.Fprint(&g.body, "Primary:true,")
			if identityOnly {
				fmt.Fprint(&g.body, "IdentityOnly:true,")
			}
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

}
