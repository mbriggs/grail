package recordgen

import (
	"fmt"
	"strings"

	"grail/schema"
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
		typ := g.backend.column(c).scalar
		if typ == "pgtype.TSVector" {
			g.cloneLexemes = true
		}
		if c.Array {
			typ = "[]" + typ
		}
		if c.Nullable {
			fmt.Fprintf(&g.body, "if %s!=nil { v:=*%s\n%s=&v\n", field, field, field)
			g.cloneField("v", typ, 0)
			g.body.WriteString("}\n")
		} else {
			g.cloneField(field, typ, 0)
		}
	}
	g.body.WriteString("row.revision=&original\n}\n")
}

// Recurse at generation time so ordinary records pay no reflection cost.
func (g *generator) cloneField(field, typ string, depth int) {
	clone := func(path string) {
		g.imports["slices"] = true
		fmt.Fprintf(&g.body, "%s=slices.Clone(%s)\n", path, path)
	}
	switch typ {
	case "any":
		g.imports["slices"] = true
		fmt.Fprintf(&g.body, "if b,ok:=%s.([]byte);ok{%s=slices.Clone(b)}\n", field, field)
	case "pgtype.Numeric":
		g.imports["math/big"] = true
		fmt.Fprintf(&g.body, "if %[1]s.Int!=nil{ %[1]s.Int=new(big.Int).Set(%[1]s.Int) }\n", field)
	case "pgtype.Range[pgtype.Numeric]":
		g.cloneField(field+".Lower", "pgtype.Numeric", depth)
		g.cloneField(field+".Upper", "pgtype.Numeric", depth)
	case "pgtype.Bits":
		clone(field + ".Bytes")
	case "pgtype.Polygon", "pgtype.Path":
		clone(field + ".P")
	case "pgtype.TSVector":
		g.imports["slices"] = true
		fmt.Fprintf(&g.body, "%[1]s.Lexemes=cloneLexemes(%[1]s.Lexemes)\n", field)
	case "json.RawMessage", "[]byte":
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
		nested := generator{imports: g.imports}
		nested.cloneField(field+"["+index+"]", element, depth+1)
		if nested.body.Len() > 0 {
			fmt.Fprintf(&g.body, "for %s:=range %s{\n%s}\n", index, field, nested.body.String())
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
