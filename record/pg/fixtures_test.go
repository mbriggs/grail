package pg_test

import (
	"reflect"
	"strings"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

// These hand-written fixtures use the same positional metadata as generated models.
func testDefinition[T any](schema, name string) record.Definition[T] {
	typ := reflect.TypeFor[T]()
	var columns []string
	var fields []int
	for i := range typ.NumField() {
		f := typ.Field(i)
		if !f.IsExported() {
			continue
		}
		label := f.Tag.Get("db")
		if label == "-" {
			continue
		}
		if label == "" {
			label = strings.ToLower(f.Name)
		}
		columns = append(columns, label)
		fields = append(fields, i)
	}
	if len(fields) == 0 {
		columns = []string{"id"}
	}
	return record.Definition[T]{Schema: schema, Name: name, Columns: columns, Dest: func(v *T) []any {
		if len(fields) == 0 {
			return []any{new(int64)}
		}
		row := reflect.ValueOf(v).Elem()
		dest := make([]any, len(fields))
		for i, index := range fields {
			dest[i] = row.Field(index).Addr().Interface()
		}
		return dest
	}}
}

func pgRelation[T any](schema, name string) record.Relation[T] {
	return record.RelationOf(record.NewTable(testDefinition[T](schema, name)).Collection)
}

func pgView[T any](schema, name string) record.Relation[T] {
	def := testDefinition[T](schema, name)
	def.View = true
	return record.RelationOf(record.NewTable(def).Collection)
}

func sqliteTable[T any](d record.Definition[T]) record.Table[T] {
	d.Dialect = arel.SQLite
	return record.NewTable(d)
}

func sqliteRelation[T any](schema, name string, cols []string, dest func(*T) []any) record.Relation[T] {
	return record.RelationOf(sqliteTable(record.Definition[T]{Schema: schema, Name: name, Columns: cols, Dest: dest}).Collection)
}

func pgStore[T any](schema, name string, keys, writes, stamps []string) record.StoreFor[T, record.DB] {
	return fixtureStore(testDefinition[T](schema, name), keys, writes, stamps)
}

func sqliteStore[T any](schema, name string, keys, writes, stamps []string) record.StoreFor[T, record.DB] {
	d := testDefinition[T](schema, name)
	d.Dialect = arel.SQLite
	return fixtureStore(d, keys, writes, stamps)
}

func fixtureStore[T any](d record.Definition[T], keys, writes, stamps []string) record.StoreFor[T, record.DB] {
	d.Keys = keys
	d.Writable = writes
	d.Timestamps = stamps
	d.Counters = writes
	d.Touchable = stamps
	return *record.AssociationStore(record.NewTable(d))
}
