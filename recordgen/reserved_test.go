package recordgen

import (
	"reflect"
	"strings"
	"testing"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/schema"
)

// A generated field must never hide a promoted relation method. Reflection
// also lists private interface methods, which generated fields cannot hide.
func TestReservedRelationMethods(t *testing.T) {
	for _, typ := range []reflect.Type{reflect.TypeFor[*record.Relation[struct{}]](), reflect.TypeFor[*sqlite.Relation[struct{}]](), reflect.TypeFor[record.Collection[struct{}]](), reflect.TypeFor[sqlite.Collection[struct{}]]()} {
		for i := 0; i < typ.NumMethod(); i++ {
			method := typ.Method(i)
			if method.IsExported() && !reserved(method.Name) {
				t.Errorf("a column or association can shadow %v.%s", typ, method.Name)
			}
		}
	}
}

func TestTableOperationNames(t *testing.T) {
	for _, target := range []Target{PostgreSQL, SQLite} {
		t.Run(string(target), func(t *testing.T) {
			col := func(name string) schema.Column {
				if target == SQLite {
					return schema.Column{Name: name, Type: "INTEGER"}
				}
				return schema.Column{Name: name, TypeSchema: "pg_catalog", Type: "int8"}
			}
			items := schema.Table{Name: "items", PrimaryKey: []string{"id"},
				Columns:     []schema.Column{col("id"), col("find"), col("key"), col("update_id"), col("save"), col("original"), col("definition")},
				ForeignKeys: []schema.ForeignKey{{Columns: []string{"update_id"}, ReferencedTable: "users", ReferencedColumns: []string{"id"}}}}
			users := schema.Table{Name: "users", Columns: []schema.Column{col("id")}}
			src, err := target.Generate("models", []schema.Table{items, users}, Options{Associations: true})
			if err != nil {
				t.Fatal(err)
			}
			for _, part := range []string{"FindColumn:", "KeyColumn:", "SaveColumn:", "OriginalColumn:", "Definition:", "func (opsItem) Original(", "UpdateAssociation:", "func (opsItem) Find(", "func (opsItem) Update("} {
				if !strings.Contains(string(src), part) {
					t.Errorf("missing %q", part)
				}
			}
			items.Columns = append(items.Columns, col("find_column"))
			if _, err := target.Generate("models", []schema.Table{items, users}, Options{Associations: true}); err == nil || !strings.Contains(err.Error(), "duplicate query field FindColumn") {
				t.Fatalf("ambiguous field: %v", err)
			}
		})
	}
}
