package sqlite_test

import (
	"slices"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestSQLiteKeyBoundaries(t *testing.T) {
	type row struct{ Key []byte }
	db := open(t)
	ctx := t.Context()
	handle := sqlite.Wrap(db)
	_, err := db.ExecContext(ctx, "CREATE TABLE blobs(k BLOB UNIQUE);INSERT INTO blobs VALUES(NULL),(x'01'),(x'02')")
	must(t, err)
	table := record.NewTable(record.Definition[row]{Dialect: arel.SQLite, Name: "blobs", Columns: []string{"k"}, Dest: func(r *row) []any { return []any{&r.Key} },
		BatchKeys: []record.BatchKey{{Primary: true, Columns: []string{"k"}}},
		Cursors:   map[string]func(*row) any{"k": func(r *row) any { return r.Key }},
	})
	q := record.RelationOf(table.Collection)
	called := false
	err = q.FindInBatches(ctx, handle, record.BatchOptions[row]{Size: 1}, func([]row) error { called = true; return nil })
	if err == nil || called {
		t.Errorf("NULL cursor reached visitor: %v, %v", called, err)
	}
	for _, ranges := range []bool{false, true} {
		err = q.InBatches(ctx, handle, record.BatchOptions[row]{Size: 1, UseRanges: ranges}, func(record.Relation[row]) error {
			t.Fatal("NULL cursor reached relation visitor")
			return nil
		})
		if err == nil {
			t.Errorf("accepted NULL cursor with ranges=%t", ranges)
		}
	}
	if _, allErr := q.Excluding(row{}).All(ctx, handle); allErr == nil {
		t.Error("accepted NULL exclusion")
	}
	key := []byte{1}
	filtered := q.Excluding(row{key})
	key[0] = 2
	rows, err := filtered.All(ctx, handle)
	must(t, err)
	if len(rows) != 1 || string(rows[0].Key) != "\x02" {
		t.Fatal(rows)
	}
	_, err = db.ExecContext(ctx, "DELETE FROM blobs WHERE k IS NULL; INSERT INTO blobs VALUES(x'')")
	must(t, err)
	var got []string
	collect := func(rows []row) error {
		for _, r := range rows {
			if r.Key == nil {
				t.Fatal("empty BLOB became NULL")
			}
			got = append(got, string(r.Key))
		}
		return nil
	}
	check := func(err error) {
		t.Helper()
		must(t, err)
		if !slices.Equal(got, []string{"", "\x01", "\x02"}) {
			t.Fatal(got)
		}
		got = nil
	}
	check(q.FindInBatches(ctx, handle, record.BatchOptions[row]{Size: 1}, collect))
	for _, ranges := range []bool{false, true} {
		check(q.InBatches(ctx, handle, record.BatchOptions[row]{Size: 1, UseRanges: ranges}, func(page record.Relation[row]) error {
			rows, err := page.All(ctx, handle)
			if err != nil {
				return err
			}
			return collect(rows)
		}))
	}
}

func TestGroupedKeyCollation(t *testing.T) {
	type item struct {
		Code  string
		Stock int64
	}
	ctx, db := t.Context(), open(t)
	handle := sqlite.Wrap(db)
	_, err := db.ExecContext(ctx, `CREATE TABLE collated_items(code TEXT COLLATE NOCASE NOT NULL, stock INTEGER DEFAULT 0, PRIMARY KEY(code COLLATE BINARY));
	INSERT INTO collated_items(code) VALUES ('A'),('a'),('B')`)
	must(t, err)
	code := arel.Column[*item, string]("code")
	def := record.Definition[item]{Dialect: arel.SQLite, Name: "collated_items", Columns: []string{"code", "stock"}, Dest: func(r *item) []any { return []any{&r.Code, &r.Stock} }}
	base := record.RelationOf(record.NewTable(def).Collection)
	grouped := base.GroupBy(code).Having(arel.Count[*item]().Eq(1))
	if _, deleteAllErr := grouped.DeleteAll(ctx, nil); deleteAllErr == nil {
		t.Fatal("accepted keyless write")
	}
	schema := &record.BatchSchema[item]{Keys: []record.BatchKey{{Columns: []string{"code"}, Collations: []string{"BINARY"}, Primary: true}}}
	if _, deleteAllErr := grouped.WithBatchSchema(schema).DeleteAll(ctx, nil); deleteAllErr == nil {
		t.Fatal("accepted unreadable key")
	}
	schema.Columns = map[string]func(*item) any{"code": func(r *item) any { return r.Code }}
	page := base.WithBatchSchema(schema).GroupBy(code).Having(arel.Count[*item]().Gt(0)).Order(code.Asc()).Limit(1)
	def.Keys = []string{"code"}
	def.Writable = []string{"stock"}
	def.Counters = []string{"stock"}
	def.BatchKeys, def.Cursors = schema.Keys, schema.Columns
	store := record.AssociationStore(record.NewTable(def))
	add := record.Add(arel.NumericColumn[*item, int64, int64, int64]("stock"), 1)
	if rows, updateCountersWhereErr := store.UpdateCountersWhere(ctx, handle, page, add); updateCountersWhereErr != nil || len(rows) != 0 {
		t.Fatal("ambiguous group", rows, updateCountersWhereErr)
	}
	if rows, updateCountersWhereErr := store.UpdateCountersWhere(ctx, handle, page.Offset(1), add); updateCountersWhereErr != nil || len(rows) != 1 || rows[0].Code != "B" || rows[0].Stock != 1 {
		t.Fatal("second page", rows, updateCountersWhereErr)
	}
	wrong := store.WithBatchSchema(&record.BatchSchema[item]{Keys: []record.BatchKey{{Columns: []string{"stock"}, Primary: true}}, Columns: map[string]func(*item) any{"stock": func(r *item) any { return r.Stock }}})
	if _, updateCountersWhereErr := wrong.UpdateCountersWhere(ctx, nil, base.GroupBy(arel.Column[*item, int64]("stock")).Having(arel.Count[*item]().Gt(0)), add); updateCountersWhereErr == nil {
		t.Fatal("accepted another key")
	}
	n, err := page.DeleteAll(ctx, handle)
	must(t, err)
	if n != 0 {
		t.Fatal("ambiguous group wrote a row or shifted the page", n)
	}
	n, err = grouped.WithBatchSchema(schema).Limit(1).DeleteAll(ctx, handle)
	must(t, err)
	left, err := base.All(ctx, handle)
	must(t, err)
	if n != 1 || len(left) != 2 || left[0].Code == "B" || left[1].Code == "B" {
		t.Fatal(n, left)
	}
}
