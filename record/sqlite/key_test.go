package sqlite_test

import (
	"testing"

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
