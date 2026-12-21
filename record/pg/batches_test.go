package pg_test

import (
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

// Model a stale schema where a formerly non-null cursor now permits NULL.
// The last page must be checked even when no continuation query is needed.
func TestBatchNullBoundary(t *testing.T) {
	type item struct {
		Code []byte
		ID   int64
	}
	ctx := t.Context()
	db := testdb.Postgres(t)
	if _, err := db.Exec(ctx, "CREATE TABLE items(id bigint PRIMARY KEY, code bytea); INSERT INTO items VALUES (1,'a'), (2,'b'), (3,NULL)"); err != nil {
		t.Fatal(err)
	}
	q := pgRelation[item]("", "items").WithBatchSchema(&record.BatchSchema[item]{
		Keys:    []record.BatchKey{{Primary: true, Columns: []string{"id"}}},
		Columns: map[string]func(*item) any{"id": func(r *item) any { return r.ID }, "code": func(r *item) any { return r.Code }},
	})
	order := []arel.Order[*item]{arel.Column[*item, any]("id").Asc(), arel.Column[*item, any]("code").Asc()}
	for _, size := range []int{1, 2, 3, 4} {
		var seen string
		err := q.FindInBatches(ctx, pgdb.Wrap(db), record.BatchOptions[item]{Size: size, Order: order}, func(rows []item) error {
			for _, row := range rows {
				if row.Code == nil {
					t.Errorf("size %d yielded NULL", size)
				}
				seen += string(row.Code)
			}
			return nil
		})
		want := ""
		if size <= 2 {
			want = "ab"
		}
		if err == nil || !strings.Contains(err.Error(), "NULL key") || seen != want {
			t.Errorf("size %d saw %q, want %q before NULL error, got %v", size, seen, want, err)
		}
	}
}
