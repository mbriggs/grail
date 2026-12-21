package pg_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

func TestRailsProjections(t *testing.T) {
	ctx := t.Context()
	const setup = `CREATE TEMPORARY TABLE samples(id bigint PRIMARY KEY, label text, score bigint);
 INSERT INTO samples VALUES (3,'B',NULL),(1,'A',4),(2,'A',7)`
	db, want := railsComparison(t, `
class Sample < ActiveRecord::Base; end
ActiveRecord::Base.connection.execute("`+setup+`")
q = Sample.order(:id)
puts JSON.generate([
 q.offset(1).pick(:label,:score),
 q.pluck(:label,:score),
 Sample.order(:label).distinct.pluck(:label),
 q.offset(2).pick(:score),
 q.ids,
 q.limit(2).offset(1).pluck(:score)
])
`)
	if _, err := db.Exec(ctx, setup); err != nil {
		t.Fatal(err)
	}
	type sample struct{}
	type result struct {
		Score *int64
		Label string
	}
	label := arel.TextColumn[*sample]("label")
	id := arel.NumericColumn[*sample, int64, int64, float64]("id")
	score := arel.Column[*sample, int64]("score")
	src := arel.From[*sample]("", "samples")
	q := src.Order(id.Asc())
	pair := func(q arel.Select[*sample]) arel.RowProjection[result] {
		return arel.SelectInto(q, arel.Into(label, func(r *result) *string { return &r.Label }), arel.IntoNull(score, func(r *result) **int64 { return &r.Score }))
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	picked, err := record.Pick(ctx, pgdb.Wrap(db), pair(q.Offset(1)))
	check(err)
	rows, err := record.Pluck(ctx, pgdb.Wrap(db), pair(q))
	check(err)
	labels, err := record.Pluck(ctx, pgdb.Wrap(db), label.SelectFrom(src.Order(label.Asc()).Distinct()))
	check(err)
	null, err := record.PickNull(ctx, pgdb.Wrap(db), score.SelectFrom(q.Offset(2)))
	check(err)
	ids, err := record.Pluck(ctx, pgdb.Wrap(db), id.SelectFrom(q))
	check(err)
	scores, err := record.PluckNull(ctx, pgdb.Wrap(db), score.SelectFrom(q.Limit(2).Offset(1)))
	check(err)
	pairs := make([][]any, len(rows))
	for i, r := range rows {
		pairs[i] = []any{r.Label, r.Score}
	}
	got, err := json.Marshal([]any{[]any{picked.Label, picked.Score}, pairs, labels, null, ids, scores})
	check(err)
	if !bytes.Equal(bytes.TrimSpace(want), got) {
		t.Fatalf("Rails %sGrail %s", want, got)
	}
	if _, err := record.PickNull(ctx, pgdb.Wrap(db), score.SelectFrom(q.Offset(3))); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := record.Pick(ctx, pgdb.Wrap(db), pair(q.Limit(0))); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}
