package recordgen_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/recordgen"
	"github.com/mbriggs/grail/schema"
)

func TestThroughPolicy(t *testing.T) {
	col := func(name string) schema.Column {
		return schema.Column{Name: name, TypeSchema: "pg_catalog", Type: "int8"}
	}
	fk := func(col, table string) schema.ForeignKey {
		return schema.ForeignKey{Name: col, Columns: []string{col}, ReferencedTable: table, ReferencedColumns: []string{"id"}}
	}
	tables := []schema.Table{
		{Name: "users", Columns: []schema.Column{col("id")}},
		{Name: "rooms", Columns: []schema.Column{col("id")}},
		{Name: "messages", Columns: []schema.Column{col("user_id"), col("room_id")}, ForeignKeys: []schema.ForeignKey{fk("user_id", "users"), fk("room_id", "rooms")}},
	}
	data, err := recordgen.PostgreSQL.Generate("chat", tables, recordgen.Options{Associations: true})
	if err != nil || strings.Contains(string(data), "ThroughMessages") {
		t.Fatalf("implicit two-hop path: %v", err)
	}
	path := recordgen.Through{Owner: "users", Via: "Messages", Source: "Room"}
	data, err = recordgen.PostgreSQL.Generate("chat", tables, recordgen.Options{Through: []recordgen.Through{path}})
	if err != nil || !strings.Contains(string(data), "RoomsThroughMessages") || strings.Contains(string(data), "record.Links[") {
		t.Fatalf("read-only path: %v", err)
	}
	if _, sourceErr := recordgen.PostgreSQL.Generate("chat", tables, recordgen.Options{Through: []recordgen.Through{path, path}}); sourceErr == nil {
		t.Fatal("accepted duplicate path")
	}
	bad := path
	bad.Source = "Typo"
	if _, sourceErr := recordgen.PostgreSQL.Generate("chat", tables, recordgen.Options{Through: []recordgen.Through{bad}}); sourceErr == nil {
		t.Fatal("accepted unknown source")
	}
	bad.Source = "User"
	if _, sourceErr := recordgen.PostgreSQL.Generate("chat", tables, recordgen.Options{Through: []recordgen.Through{bad}}); sourceErr == nil || !strings.Contains(sourceErr.Error(), "User reverses Messages") {
		t.Fatalf("accepted a path directly back to its owner: %v", sourceErr)
	}
	shared := recordgen.Through{Owner: "messages", Via: "User", Source: "Messages", Writable: true}
	if _, sourceErr := recordgen.PostgreSQL.Generate("chat", tables, recordgen.Options{Through: []recordgen.Through{shared}}); sourceErr == nil || !strings.Contains(sourceErr.Error(), "writes require") {
		t.Fatalf("allowed writes through a shared parent: %v", sourceErr)
	}
	path.Writable = true
	for _, idx := range []schema.Index{
		{Unique: true, Valid: true, NonstandardEquality: true, Columns: []string{"room_id", "user_id"}},
		{Unique: true, Valid: true, Deferrable: true, Columns: []string{"room_id", "user_id"}},
		{}, {Unique: true, Valid: true, Columns: []string{"room_id", "user_id"}, Predicate: "active"},
		{Unique: true, Valid: true, Columns: []string{"room_id", "user_id", ""}},
		{Unique: true, Columns: []string{"room_id", "user_id"}},
	} {
		tables[2].Indexes = []schema.Index{idx}
		if _, sourceErr := recordgen.PostgreSQL.Generate("chat", tables, recordgen.Options{Through: []recordgen.Through{path}}); sourceErr == nil {
			t.Fatalf("unsafe writes enabled: %+v", idx)
		}
	}
	tables[2].Indexes = []schema.Index{{Unique: true, Valid: true, Columns: []string{"room_id", "user_id"}}}
	data, err = recordgen.PostgreSQL.Generate("chat", tables, recordgen.Options{Through: []recordgen.Through{path}})
	if err != nil || !strings.Contains(string(data), "record.Links[") {
		t.Fatalf("unique link: %v", err)
	}

	// A unique pair still permits multiple rooms per user. Filtering the
	// middle table at runtime cannot establish singularity either.
	single := recordgen.Through{Owner: "users", Via: "Message", Source: "Room"}
	for _, idx := range []schema.Index{
		tables[2].Indexes[0],
		{Unique: true, Valid: true, Columns: []string{"user_id"}, Predicate: "active"},
		{Unique: true, Valid: true, Columns: []string{"user_id"}, Deferrable: true},
		{Unique: true, Valid: true, Columns: []string{"user_id"}, NonstandardEquality: true},
	} {
		tables[2].Indexes = []schema.Index{idx}
		if _, sourceErr := recordgen.PostgreSQL.Generate("chat", tables, recordgen.Options{Through: []recordgen.Through{single}}); sourceErr == nil {
			t.Fatalf("ambiguous singular path: %+v", idx)
		}
	}
	tables[2].Indexes = []schema.Index{
		{Unique: true, Valid: true, Columns: []string{"user_id"}},
		{Unique: true, Valid: true, Columns: []string{"user_id", "room_id"}},
	}
	data, err = recordgen.PostgreSQL.Generate("chat", tables, recordgen.Options{Through: []recordgen.Through{single}})
	if err != nil || !strings.Contains(strings.Join(strings.Fields(string(data)), " "), "RoomThroughMessage *Room") {
		t.Fatalf("singular path: %v", err)
	}
	single.Writable = true
	if _, err := recordgen.PostgreSQL.Generate("chat", tables, recordgen.Options{Through: []recordgen.Through{single}}); err == nil || !strings.Contains(err.Error(), "singular paths are read-only") {
		t.Fatalf("singular link writes: %v", err)
	}
}

func TestRelationNamesReserved(t *testing.T) {
	for _, typ := range []reflect.Type{reflect.TypeFor[record.Relation[struct{}]](), reflect.TypeFor[sqlite.Relation[struct{}]]()} {
		for i := 0; i < typ.NumMethod(); i++ {
			name := typ.Method(i).Name
			if recordgen.QueryField(name) == name {
				t.Errorf("column can shadow %s", name)
			}
		}
	}
}
