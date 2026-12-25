package recordgen

import (
	"regexp"
	"strings"
	"testing"

	"github.com/mbriggs/grail/schema"
)

func TestCollectionColumns(t *testing.T) {
	columns := []schema.Column{
		{Name: "collection", Type: "text"},
		{Name: "is_new", Type: "bool"},
		{Name: "is_persisted", Type: "bool"},
		{Name: "labels", Type: "text", Array: true},
		{Name: "total", Type: "numeric"},
		{Name: "payload", Type: "json"},
		{Name: "tags", Type: "bytea", Nullable: true},
		{Name: "local_time", Type: "timestamp"},
	}
	for i := range columns {
		columns[i].TypeSchema = "pg_catalog"
	}
	// An operation without any unique order cannot support keyset batches.
	tables := []schema.Table{{Name: "events", Columns: columns}}
	src, err := PostgreSQL.Generate("logs", tables, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"CollectionColumn:", "IsNewColumn:", "IsPersistedColumn:", "arel.BindText[*Event]", "arel.Array[*Event, string]", "arel.BindNumber[*Event, pgtype.Numeric, pgtype.Numeric, pgtype.Numeric]", "arel.BindField[*Event, []byte]", "BinaryEquality:", "keylessWrites[Event]"} {
		if !strings.Contains(string(src), name) {
			t.Errorf("missing %q", name)
		}
	}
	for _, part := range []string{"Cursors:", "arel.Number[", "record.Relation[", "func Recent(", "func (opsEvent) Find("} {
		if strings.Contains(string(src), part) {
			t.Errorf("unexpected %q", part)
		}
	}
	tables[0].Functions = []schema.Function{{Name: "recent"}}
	src, err = PostgreSQL.Generate("logs", tables, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"keylessWrites[Event]", "func Recent() record.Relation[Event]", "record.Function(storeEvent,"} {
		if !strings.Contains(string(src), part) {
			t.Errorf("missing %q", part)
		}
	}
	if len(tables[0].Functions) != 1 {
		t.Fatal("changed caller's schema")
	}
	if _, err := PostgreSQL.Generate("logs", tables, Options{Through: []Through{{}}}); err == nil || !strings.Contains(err.Error(), "through") {
		t.Fatalf("through: %v", err)
	}
}

// PostgreSQL aggregate types can reference pgtype even when all stored
// fields are plain Go values. Only the latter determine change tracking.
func TestComparisonImports(t *testing.T) {
	table := schema.Table{Name: "events", PrimaryKey: []string{"id"}, Columns: []schema.Column{
		{Name: "id", TypeSchema: "pg_catalog", Type: "int8"},
		{Name: "notes", TypeSchema: "pg_catalog", Type: "text", Array: true},
	}}
	generate := func() string {
		t.Helper()
		src, err := PostgreSQL.Generate("logs", []schema.Table{table}, Options{})
		if err != nil {
			t.Fatal(err)
		}
		return string(src)
	}
	plain := generate()
	if !strings.Contains(plain, "record.Table[Event]") || strings.Contains(plain, "func (opsEvent) BuildInsert(") {
		t.Fatal("expected promoted table operations")
	}
	if strings.Contains(plain, "github.com/mbriggs/grail/record/pg") {
		t.Fatal("plain model imports the PostgreSQL adapter")
	}
	table.Columns = append(table.Columns, schema.Column{Name: "totals", TypeSchema: "pg_catalog", Type: "numeric", Array: true, Nullable: true})
	src := generate()
	for _, part := range []string{"record.Compare(&d, &Events.Notes", "record.AppendChange(&fields, &Events.Notes", "record.CompareNullable(&d, &Events.Totals, before.Totals, after.Totals, pg.Equal)", "record.AppendNullableChange(&fields, &Events.Totals, before.Totals, row.Totals, pg.Equal)"} {
		if !strings.Contains(src, part) {
			t.Errorf("missing %q", part)
		}
	}
}

func TestZonelessTimes(t *testing.T) {
	column := func(name, typ string) schema.Column {
		return schema.Column{Name: name, Type: typ, TypeSchema: "pg_catalog", SQLType: typ}
	}
	table := schema.Table{Name: "visits", PrimaryKey: []string{"id"}, Columns: []schema.Column{
		column("id", "int8"), column("created_at", "timestamp"), column("updated_at", "timestamptz"), column("seen_at", "timestamp"),
	}}
	src, err := PostgreSQL.Generate("logs", []schema.Table{table}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`Zoneless:\s*\[\]string\{"created_at", "seen_at"\}`).Match(src) {
		t.Fatalf("%s", src)
	}
	table.Columns = []schema.Column{column("id", "int8"), column("created_at", "timestamptz")}
	if src, err = PostgreSQL.Generate("logs", []schema.Table{table}, Options{}); err != nil || strings.Contains(string(src), "Zoneless") {
		t.Fatalf("%v %s", err, src)
	}
}
