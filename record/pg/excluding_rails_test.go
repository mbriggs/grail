package pg_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

func TestRailsExcluding(t *testing.T) {
	ctx := t.Context()
	const setup = `CREATE TEMPORARY TABLE seats(id integer PRIMARY KEY, label text);
 INSERT INTO seats VALUES(1,'A'),(2,'B'),(3,'A'),(4,'B')`
	db, want := railsComparison(t, `
ActiveRecord::Base.connection.execute("`+setup+`")
class Seat < ActiveRecord::Base; end
q=Seat.all
a,b=Seat.find([1,4])
a.label="changed"
scope=q.where(label:"B")
puts JSON.generate([q.excluding,q.excluding(a),q.excluding(a,b,a),q.excluding(scope),
 q.excluding(a,scope),scope.excluding(b),q.excluding(q.order(id: :desc).limit(2).offset(1))].map{|s| s.order(:id).ids})
`)
	if _, err := db.Exec(ctx, setup); err != nil {
		t.Fatal(err)
	}
	type seat struct {
		Label string
		ID    int32
	}
	q := pgRelation[seat]("", "seats").WithBatchSchema(&record.BatchSchema[seat]{Keys: []record.BatchKey{{Primary: true, Columns: []string{"id"}}}, Columns: map[string]func(*seat) any{"id": func(s *seat) any { return s.ID }}})
	id := arel.Column[*seat, int32]("id")
	label := arel.TextColumn[*seat]("label")
	a, b := seat{ID: 1, Label: "changed"}, seat{ID: 4, Label: ""}
	scope := q.As("inner").Where(label.Eq("B"))
	var got [][]int32
	for _, s := range []record.Relation[seat]{q.Excluding(), q.Excluding(a), q.Excluding(a, b, a), q.ExcludingQuery(scope), q.Excluding(a).ExcludingQuery(scope), scope.Excluding(b), q.ExcludingQuery(q.Order(id.Desc()).Limit(2).Offset(1))} {
		ids, err := record.Pluck(ctx, pgdb.Wrap(db), id.SelectFrom(s.Order(id.Asc())))
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, ids)
	}
	data, err := json.Marshal(got)
	if err != nil || !bytes.Equal(bytes.TrimSpace(want), data) {
		t.Fatalf("Rails %s\nGrail %s (%v)", want, data, err)
	}
	if _, deleteAllErr := q.Excluding().DeleteAll(ctx, nil); deleteAllErr == nil {
		t.Fatal("empty exclusion authorized unfiltered delete")
	}

	// Grail resolves the excluded identities at execution time. A NULL in
	// the subquery must not hide every row through SQL's NOT IN semantics.
	late := q.ExcludingQuery(q.Where(label.Eq("C")))
	if _, execErr := db.Exec(ctx, "UPDATE seats SET label='C' WHERE id=1"); execErr != nil {
		t.Fatal(execErr)
	}
	nulls := q.Query().Project(arel.Raw[*seat, int32]([]string{"NULL::integer"}).As("id"))
	n, err := late.ExcludingQuery(nulls).Count(ctx, pgdb.Wrap(db))
	if err != nil || n != 3 {
		t.Fatal(n, err)
	}
}

func TestExclusionWithoutIdentity(t *testing.T) {
	type item struct{}
	q := pgRelation[item]("", "items")
	for _, s := range []record.Relation[item]{q.Excluding(item{}), q.ExcludingQuery(q)} {
		if _, _, err := s.Query().Build(); err == nil {
			t.Fatal("missing key accepted")
		}
		if _, err := s.DeleteAll(t.Context(), nil); err == nil {
			t.Fatal("missing key permitted deletion")
		}
	}
}
