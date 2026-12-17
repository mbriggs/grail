package sqlite_test

import (
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestSQLiteKeyBoundaries(t *testing.T) {
	type row struct{ Key []byte }
	db := open(t)
	ctx := t.Context()
	_, err := db.ExecContext(ctx, "CREATE TABLE blobs(k BLOB UNIQUE);INSERT INTO blobs VALUES(NULL),(x'01'),(x'02')")
	must(t, err)
	q := sqlite.From("", "blobs", []string{"k"}, func(r *row) []any { return []any{&r.Key} }).WithBatchSchema(&record.BatchSchema[row]{
		Keys:    []record.BatchKey{{Primary: true, Columns: []string{"k"}}},
		Columns: map[string]func(*row) any{"k": func(r *row) any { return r.Key }},
	})
	called := false
	err = q.FindInBatches(ctx, db, record.BatchOptions[row]{Size: 1}, func([]row) error { called = true; return nil })
	if err == nil || called {
		t.Errorf("NULL cursor reached visitor: %v, %v", called, err)
	}
	for _, ranges := range []bool{false, true} {
		err := q.InBatches(ctx, db, record.BatchOptions[row]{Size: 1, UseRanges: ranges}, func(sqlite.Relation[row]) error {
			t.Fatal("NULL cursor reached relation visitor")
			return nil
		})
		if err == nil {
			t.Errorf("accepted NULL cursor with ranges=%t", ranges)
		}
	}
	if _, err := q.Excluding(row{}).All(ctx, db); err == nil {
		t.Error("accepted NULL exclusion")
	}
	key := []byte{1}
	filtered := q.Excluding(row{key})
	key[0] = 2
	rows, err := filtered.All(ctx, db)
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
	check(q.FindInBatches(ctx, db, record.BatchOptions[row]{Size: 1}, collect))
	for _, ranges := range []bool{false, true} {
		check(q.InBatches(ctx, db, record.BatchOptions[row]{Size: 1, UseRanges: ranges}, func(page sqlite.Relation[row]) error {
			rows, err := page.All(ctx, db)
			if err != nil {
				return err
			}
			return collect(rows)
		}))
	}
}

// Releasing a savepoint must cancel the original deferred touch even if
// the caller reuses both its key slice and the BLOB backing array.
func TestBinaryTouchCancellation(t *testing.T) {
	runCase := testcases.Expect(t, 2)
	type row struct {
		ID      []byte
		Version int64
		Updated *time.Time
	}
	for _, op := range []string{"touch", "destroy"} {
		runCase(op, func(t *testing.T) {
			db := open(t)
			ctx := t.Context()
			_, err := db.Exec("CREATE TABLE blobs(id BLOB PRIMARY KEY,lock_version INTEGER,updated_at DATETIME); INSERT INTO blobs VALUES(x'01',1,NULL),(x'02',1,NULL)")
			must(t, err)
			q := sqlite.From("", "blobs", []string{"id", "lock_version", "updated_at"}, func(r *row) []any { return []any{&r.ID, &r.Version, &r.Updated} })
			stamps := []string{"updated_at"}
			store := sqlite.NewStore("", "blobs", []string{"id"}, stamps, stamps, q).WithLockVersion()
			_, err = sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
				must(t, store.TouchLater(ctx, tx, []any{[]byte{1}, int64(1)}))
				return sqlite.Transaction(ctx, tx, func(sp *sqlite.Tx) (int, error) {
					id := []byte{1}
					key := []any{id, int64(1)}
					var err error
					if op == "destroy" {
						_, err = store.Destroy(ctx, sp, key...)
					} else {
						_, err = store.TouchFields(ctx, sp, key)
					}
					id[0] = 2
					key[0] = []byte{3}
					return 0, err
				})
			})
			must(t, err)
			var count, versions, updated int
			must(t, db.QueryRow("SELECT count(*),sum(lock_version),count(updated_at) FROM blobs").Scan(&count, &versions, &updated))
			if op == "touch" && (count != 2 || versions != 3 || updated != 1) || op == "destroy" && (count != 1 || versions != 1 || updated != 0) {
				t.Fatal(count, versions, updated)
			}
		})
	}
}

func TestGroupedKeyCollation(t *testing.T) {
	type item struct {
		Code  string
		Stock int64
	}
	ctx, db := t.Context(), open(t)
	_, err := db.ExecContext(ctx, `CREATE TABLE collated_items(code TEXT COLLATE NOCASE NOT NULL, stock INTEGER DEFAULT 0, PRIMARY KEY(code COLLATE BINARY));
	INSERT INTO collated_items(code) VALUES ('A'),('a'),('B')`)
	must(t, err)
	code := arel.Column[*item, string]("code")
	base := sqlite.From("", "collated_items", []string{"code", "stock"}, func(r *item) []any { return []any{&r.Code, &r.Stock} })
	grouped := base.GroupBy(code).Having(arel.Count[*item]().Eq(1))
	if _, err := grouped.DeleteAll(ctx, nil); err == nil {
		t.Fatal("accepted keyless write")
	}
	schema := &record.BatchSchema[item]{Keys: []record.BatchKey{{Columns: []string{"code"}, Collations: []string{"BINARY"}, Primary: true}}}
	if _, err := grouped.WithBatchSchema(schema).DeleteAll(ctx, nil); err == nil {
		t.Fatal("accepted unreadable key")
	}
	schema.Columns = map[string]func(*item) any{"code": func(r *item) any { return r.Code }}
	page := base.WithBatchSchema(schema).GroupBy(code).Having(arel.Count[*item]().Gt(0)).Order(code.Asc()).Limit(1)
	store := sqlite.NewStore("", "collated_items", []string{"code"}, []string{"stock"}, nil, base.WithBatchSchema(schema))
	add := record.Add(arel.NumericColumn[*item, int64, int64, int64]("stock"), 1)
	if rows, err := store.UpdateCountersWhere(ctx, db, page, add); err != nil || len(rows) != 0 {
		t.Fatal("ambiguous group", rows, err)
	}
	if rows, err := store.UpdateCountersWhere(ctx, db, page.Offset(1), add); err != nil || len(rows) != 1 || rows[0].Code != "B" || rows[0].Stock != 1 {
		t.Fatal("second page", rows, err)
	}
	wrong := store.WithBatchSchema(&record.BatchSchema[item]{Keys: []record.BatchKey{{Columns: []string{"stock"}, Primary: true}}, Columns: map[string]func(*item) any{"stock": func(r *item) any { return r.Stock }}})
	if _, err := wrong.UpdateCountersWhere(ctx, nil, base.GroupBy(arel.Column[*item, int64]("stock")).Having(arel.Count[*item]().Gt(0)), add); err == nil {
		t.Fatal("accepted another key")
	}
	n, err := page.DeleteAll(ctx, db)
	must(t, err)
	if n != 0 {
		t.Fatal("ambiguous group wrote a row or shifted the page", n)
	}
	n, err = grouped.WithBatchSchema(schema).Limit(1).DeleteAll(ctx, db)
	must(t, err)
	left, err := base.All(ctx, db)
	must(t, err)
	if n != 1 || len(left) != 2 || left[0].Code == "B" || left[1].Code == "B" {
		t.Fatal(n, left)
	}
}
