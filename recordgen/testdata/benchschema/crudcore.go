package main

import (
	"fmt"
	"strings"

	"github.com/mbriggs/grail/recordgen"
	"github.com/mbriggs/grail/schema"
)

func crudCore(tables []schema.Table) []byte {
	var b strings.Builder
	b.WriteString(`package main
import(
 "time"
 "github.com/jackc/pgx/v5"
 "github.com/mbriggs/grail/recordgen/testdata/benchschema/compact"
)
`)
	types := map[string]string{"int8": "int64", "text": "string", "timestamptz": "time.Time"}
	for _, t := range tables {
		name := recordgen.RelationName(t.Name)
		row := strings.TrimSuffix(name, "s")
		fmt.Fprintf(&b, "type %s struct {\nrevision *%s\n", row, row)
		for _, c := range t.Columns {
			fmt.Fprintf(&b, "%s %s\n", recordgen.GoName(c.Name), types[c.Type])
		}
		fmt.Fprintf(&b, "}\nfunc scan%s(s pgx.Row)(*%s,error){var r %s;err:=s.Scan(", row, row, row)
		for _, c := range t.Columns {
			fmt.Fprintf(&b, "&r.%s,", recordgen.GoName(c.Name))
		}
		b.WriteString(");if err!=nil{return nil,err};old:=r;r.revision=&old;return &r,nil}\n")
		fmt.Fprintf(&b, "var %s = struct {\ncompact.Table[*%s]\n", name, row)
		for _, c := range t.Columns {
			fmt.Fprintf(&b, "%s compact.Column[*%s,%s]\n", recordgen.GoName(c.Name), row, types[c.Type])
		}
		fmt.Fprintf(&b, "}{Table:compact.From(%q,scan%s", t.Name, row)
		for _, c := range t.Columns {
			fmt.Fprintf(&b, ",%q", c.Name)
		}
		b.WriteString("),\n")
		for _, c := range t.Columns {
			fmt.Fprintf(&b, "%s:%q,\n", recordgen.GoName(c.Name), c.Name)
		}
		b.WriteString("}\n")
	}
	return []byte(b.String())
}
