package pg_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

// Compare the two pagination rules and distinct aggregation with the local
// Active Record implementation. Both sessions use private temporary tables.
func TestRailsCalculations(t *testing.T) {
	ctx := t.Context()
	const setup = `CREATE TEMPORARY TABLE readings(id integer PRIMARY KEY, station text, amount integer);
 INSERT INTO readings VALUES(1,'A',NULL),(2,'A',2),(3,'B',2),(4,'B',6),(5,'B',6),(6,'C',NULL)`
	db, want := railsComparison(t, `
class Reading < ActiveRecord::Base; end
ActiveRecord::Base.connection.execute("`+setup+`")
q = Reading.order(:id)
scopes = [q, q.reorder(nil).distinct, q.limit(2), q.offset(1).limit(2), q.limit(0),
          q.where(station: "C"), q.where(station: "D"), q.where(station: "B")]
qualified = q.having("COUNT(*) = 6")
scopes.concat([qualified, qualified.distinct, q.having("COUNT(*) > 6")])
results = scopes.map do |s|
 [s.count(:amount),s.sum(:amount),s.average(:amount)&.to_f,s.minimum(:amount),s.maximum(:amount)]
end
g = Reading.group(:station).order(:station).distinct.limit(2).offset(1)
puts JSON.generate([results,g.sum(:amount).to_a,g.average(:amount).map { |k,v| [k,v&.to_f] }])
`)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := db.Exec(ctx, setup)
	check(err)
	type reading struct {
		Station *string
		ID      int32
	}
	src := arel.From[*reading]("", "readings")
	id := arel.Column[*reading, int32]("id")
	station := arel.TextColumn[*reading]("station")
	amount := arel.NumericColumn[*reading, int32, int64, pgtype.Numeric]("amount")
	q := src.Order(id.Asc())
	number := func(n *pgtype.Numeric) any {
		if n == nil {
			return nil
		}
		f, float64ValueErr := n.Float64Value()
		check(float64ValueErr)
		if !f.Valid {
			t.Fatal("invalid numeric")
		}
		return f.Float64
	}
	var results [][]any
	qualified := q.Having(arel.Count[*reading]().Eq(6))
	for _, s := range []arel.Select[*reading]{
		q, src.Distinct(), q.Limit(2), q.Offset(1).Limit(2), q.Limit(0),
		q.Where(station.Eq("C")), q.Where(station.Eq("D")), q.Where(station.Eq("B")),
		qualified, qualified.Distinct(), q.Having(arel.Count[*reading]().Gt(6)),
	} {
		count, pickErr := record.Pick(ctx, pgdb.Wrap(db), arel.CountOf(s, amount))
		check(pickErr)
		sum, pickErr := record.Pick(ctx, pgdb.Wrap(db), arel.Sum(s, amount))
		if i := len(results); i == 2 || i == 3 {
			// Rails applies a page to the total, not to the rows. Grail refuses instead.
			if pickErr == nil {
				t.Errorf("scope %d: total of a page: %v", i, sum)
			}
			results = append(results, []any{count, "refused", "refused", "refused", "refused"})
			continue
		}
		check(pickErr)
		mean, pickErr := record.Pick(ctx, pgdb.Wrap(db), arel.Average(s, amount))
		check(pickErr)
		lo, pickErr := record.Pick(ctx, pgdb.Wrap(db), arel.Minimum(s, amount))
		check(pickErr)
		hi, pickErr := record.Pick(ctx, pgdb.Wrap(db), arel.Maximum(s, amount))
		check(pickErr)
		results = append(results, []any{count, sum, number(mean), lo, hi})
	}
	type group struct {
		Mean    *pgtype.Numeric
		Station string
		Total   int64
	}
	g := src.GroupBy(station).Order(station.Asc()).Limit(2).Offset(1)
	groups, err := record.Pluck(ctx, pgdb.Wrap(db), arel.SelectInto(g,
		arel.Into(station, func(r *group) *string { return &r.Station }),
		arel.Into(amount.SumDistinct().Coalesce(arel.Bind[*reading](int64(0))), func(r *group) *int64 { return &r.Total }),
		arel.IntoNull(amount.AvgDistinct(), func(r *group) **pgtype.Numeric { return &r.Mean })))
	check(err)
	var sums, means [][]any
	for _, r := range groups {
		sums = append(sums, []any{r.Station, r.Total})
		means = append(means, []any{r.Station, number(r.Mean)})
	}
	got, err := json.Marshal([]any{results, sums, means})
	check(err)
	var ruby [][][]any
	check(json.Unmarshal(want, &ruby))
	for _, page := range ruby[0][2:4] {
		for i := range page[1:] {
			page[1+i] = "refused"
		}
	}
	expected, err := json.Marshal(ruby)
	check(err)
	if !bytes.Equal(got, expected) {
		t.Fatalf("Rails %s\nGrail %s", expected, got)
	}
}

