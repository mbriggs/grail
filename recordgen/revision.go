package recordgen

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mbriggs/grail/schema"
)

func tracks(t schema.Table) bool {
	return len(t.PrimaryKey) > 0 && (t.Kind == "" || t.Kind == "table")
}

func snapshotOption(t schema.Table) string {
	if !tracks(t) {
		return ""
	}
	return ".WithSnapshot(snapshot" + singular(t) + ")"
}

// Snapshots run once on fresh scans, before associations are populated.
// Copy only mutable storage. Strings and other immutable values can share.
func (g *generator) snapshot(t schema.Table, model string) {
	fmt.Fprintf(&g.body, "func snapshot%s(row *%s){ original:=*row\n", model, model)
	for _, c := range t.Columns {
		field := "original." + GoName(c.Name)
		// Save needs computed keys for its WHERE clause. Other computed
		// values belong only to the public row, including for explicit Diff.
		if c.Generated != "" && !slices.Contains(t.PrimaryKey, c.Name) {
			fmt.Fprintf(&g.body, "%s=%s{}.%s\n", field, model, GoName(c.Name))
			continue
		}
		typ := g.backend.column(c).scalar
		if c.Array {
			typ = "[]" + typ
		}
		if g.pointerField(c) {
			fmt.Fprintf(&g.body, "if %s!=nil { v:=*%s\n%s=&v\n", field, field, field)
			g.cloneField(&g.body, "v", typ, 0)
			g.body.WriteString("}\n")
		} else {
			g.cloneField(&g.body, field, typ, 0)
		}
	}
	g.body.WriteString("row.revision=&original\n}\n\n")
	fmt.Fprintf(&g.body, `// Original returns an independent, untracked copy of the loaded revision or draft defaults.
func (ops%[1]s) Original(row %[1]s) (%[1]s, bool) {
 if row.revision == nil {
 return %[1]s{}, false
 }
 baseline := *row.revision
 snapshot%[1]s(&baseline)
 return *baseline.revision, true
}

`, model)
}

// Keys can outlive their input rows in scopes, cursors and deferred writes.
// Reuse the revision copier for mutable fields.
func (g *generator) snapshotKey(c schema.Column, field string) string {
	typ := g.backend.column(c).scalar
	if c.Array {
		typ = "[]" + typ
	} else if typ == "[]byte" || typ == "any" {
		// Arg, TouchLater and batch.snapshot already copy binary values.
		return ""
	}
	var out strings.Builder
	g.cloneField(&out, field, typ, 0)
	return out.String()
}

// Recurse at generation time so ordinary records pay no reflection cost.
func (g *generator) cloneField(out *strings.Builder, field, typ string, depth int) {
	clone := func(path string) {
		g.imports["slices"] = true
		fmt.Fprintf(out, "%s=slices.Clone(%s)\n", path, path)
	}
	switch typ {
	case "any":
		g.imports["slices"] = true
		fmt.Fprintf(out, "if b,ok:=%s.([]byte);ok{%s=slices.Clone(b)}\n", field, field)
	case "pgtype.Numeric":
		g.imports["math/big"] = true
		fmt.Fprintf(out, "if %[1]s.Int!=nil{ %[1]s.Int=new(big.Int).Set(%[1]s.Int) }\n", field)
	case "pgtype.Range[pgtype.Numeric]":
		g.cloneField(out, field+".Lower", "pgtype.Numeric", depth)
		g.cloneField(out, field+".Upper", "pgtype.Numeric", depth)
	case "pgtype.Bits":
		clone(field + ".Bytes")
	case "pgtype.Polygon", "pgtype.Path":
		clone(field + ".P")
	case "pgtype.Hstore":
		g.helpers["cloneHstore"] = hstoreClone
		fmt.Fprintf(out, "%[1]s=cloneHstore(%[1]s)\n", field)
	case "pgtype.TSVector":
		g.helpers["cloneLexemes"] = lexemeClone
		g.imports["slices"] = true
		fmt.Fprintf(out, "%[1]s.Lexemes=cloneLexemes(%[1]s.Lexemes)\n", field)
	case "json.RawMessage", "[]byte", "net.HardwareAddr":
		clone(field)
	default:
		element, array := strings.CutPrefix(typ, "[]")
		if inner, ok := strings.CutPrefix(typ, "pgtype.Multirange["); ok {
			element, array = strings.TrimSuffix(inner, "]"), true
		}
		if !array {
			return
		}
		clone(field)
		index := fmt.Sprintf("i%d", depth)
		var nested strings.Builder
		g.cloneField(&nested, field+"["+index+"]", element, depth+1)
		if nested.Len() > 0 {
			fmt.Fprintf(out, "for %s:=range %s{\n%s}\n", index, field, nested.String())
		}
	}
}

// Pack all positions for one vector into one allocation. Bound each slice's
// capacity so appending to one term cannot overwrite its neighbor.
const lexemeClone = `
func cloneLexemes(src []pgtype.TSVectorLexeme) []pgtype.TSVectorLexeme {
 out:=slices.Clone(src)
 total:=0
 for _,term:=range src { total+=len(term.Positions) }
 pool:=make([]pgtype.TSVectorPosition,total)
 for i,term:=range src {
 if term.Positions==nil {continue}
 n:=copy(pool,term.Positions)
 out[i].Positions=pool[:n:n]
 pool=pool[n:]
 }
 return out
}
`

// Both the map and its non-NULL values can be edited in place. Like pgx,
// allocate the copied string headers together, once per document.
const hstoreClone = `
func cloneHstore(src pgtype.Hstore) pgtype.Hstore {
 if src==nil{return nil}
 dst:=make(pgtype.Hstore,len(src))
 values:=make([]string,0,len(src))
 for k,v:=range src {
 if v!=nil {values=append(values,*v); v=&values[len(values)-1]}
 dst[k]=v
 }
 return dst
}
`
