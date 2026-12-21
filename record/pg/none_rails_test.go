package pg_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/sqlcore"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

func TestRailsNone(t *testing.T) {
	const setup = "CREATE TEMPORARY TABLE scores(id integer PRIMARY KEY); INSERT INTO scores VALUES(1),(2)"
	db, want := railsComparison(t, `
ActiveRecord::Base.connection.execute("`+setup+`")
class Score < ActiveRecord::Base; end
Score.columns
q = Score.none.where(id: 1).none.limit(2)
statements = []
result = ActiveSupport::Notifications.subscribed(->(*args) { statements << args.last[:sql] }, "sql.active_record") do
 begin
   q.update_all({})
   raise "accepted empty update"
 rescue ArgumentError
 end
 [q.ids, q.count, q.exists?, q.empty?, q.one?, q.many?, q.sum(:id), q.average(:id), q.minimum(:id), q.maximum(:id), q.delete_all, q.update_all(id: 3)]
end
raise statements.inspect unless statements.empty?
puts JSON.generate(result)
`)
	ctx := t.Context()
	if _, err := db.Exec(ctx, setup); err != nil {
		t.Fatal(err)
	}
	type score struct{ ID int32 }
	id := arel.NumericColumn[*score, int32, int64, pgtype.Numeric]("id")
	base := pgRelation[score]("", "scores")
	q := base.None().Where(id.Eq(1)).None().Limit(2)
	// A nil driver makes any unexpected round trip fail the test.
	var result []any
	add := func(v any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		result = append(result, v)
	}
	add(record.Pluck(ctx, nil, id.SelectFrom(q)))
	add(q.Count(ctx, nil))
	found, err := q.Exists(ctx, nil)
	add(found, err)
	result = append(result, !found)
	add(q.One(ctx, nil))
	add(q.Many(ctx, nil))
	add(record.Pick(ctx, nil, arel.Sum(q, id)))
	add(record.Pick(ctx, nil, arel.Average(q, id)))
	add(record.Pick(ctx, nil, arel.Minimum(q, id)))
	add(record.Pick(ctx, nil, arel.Maximum(q, id)))
	add(q.DeleteAll(ctx, nil))
	add(q.UpdateAll(ctx, nil, id.Set(3)))
	if _, updateAllErr := q.UpdateAll(ctx, nil); updateAllErr == nil {
		t.Fatal("accepted empty update")
	}
	got, err := json.Marshal(result)
	if err != nil || !bytes.Equal(got, bytes.TrimSpace(want)) {
		t.Fatalf("Rails %s\nGrail %s (%v)", want, got, err)
	}
	if n, err := base.Where(id.InQuery(id.SelectFrom(q))).Count(ctx, pgdb.Wrap(db)); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := base.Count(ctx, pgdb.Wrap(db)); err != nil || n != 2 {
		t.Fatal(n, err)
	}
}

func TestNoneProjection(t *testing.T) {
	type item struct{ ID int64 }
	ctx := t.Context()
	id := arel.NumericColumn[*item, int64, pgtype.Numeric, pgtype.Numeric]("id")
	q := pgRelation[item]("", "items").None().Distinct().Offset(1)
	if rows, err := q.All(ctx, nil); err != nil || rows == nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if _, err := q.First(ctx, nil); !errtree.Exact(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := record.Pick(ctx, nil, id.SelectFrom(q)); !errtree.Exact(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	n, err := record.PickNull(ctx, nil, arel.Sum(q, id))
	if err != nil || n == nil {
		t.Fatal(n, err)
	}
	if v, err := n.Int64Value(); err != nil || !v.Valid || v.Int64 != 0 {
		t.Fatal(v, err)
	}
	count := arel.CountOf(q, id)
	if rows, err := record.Pluck(ctx, nil, &count); err != nil || len(rows) != 1 || rows[0] != 0 {
		t.Fatal(rows, err)
	}
	if _, err := record.Pick(ctx, nil, sqlcore.LimitedCount(q, -1)); err == nil {
		t.Fatal("accepted negative limit")
	}
}

func TestNoneRejectsInvalidScope(t *testing.T) {
	type item struct{ ID int64 }
	ctx := t.Context()
	base := pgRelation[item]("", "items").None()
	id := arel.Column[*item, int64]("id")
	for _, fields := range [][]record.Assignment[item]{nil, {id.Set(1), id.Set(2)}, {id.SetExpr(nil)}} {
		if _, err := base.Limit(1).UpdateAll(ctx, nil, fields...); err == nil {
			t.Errorf("accepted invalid assignments %v", fields)
		}
	}
	if n, err := base.Limit(1).UpdateAll(ctx, nil, id.Default()); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	for _, q := range []record.Relation[item]{base.Limit(-1), base.Offset(-1)} {
		_, all := q.All(ctx, nil)
		_, take := q.Take(ctx, nil)
		_, last := q.Last(ctx, nil)
		_, first := q.FirstN(ctx, nil, 0)
		_, update := q.UpdateAll(ctx, nil, arel.Column[*item, int64]("id").Set(1))
		_, del := q.DeleteAll(ctx, nil)
		for method, err := range map[string]error{"All": all, "Take": take, "Last": last, "FirstN": first, "UpdateAll": update, "DeleteAll": del} {
			if err == nil || errtree.Exact(err, sql.ErrNoRows) {
				t.Errorf("%s hid invalid bounds: %v", method, err)
			}
		}
	}
}

func TestNoneChecksStoreTable(t *testing.T) {
	ctx := t.Context()
	store := pgStore[book]("public", "books", []string{"id"}, []string{"reads", "updated_at"}, []string{"updated_at"})
	add := record.Add(arel.NumericColumn[*book, int64, int64, int64]("reads"), 1)
	invalid := errors.New("invalid filter")
	for i, q := range []arel.Select[*book]{
		store.Table().None(),
		arel.From[*book]("other", "books").None(),
		arel.From[*book]("public", "other").None(),
		store.Table().None().Limit(-1),
		store.Table().None().Where(sqlcore.InvalidPredicate[*book](invalid)),
	} {
		touched, touchErr := store.TouchWhere(ctx, nil, q)
		counted, countErr := store.UpdateCountersWhere(ctx, nil, q, add)
		if len(touched) != 0 || len(counted) != 0 {
			t.Fatal(touched, counted)
		}
		if (touchErr == nil) != (i == 0) || (countErr == nil) != (i == 0) {
			t.Fatal(i, touchErr, countErr)
		}
	}
}
