package recordgen

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mbriggs/grail/schema"
)

func (g *generator) collectionColumn(c schema.Column, tag, typ string) (string, string) {
	native := g.backend.column(c)
	args := tag + "," + typ
	switch {
	case native.textColumn == "SQLiteText":
		return "arel.SQLiteStringField[" + tag + "]", fmt.Sprintf("arel.BindSQLiteText[%s](%q)", tag, c.Name)
	case !c.Array && native.textColumn != "":
		return "arel.StringField[" + tag + "]", fmt.Sprintf("arel.BindText[%s](%q)", tag, c.Name)
	case native.date && g.backend.runtime() == "sqlite":
		return "arel.OrderedField[" + args + "]", fmt.Sprintf("arel.BindSQLiteDate[%s](%q)", tag, c.Name)
	case !c.Array && native.sum != "":
		if native.average == "pgtype.Numeric" {
			g.imports[importPaths["pgtype"]] = true
		}
		args += "," + native.sum + "," + native.average
		return "arel.NumberField[" + args + "]", fmt.Sprintf("arel.BindNumber[%s](%q)", args, c.Name)
	case !c.Array && native.ordered:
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
	view := t.Kind != "" && t.Kind != "table"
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
		fmt.Fprintf(&g.body, "BatchKeys:batches%[1]s.Keys,Cursors:batches%[1]s.Columns,\n", model)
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
	for _, op := range []string{"Insert", "Upsert"} {
		fmt.Fprintf(&g.body, "func (ops%s) %sAll(ctx context.Context,db %s.DB,rows []record.Row[%s],opts record.%sOptions[%s])([]%s,error){return store%s.%sAll(ctx,db,rows,opts)}\n", model, op, runtime, model, op, model, model, model, op)
	}
	return g.keyedWrites(t, model, policy)
}

// Cursor reads are useful only when the table has an unconditional unique
// key. Compact collections do not use the separate exclusion identity map.
func (g *generator) collectionCursors(t schema.Table, model string) {
	fmt.Fprintln(&g.body, "BatchKeys:[]record.BatchKey{")
	g.batchKeys(t)
	fmt.Fprintln(&g.body, "},")
	if len(t.PrimaryKey) == 0 && !slices.ContainsFunc(t.Indexes, batchIndex) {
		return
	}
	fmt.Fprintf(&g.body, "Cursors:map[string]func(*%s)any{\n", model)
	for _, c := range t.Columns {
		if !c.Nullable && !c.Array && g.backend.column(c).cursor {
			g.batchColumn(model, c)
		}
	}
	fmt.Fprintln(&g.body, "},")
}
