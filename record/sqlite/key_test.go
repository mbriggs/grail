package sqlite_test

import (
	"testing"
	"time"

	"grail/record"
	"grail/record/sqlite"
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
}

// Releasing a savepoint must cancel the original deferred touch even if
// the caller reuses both its key slice and the BLOB backing array.
func TestBinaryTouchCancellation(t *testing.T) {
	type row struct {
		ID      []byte
		Version int64
		Updated *time.Time
	}
	for _, op := range []string{"touch", "destroy"} {
		t.Run(op, func(t *testing.T) {
			db := open(t)
			ctx := t.Context()
			_, err := db.Exec("CREATE TABLE blobs(id BLOB PRIMARY KEY,lock_version INTEGER,updated_at DATETIME); INSERT INTO blobs VALUES(x'01',1,NULL),(x'02',1,NULL)")
			must(t, err)
			q := sqlite.From("", "blobs", []string{"id", "lock_version", "updated_at"}, func(r *row) []any { return []any{&r.ID, &r.Version, &r.Updated} })
			stamps := []string{"updated_at"}
			store := sqlite.NewStore("", "blobs", []string{"id"}, stamps, stamps, q).WithLockVersion()
			_, err = sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
				must(t, store.TouchLater(ctx, tx, []any{[]byte{1}, int64(1)}))
				return sqlite.Savepoint(ctx, tx, func(sp *sqlite.Tx) (int, error) {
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
