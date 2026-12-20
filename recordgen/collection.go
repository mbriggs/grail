package recordgen

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mbriggs/grail/schema"
)

func richColumn(c schema.Column) bool {
	return c.TypeSchema == "pg_catalog" && (c.Type == "interval" || c.Type == "jsonb" || c.Type == "tsvector" || rangeTypes[rangeName(c.Type)].subtype != "")
}

func (g *generator) collectionColumn(c schema.Column, tag, typ string) (string, string) {
	native := g.backend.column(c)
	args := tag + "," + typ
	switch {
	case c.Array:
		elem := scalar(c)
		col := fmt.Sprintf("arel.Array[%s,%s]", tag, elem)
		return col, fmt.Sprintf("%s{Column:%q}", col, c.Name)
	case richColumn(c):
		return g.catalogColumn(c, tag, typ, rangeTypes[rangeName(c.Type)].subtype)
	case native.textColumn == "SQLiteText":
		return "arel.SQLiteStringField[" + tag + "]", fmt.Sprintf("arel.BindSQLiteText[%s](%q)", tag, c.Name)
	case native.textColumn != "":
		return "arel.StringField[" + tag + "]", fmt.Sprintf("arel.BindText[%s](%q)", tag, c.Name)
	case native.date && g.backend.runtime() == "sqlite":
		return "arel.OrderedField[" + args + "]", fmt.Sprintf("arel.BindSQLiteDate[%s](%q)", tag, c.Name)
	case native.sum != "":
		if native.average == "pgtype.Numeric" {
			g.imports[importPaths["pgtype"]] = true
		}
		args += "," + native.sum + "," + native.average
		return "arel.NumberField[" + args + "]", fmt.Sprintf("arel.BindNumber[%s](%q)", args, c.Name)
	case native.ordered:
		return "arel.OrderedField[" + args + "]", fmt.Sprintf("arel.BindOrdered[%s](%q)", args, c.Name)
	default:
		return "arel.ScalarField[" + args + "]", fmt.Sprintf("arel.BindField[%s](%q)", args, c.Name)
	}
}

func (g *generator) collection(t schema.Table, model, name, fields, values string) error {
	runtime := g.backend.runtime()
	g.imports["github.com/mbriggs/grail/record"] = true
	if runtime == "sqlite" {
		g.imports["github.com/mbriggs/grail/record/sqlite"] = true
	}
	// Only functions need the full record projection. Share the key readers
	// with the table so one function does not duplicate every column closure.
	if len(t.Functions) != 0 {
		g.batchSchema(t, model)
		g.recordColumns(t, model)
	}
	policy := g.writePolicy(t)
	var columns, dest []string
	for _, c := range t.Columns {
		columns = append(columns, c.Name)
		dest = append(dest, "&r."+GoName(c.Name))
	}
	view := !writableTable(t)
	fmt.Fprintf(&g.body, "var store%s=%s.NewTable(%s.Definition[%s]{Schema:%q, Name:%q,Columns:%#v,\n", model, runtime, runtime, model, t.Schema, t.Name, columns)
	fmt.Fprintf(&g.body, "Dest:func(r *%s)[]any{return []any{%s}},\n", model, strings.Join(dest, ","))
	if tracks(t) {
		fmt.Fprintf(&g.body, "Snapshot:snapshot%s,\n", model)
	}
	if view {
		fmt.Fprintln(&g.body, "View:true,")
	} else {
		fmt.Fprintf(&g.body, "Keys:%#v,Writable:%#v,Timestamps:%#v,UpdateOnly:%#v,Dates:%#v,Versioned:%t,\n", t.PrimaryKey, policy.writable, policy.stamps, policy.updateOnly, policy.dates, policy.versionType != "")
		if len(policy.counters) > 0 {
			fmt.Fprintf(&g.body, "Counters:%#v,\n", policy.counters)
		}
		if len(policy.touchable) > 0 {
			fmt.Fprintf(&g.body, "Touchable:%#v,\n", policy.touchable)
		}
		g.uniqueIndexes(t)
		if send := binaryEquality(t); len(send) > 0 {
			fmt.Fprintf(&g.body, "BinaryEquality:%#v,\n", send)
		}
	}
	if len(t.Functions) != 0 {
		fmt.Fprintf(&g.body, "BatchKeys:batches%[1]s.Keys,Cursors:batches%[1]s.Columns,IdentityColumns:batches%[1]s.IdentityColumns,\n", model)
	} else {
		g.collectionCursors(t, model)
	}
	fmt.Fprintln(&g.body, "})")
	fmt.Fprintf(&g.body, "type table%s struct {\n%s.Collection[%s]\n%s}\nvar %s = table%s{Collection:store%s.Collection,\n%s}\n", model, runtime, model, fields, name, model, model, values)
	if view {
		return nil
	}
	g.imports["context"] = true
	g.diff(t, model, name)
	g.newRecord(t, model)
	g.unkeyedWrites(model)
	return g.keyedWrites(t, model, policy)
}

// Only a table with an unconditional unique key can use cursor readers.
func (g *generator) collectionCursors(t schema.Table, model string) {
	fmt.Fprintln(&g.body, "BatchKeys:[]record.BatchKey{")
	g.batchKeys(t)
	if len(t.PrimaryKey) == 0 && !slices.ContainsFunc(t.Indexes, batchIndex) {
		fmt.Fprintln(&g.body, "},")
		return
	}
	g.batchReaders(t, model, "Cursors")
	fmt.Fprintln(&g.body, ",")
}
