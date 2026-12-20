// Command benchschema writes a fixed compilation workload to stdout.
// Keep the generated package outside ./... and the normal test build.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/mbriggs/grail/recordgen"
	"github.com/mbriggs/grail/schema"
)

func column(name, typ string) schema.Column {
	return schema.Column{Name: name, TypeSchema: "pg_catalog", Type: typ}
}

func main() {
	count := flag.Int("tables", 100, "number of generated tables (1 to 128)")
	associations := flag.Bool("associations", true, "generate foreign-key associations")
	probe := flag.Bool("query-core", false, "probe shared read-only query compilation without persistence")
	crud := flag.Bool("crud-core", false, "probe direct scans and writes on temporary PostgreSQL tables")
	compact := flag.Bool("compact", false, "use production compact records with temporary tables")
	sqlite := flag.Bool("sqlite", false, "use SQLite instead of PostgreSQL")
	flag.Parse()
	if *crud && *probe || (*crud || *probe) && (*compact || *sqlite) || *count < 1 || *count > 128 || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	// Seven independently varying slots give each row a different layout.
	// Every other table references its predecessor, so a larger schema
	// adds associations without increasing the degree of any one table.
	tables := make([]schema.Table, *count)
	for i := range tables {
		t := &tables[i]
		switch {
		case *sqlite:
			t.Schema = ""
		case *compact:
			t.Schema = "pg_temp"
		default:
			t.Schema = "public"
		}
		t.Name = fmt.Sprintf("set_%03d_items", i)
		t.PrimaryKey = []string{"id"}
		t.Columns = []schema.Column{column("id", "int8"), column("name", "text"), column("updated_at", "timestamptz")}
		for bit := range 7 {
			typ := "int8"
			if i&(1<<bit) != 0 {
				typ = "text"
			}
			t.Columns = append(t.Columns, column(fmt.Sprintf("field_%d", bit), typ))
		}
		if i%2 == 1 {
			t.Columns = append(t.Columns, column("parent_id", "int8"))
			t.ForeignKeys = []schema.ForeignKey{{
				Name: "parent_fk", Columns: []string{"parent_id"},
				ReferencedSchema: t.Schema, ReferencedTable: tables[i-1].Name, ReferencedColumns: []string{"id"},
			}}
		}
		if *sqlite {
			declared := map[string]string{"int8": "INTEGER", "text": "TEXT", "timestamptz": "DATETIME"}
			for i, c := range t.Columns {
				t.Columns[i] = schema.Column{Name: c.Name, Type: declared[c.Type]}
			}
		}
	}
	engine := recordgen.PostgreSQL
	if *sqlite {
		engine = recordgen.SQLite
	}
	src, err := engine.Generate("main", tables, recordgen.Options{SkipAssociations: !*associations, Compact: *compact})
	if err != nil {
		panic(err)
	}
	if *probe {
		src = queryCore(tables)
	} else if *crud {
		src = crudCore(tables)
	}
	if _, err := os.Stdout.Write(src); err != nil {
		panic(err)
	}
	fmt.Println("func main() {")
	for i, t := range tables {
		fmt.Printf("emit(%d, %[2]s.Where(%[2]s.ID.Eq(%[1]d)).Order(%[2]s.Name.Asc()).Limit(1))\n", i, recordgen.RelationName(t.Name))
	}
	fmt.Println("}")
	fmt.Println(`func emit(id int, q interface { SQL() (string, []any, error) }) {
	query, args, err := q.SQL()
	if err != nil || query == "" || len(args) == 0 || args[0] != int64(id) {
		panic("invalid generated query")
	}
	println(query, id)
}`)
}