func TestRailsCardinality(t *testing.T) {
	ctx := t.Context()
	const setup = `CREATE TEMPORARY TABLE readings(id integer PRIMARY KEY, station text);
 INSERT INTO readings VALUES(1,'A'),(2,'A'),(3,'B'),(4,NULL)`
	db, want := railsComparison(t, `
class Reading < ActiveRecord::Base; end
ActiveRecord::Base.connection.execute("`+setup+`")
q = Reading.order(:id)
scopes = [q, q.limit(0), q.limit(1), q.limit(8), q.offset(3), q.offset(4),
          q.offset(2).limit(1), q.where(station: "A"), q.where(station: nil)]
joined = Reading.joins("JOIN readings peers ON readings.station = peers.station").order("peers.id DESC").distinct
scopes.concat([joined, joined.limit(1), joined.offset(2), joined.limit(3).offset(1), joined.offset(3)])
whole = q.having("COUNT(*) = 4")
scopes.concat([whole, whole.limit(1), whole.offset(1), q.having("COUNT(*) > 4"),
               q.where(station: "absent").having("COUNT(*) = 0")])
groups = Reading.group(:station)
puts JSON.generate([scopes.map { |s| [s.empty?,s.any?,s.one?,s.many?] },
                    [groups,groups.limit(1),groups.offset(2),groups.offset(3),groups.having("COUNT(*) > 1")].map { |s| [s.empty?,s.any?,s.one?,s.many?] }])
`)
	if _, err := db.Exec(ctx, setup); err != nil {
		t.Fatal(err)
	}
	type reading struct {
		Station *string
		ID      int32
	}
	base := pgRelation[reading]("", "readings")
	station := arel.TextColumn[*reading]("station")
	q := base.Order(arel.Column[*reading, int32]("id").Asc())
	check := func(result bool, err error) bool {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	joined := base.Join(arel.On(station, base.As("peers"), station)).Order(sqlcore.OrderFrom[*reading]("peers", arel.Column[*reading, int32]("id").Desc())).Distinct()
	whole := q.Having(arel.Count[*reading]().Eq(4))
	var rows, groups [][]bool
	for _, s := range []record.Relation[reading]{q, q.Limit(0), q.Limit(1), q.Limit(8), q.Offset(3), q.Offset(4), q.Offset(2).Limit(1), q.Where(station.Eq("A")), q.Where(station.IsNull()), joined, joined.Limit(1), joined.Offset(2), joined.Limit(3).Offset(1), joined.Offset(3),
		whole, whole.Limit(1), whole.Offset(1), q.Having(arel.Count[*reading]().Gt(4)),
		q.Where(station.Eq("absent")).Having(arel.Count[*reading]().Eq(0)),
	} {
		found := check(s.Exists(ctx, pgdb.Wrap(db)))
		rows = append(rows, []bool{!found, found, check(s.One(ctx, pgdb.Wrap(db))), check(s.Many(ctx, pgdb.Wrap(db)))})
	}
	g := base.GroupBy(station)
	for _, s := range []record.Relation[reading]{g, g.Limit(1), g.Offset(2), g.Offset(3), g.Having(arel.Count[*reading]().Gt(1))} {
		found := check(s.Exists(ctx, pgdb.Wrap(db)))
		groups = append(groups, []bool{!found, found, check(s.One(ctx, pgdb.Wrap(db))), check(s.Many(ctx, pgdb.Wrap(db)))})
	}
	got, err := json.Marshal([][][]bool{rows, groups})
	if err != nil || !bytes.Equal(bytes.TrimSpace(want), got) {
		t.Fatalf("Rails %s\nGrail %s (%v)", want, got, err)
	}
}
