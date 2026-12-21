package sqlite_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestViewWrites(t *testing.T) {
	type item struct{ ID int64 }
	id := arel.Column[*item, int64]("id")
	view := record.NewTable(record.Definition[item]{
		Dialect: arel.SQLite, Name: "visible", View: true, Columns: []string{"id"},
		Dest: func(i *item) []any { return []any{&i.ID} },
	}).Collection
	target := view.Where(id.Eq(1))
	if _, _, err := target.SQL(); err != nil {
		t.Fatal(err)
	}
	// No database handle is needed to reject even a fully scoped write.
	if _, err := target.UpdateAll(t.Context(), nil, id.Set(2)); err == nil || !strings.Contains(err.Error(), "read-only view") {
		t.Fatal(err)
	}
	if _, err := target.DeleteAll(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "read-only view") {
		t.Fatal(err)
	}
}

func TestRelationSQL(t *testing.T) {
	type item struct{ ID int64 }
	id := arel.Ordered[*item, int64]{Column: "id"}
	base := record.NewTable(record.Definition[item]{
		Dialect: arel.SQLite, Name: "entries", Columns: []string{"id"},
		Dest: func(i *item) []any { return []any{&i.ID} },
	}).Collection
	q := base.Where(id.Gt(1)).Order(id.Asc()).Offset(1)
	text, args, err := q.SQL()
	must(t, err)
	const want = `SELECT "entries"."id" FROM "entries" WHERE "entries"."id" > ?1 ORDER BY "entries"."id" ASC LIMIT -1 OFFSET ?2`
	if text != want || !reflect.DeepEqual(args, []any{int64(1), 1}) {
		t.Fatal(text, args)
	}
	db := open(t)
	ctx := t.Context()
	_, err = db.ExecContext(ctx, "CREATE TABLE entries(id INTEGER, extra TEXT); INSERT INTO entries(id) VALUES(3),(1),(2)")
	must(t, err)
	reversed, err := q.Reorder(id.Desc()).All(ctx, sqlite.Wrap(db))
	must(t, err)
	if !reflect.DeepEqual(reversed, []item{{2}}) {
		t.Fatal(reversed)
	}
	var got item
	must(t, db.QueryRowContext(ctx, text, args...).Scan(&got.ID))
	if got.ID != 3 {
		t.Fatal(got)
	}
	if text, args, err := q.Where(arel.TextColumn[*item]("extra").ILike("x")).SQL(); err == nil || text != "" || args != nil {
		t.Fatal(text, args, err)
	}
}
