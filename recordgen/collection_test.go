package recordgen

import (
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
	src, err := PostgreSQL.Generate("logs", tables, Options{Compact: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"CollectionColumn:", "IsNewColumn:", "IsPersistedColumn:", "arel.BindText[*Event]", "arel.BindField[*Event, []string]", "arel.BindNumber[*Event, pgtype.Numeric, pgtype.Numeric, pgtype.Numeric]", "arel.BindField[*Event, []byte]", "BinaryEquality:", "record.WallTimeField(", "BuildUpsert(", "BuildInsert("} {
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
	src, err = PostgreSQL.Generate("logs", tables, Options{Compact: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"record.Collection[Event]", "func Recent() record.Relation[Event]", "batchesEvent.Columns"} {
		if !strings.Contains(string(src), part) {
			t.Errorf("missing %q", part)
		}
	}
	if len(tables[0].Functions) != 1 {
		t.Fatal("changed caller's schema")
	}
	if _, err := PostgreSQL.Generate("logs", tables, Options{Compact: true, Through: []Through{{}}}); err == nil || !strings.Contains(err.Error(), "through") {
		t.Fatalf("through: %v", err)
	}
}
