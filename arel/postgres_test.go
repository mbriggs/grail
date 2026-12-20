package arel_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
)

// Shared fixtures use the same tag as record.Relation[itemRow].
type itemRow struct{}
type item = *itemRow

var (
	id    = arel.NumericColumn[item, int32, int64, pgtype.Numeric]("id")
	group = arel.NumericColumn[item, int32, int64, pgtype.Numeric]("team")
	score = arel.NumericColumn[item, int32, int64, pgtype.Numeric]("score")
	title = arel.TextColumn[item]("title")
	attrs = arel.JSONB[item, json.RawMessage]{Column: "attrs"}
	flags = arel.Array[item, string]{Column: "flags"}
	span  = arel.Range[item, pgtype.Range[pgtype.Int4], int32]{Column: "span", Subtype: "int4"}
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) (*pgx.Conn, string, arel.Select[item]) {
	t.Helper()
	pool := testdb.Postgres(t)
	ctx := t.Context()
	acquired, err := pool.Acquire(ctx)
	must(t, err)
	t.Cleanup(acquired.Release)
	db := acquired.Conn()
	const ns = "arel_test"
	_, err = db.Exec(ctx, `CREATE SCHEMA `+ns+`;SET search_path=`+ns+`;
 CREATE TABLE items(id integer PRIMARY KEY,team integer,score integer,title text,
  attrs jsonb,flags text[],span int4range);
 INSERT INTO items VALUES
 (1,10,3,'Blue skies','{"color":"blue"}',ARRAY['x','y'],'[1,5)'),
 (2,10,7,'red skies','{"color":"red"}',ARRAY['y'],'[3,7)'),
 (3,20,2,NULL,NULL,NULL,NULL);`)
	must(t, err)
	return db, ns, arel.From[item](ns, "items")
}

func ids(t *testing.T, db record.DB, q arel.Select[item], want ...int32) {
	t.Helper()
	got, err := record.Pluck(t.Context(), db, id.SelectFrom(q.Order(id.Asc())))
	if err != nil || !slices.Equal(got, want) {
		sql, args, buildErr := q.Build()
		must(t, buildErr)
		t.Fatalf("%s %v: got %v, want %v: %v", sql, args, got, want, err)
	}
}

func TestExpressions(t *testing.T) {
	db, _, q := fixture(t)
	ids(t, db, q.Where(title.Lower().Eq("blue skies"), title.MatchesFold("^blue"), title.Search("english", "sky")), 1)
	ids(t, db, q.Where(attrs.HasKey("color"), attrs.TextAt("color").Eq("red"), attrs.Contains(json.RawMessage(`{"color":"red"}`))), 2)
	ids(t, db, q.Where(flags.ContainsAll([]string{"x"}), flags.Overlaps([]string{"y"}), span.Contains(4), span.Lower().Eq(1), span.Upper().Eq(5)), 1)
	ids(t, db, q.Where(title.IsDistinctFrom("red skies"), score.Mul(2).AddExpr(id).Gt(6)), 1, 3)
	expr := arel.Raw[item, bool]([]string{"score > ", " AND title <> ", ""}, int32(1), "' OR TRUE --")
	ids(t, db, q.Where(expr.Eq(true)), 1, 2)
	label := arel.Case(score.Gt(5), "high").When(score.Eq(2), "low").Else("middle")
	type result struct {
		Label, Display string
		ID             int32
	}
	rows, err := record.Scan[result](t.Context(), db, q.Project(id, label.As("label"), title.Coalesce(arel.Bind[item]("n/a")).As("display")).Order(title.Asc().NullsFirst()))
	must(t, err)
	if len(rows) != 3 || rows[0] != (result{ID: 3, Label: "low", Display: "n/a"}) {
		t.Fatalf("case: %v", rows)
	}
}

func TestReports(t *testing.T) {
	db, _, q := fixture(t)
	type summary struct {
		Mean                   pgtype.Numeric
		Total, Matches, Unique int64
		Team                   int32
		Min, Max               int32
	}
	report := q.Project(group, score.Sum().As("total"), id.Count().Filter(score.Gt(4)).As("matches"),
		title.CountDistinct().As("unique"), score.Min().As("min"), score.Max().As("max"), score.Avg().As("mean")).
		GroupBy(group).Having(score.Sum().Gt(5))
	sums, err := record.Scan[summary](t.Context(), db, report)
	must(t, err)
	if len(sums) != 1 || sums[0].Team != 10 || sums[0].Total != 10 || sums[0].Matches != 1 || sums[0].Unique != 2 || sums[0].Min != 3 || sums[0].Max != 7 {
		t.Fatalf("report: %+v", sums)
	}
	mean, err := sums[0].Mean.Float64Value()
	must(t, err)
	if !mean.Valid || mean.Float64 != 5 {
		t.Fatalf("mean: %v", mean)
	}
	w := arel.PartitionBy[item](group).Order(score.Asc()).Running()
	type running struct {
		ID              int32
		Position, Total int64
	}
	rows, err := record.Scan[running](t.Context(), db, q.Project(id, arel.RowNumber[item]().Over(w).As("position"), score.Sum().Over(w).As("total")).Order(id.Asc()))
	must(t, err)
	if !reflect.DeepEqual(rows, []running{{1, 1, 3}, {2, 2, 10}, {3, 1, 2}}) {
		t.Fatalf("window: %v", rows)
	}
	ids(t, db, q.DistinctOn(group).Order(group.Asc(), score.Desc()), 2, 3)
	groups, err := record.Pluck(t.Context(), db, group.SelectFrom(q.Distinct().Order(group.Asc())))
	must(t, err)
	if !slices.Equal(groups, []int32{10, 20}) {
		t.Fatal(groups)
	}
}

func TestRelationalQueries(t *testing.T) {
	db, ns, q := fixture(t)
	small := q.Where(id.Lte(2))
	big := q.Where(id.Gte(2))
	ids(t, db, small.Union(big), 1, 2, 3)
	ids(t, db, small.UnionAll(big), 1, 2, 2, 3)
	ids(t, db, small.Intersect(big), 2)
	ids(t, db, small.Except(big), 1)
	ids(t, db, arel.Derived(small, "d").Where(id.Gt(1)), 2)
	ids(t, db, arel.From[item]("", "small").With(arel.Named("small", small)), 1, 2)
	walk := arel.From[item]("", "walk")
	step := q.Join(arel.JoinOn(walk, id.Expr().EqExpr(arel.Ref[item]("walk", id).Add(1))))
	ids(t, db, walk.WithRecursive(arel.Recursive("walk", q.Where(id.Eq(1)), step)), 1, 2, 3)
	outer := q.As("o")
	higher := q.As("i").Where(group.Expr().EqExpr(arel.Ref[item]("o", group)), score.Expr().GtExpr(arel.Ref[item]("o", score)))
	ids(t, db, outer.Where(arel.Exists[item](higher)), 1)
	ids(t, db, outer.Where(arel.NotExists[item](higher)), 2, 3)
	ids(t, db, outer.Join(arel.JoinOn[item](higher).Lateral()), 1)
	right := big.As("b")
	j := arel.On(id, right, id).And(group.Expr().EqExpr(arel.Ref[item]("b", group)))
	ids(t, db, outer.Join(j.Left()).Where(arel.Ref[item]("b", id).IsNull()), 1)
	ids(t, db, outer.Join(j.Right()), 2, 3)
	ids(t, db, outer.Join(j.Full()), 1, 2, 3)
	cross := arel.Cross[item](right)
	paired := outer.Join(cross.And(id.Expr().EqExpr(arel.Ref[item]("b", id))).And(id.Eq(2)))
	ids(t, db, paired, 2)
	ids(t, db, outer.Join(cross), 1, 1, 2, 2, 3, 3)
	limited := arel.Cross[item](higher).Lateral().And(id.Eq(3))
	ids(t, db, outer.Join(limited))
	stmt := arel.Update[item](ns, "items").Set(score.Set(42)).Where(id.InQuery(id.SelectFrom(paired)))
	_, err := record.Exec(t.Context(), db, stmt)
	must(t, err)
	ids(t, db, q.Where(score.Eq(42)), 2)
}

func TestLocks(t *testing.T) {
	t.Parallel()
	db, _, q := fixture(t)
	ctx := t.Context()
	other, err := pgx.ConnectConfig(ctx, db.Config())
	must(t, err)
	defer testcases.CloseContext(t, other)
	_, err = other.Exec(ctx, "SET lock_timeout='2s'")
	must(t, err)
	tx, err := db.Begin(ctx)
	must(t, err)
	defer testdb.Rollback(t, tx)
	ids(t, tx, q.Where(id.Eq(1)).ForUpdate(), 1)
	ids(t, other, q.ForUpdate().SkipLocked(), 2, 3)
	_, err = record.Pluck(ctx, other, id.SelectFrom(q.Where(id.Eq(1)).ForShare().NoWait()))
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
		t.Fatalf("expected lock contention, got %v", err)
	}
}

func TestCardinalityLockOrder(t *testing.T) {
	t.Parallel()
	db, _, q := fixture(t)
	ctx := t.Context()
	other, err := pgx.ConnectConfig(ctx, db.Config())
	must(t, err)
	defer testcases.CloseContext(t, other)
	ordered := q.Order(id.Desc()).Limit(1).ForUpdate()
	for name, build := range map[string]func() (string, []any, error){
		"count":  ordered.BuildCount,
		"exists": ordered.BuildExists,
	} {
		t.Run(name, func(t *testing.T) {
			tx, err := db.Begin(ctx)
			must(t, err)
			defer testdb.Rollback(t, tx)
			query, args, err := build()
			must(t, err)
			_, err = tx.Exec(ctx, query, args...)
			must(t, err)
			ids(t, other, q.Order(id.Asc()).ForUpdate().SkipLocked(), 1, 2)
		})
	}
}

func TestMutations(t *testing.T) {
	db, ns, q := fixture(t)
	ctx := t.Context()
	type change struct{ ID, Score int32 }
	run := func(m arel.Mutation[item], want ...change) {
		t.Helper()
		rows, err := record.Scan[change](ctx, db, m.Returning(id, score))
		if err != nil {
			sql, args, _ := m.Build()
			t.Fatalf("%s %v: %v", sql, args, err)
		}
		slices.SortFunc(rows, func(a, b change) int { return int(a.ID - b.ID) })
		if !slices.Equal(rows, want) {
			t.Fatalf("got %v, want %v", rows, want)
		}
	}
	insert := arel.Insert[item](ns, "items")
	batch := [][]arel.Assignment[item]{{id.Set(4), score.Set(40)}, {id.Set(5), score.Set(50)}}
	m := insert.Rows(batch...)
	batch[0][0] = id.Set(99)
	run(m, change{4, 40}, change{5, 50})
	run(m.OnConflict(id))
	run(insert.Values(id.Set(4), score.Set(2)).OnConflict(id).
		Set(score.SetExpr(score.AddExpr(score.Excluded()))).Where(score.Gt(10)), change{4, 42})
	run(insert.FromSelect(q.Project(id.Add(10), score.Sub(1)).Where(id.Eq(4)), id, score), change{14, 41})
	other := arel.Named("other", q.Where(id.Eq(5)))
	run(arel.Update[item](ns, "items").Set(score.SetExpr(arel.Ref[item]("other", score).Add(3))).
		From(other).Where(id.Eq(14)), change{14, 53})
	run(arel.Delete[item](ns, "items").From(other).
		Where(score.Expr().GtExpr(arel.Ref[item]("other", score))), change{14, 53})
	ids(t, db, q, 1, 2, 3, 4, 5)
}

func TestMutationValidation(t *testing.T) {
	insert := arel.Insert[item]("public", "items")
	for _, m := range []arel.Mutation[item]{
		arel.Update[item]("public", "items").Set(score.Set(0)),
		arel.Delete[item]("public", "items").Where(),
		insert.Values(id.Set(1), score.Set(3)).Values(score.Set(2), id.Set(4)),
		insert.Values(id.Set(1), id.Set(2)),
		insert.Values(id.Set(1)).OnConflict().Set(score.Set(1)),
	} {
		if sql, _, err := m.Build(); err == nil || sql != "" {
			t.Errorf("invalid mutation produced %q", sql)
		}
	}
	sql, _, err := arel.Delete[item]("public", "items").AllRows().Build()
	if err != nil || sql != `DELETE FROM "public"."items"` {
		t.Fatalf("%q %v", sql, err)
	}
}

func TestReusableExpressions(t *testing.T) {
	db, _, q := fixture(t)
	ctx := t.Context()
	band := arel.Case(score.Gte(5), int32(1)).Else(int32(0))
	type summary struct {
		Band int32
		N    int64
	}
	report := q.Project(band.As("band"), arel.Count[item]().As("n")).GroupBy(band).Order(band.Asc())
	rows, err := record.Scan[summary](ctx, db, report)
	if err != nil {
		sql, args, buildErr := report.Build()
		must(t, buildErr)
		t.Fatalf("%s %v: %v", sql, args, err)
	}
	if !reflect.DeepEqual(rows, []summary{{0, 2}, {1, 1}}) {
		t.Fatal(rows)
	}
}

func TestExec(t *testing.T) {
	db, ns, q := fixture(t)
	remove := arel.Delete[item](ns, "items")
	if _, err := record.Exec(t.Context(), nil, remove); err == nil {
		t.Fatal("unfiltered delete")
	}
	tag, err := record.Exec(t.Context(), db, remove.Where(group.Eq(10)))
	must(t, err)
	if tag.RowsAffected() != 2 {
		t.Fatal(tag)
	}
	ids(t, db, q, 3)
}

func TestGroupingSets(t *testing.T) {
	db, _, q := fixture(t)
	for _, tc := range []struct {
		name     string
		grouping arel.Term[item]
		counts   []int64
	}{
		{"rollup", arel.Rollup[item](group, id), []int64{1, 1, 1, 1, 2, 3}},
		{"cube", arel.Cube[item](group, id), []int64{1, 1, 1, 1, 1, 1, 1, 2, 3}},
		{"sets", arel.GroupingSets[item](arel.Dimension[item](group, id), arel.Dimension[item]()), []int64{1, 1, 1, 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			count := arel.Count[item]()
			got, err := record.Pluck(t.Context(), db, count.SelectFrom(q.GroupBy(tc.grouping).Order(count.Asc())))
			must(t, err)
			if !slices.Equal(got, tc.counts) {
				t.Fatalf("counts %v", got)
			}
		})
	}
}

func TestNullableResults(t *testing.T) {
	db, _, q := fixture(t)
	ctx := t.Context()
	labels, err := record.PluckNull(ctx, db, arel.Case(score.Eq(3), "first").End().SelectFrom(q.Order(id.Asc())))
	if err != nil || len(labels) != 3 || labels[0] == nil || *labels[0] != "first" || labels[1] != nil {
		t.Fatal(labels, err)
	}
	totals, err := record.PluckNull(ctx, db, score.Sum().SelectFrom(q.Where(id.In())))
	if err != nil || len(totals) != 1 || totals[0] != nil {
		t.Fatal(totals, err)
	}
	ids(t, db, q.Where(title.Lower().Like("blue%")), 1)
}

func TestRangeSubtype(t *testing.T) {
	db, _, q := fixture(t)
	_, err := db.Exec(t.Context(), `
 CREATE SCHEMA "Size""s";
 CREATE TYPE "Size""s"."rank.label" AS ENUM ('small','medium','large');
 CREATE TYPE sizes AS RANGE (subtype = "Size""s"."rank.label");
 ALTER TABLE items ADD COLUMN sizes sizes;
 UPDATE items SET sizes = '[small,large)' WHERE id=1;`)
	must(t, err)
	sizes := arel.Range[item, string, string]{Column: "sizes", Subtype: "rank.label", SubtypeSchema: `Size"s`}
	ids(t, db, q.Where(sizes.Contains("medium")), 1)
	ids(t, db, q.Where(sizes.Contains("large")))
}

// A joined lookup in a savepoint locks only the selected alias. The
// outer transaction owns that lock after the savepoint is released.
func TestJoinedLockScope(t *testing.T) {
	db, _, q := fixture(t)
	ctx := t.Context()
	other, err := pgx.ConnectConfig(ctx, db.Config())
	must(t, err)
	defer testcases.CloseContext(t, other)
	owner, err := db.Begin(ctx)
	must(t, err)
	defer testdb.Rollback(t, owner)
	peer := arel.JoinOnAs[item](q, "peer", arel.Ref[item]("peer", id).Eq(2))
	joined := q.As("target").Where(id.Eq(1)).Join(peer).ForUpdate().LockOf("target")
	must(t, record.TransactionFunc(ctx, owner, func(tx pgx.Tx) error {
		ids(t, tx, joined, 1)
		return nil
	}))
	ids(t, other, q.ForUpdate().SkipLocked(), 2, 3)
	must(t, owner.Rollback(ctx))
	ids(t, other, q.ForUpdate().NoWait(), 1, 2, 3)
}

func TestOperatorResults(t *testing.T) {
	db, ns, q := fixture(t)
	ids(t, db, q.Where(flags.ContainedBy([]string{"y"})), 2)
	ids(t, db, q.Where(attrs.ContainedBy(json.RawMessage(`{"color":"blue","other":true}`)), attrs.HasAll("color"), attrs.HasAny("other", "color"), attrs.Path("color").Eq(json.RawMessage(`"blue"`))), 1)
	interval := func(lo, hi int32) pgtype.Range[pgtype.Int4] {
		return pgtype.Range[pgtype.Int4]{Lower: pgtype.Int4{Int32: lo, Valid: true}, Upper: pgtype.Int4{Int32: hi, Valid: true}, LowerType: pgtype.Inclusive, UpperType: pgtype.Exclusive, Valid: true}
	}
	ids(t, db, q.Where(span.Adjacent(interval(5, 7))), 1)
	ids(t, db, q.Where(span.ContainedBy(interval(2, 9)), span.ContainsRange(interval(4, 6)), span.Overlaps(interval(6, 8))), 2)
	_, err := db.Exec(t.Context(), "ALTER TABLE items ADD COLUMN search tsvector GENERATED ALWAYS AS (to_tsvector('english', title)) STORED")
	must(t, err)
	search := arel.TSVector[item, string]{Column: "search"}
	ids(t, db, q.Where(search.Search("english", "blue")), 1)
	ids(t, db, q.Where(search.PlainSearch("english", "red sky")), 2)
	ids(t, db, q.Where(id.NotInQuery(score.SelectFrom(q))), 1)
	ids(t, db, q.Where(title.Matches("^Blue"), title.Concat("!").Matches("skies!$"), title.Upper().MatchesFold("^blue")), 1)
	ids(t, db, q.Where(score.GtColumn(id), score.GteColumn(id), id.LtColumn(score), id.LteColumn(score)), 1, 2)
	ids(t, db, q.Where(score.IsNotDistinctFrom(3), score.Expr().InQuery(id.SelectFrom(q)), id.Expr().NotInQuery(score.SelectFrom(q))), 1)
	ids(t, db, q.Where(score.Div(2).Mul(2).Sub(1).Eq(5)), 2)
	ids(t, db, q.Where(score.SubExpr(id).MulExpr(id).DivExpr(id).Eq(5)), 2)
	ids(t, db, q.Where(score.MulExpr(id).Div(2).Eq(7), score.DivExpr(id).SubExpr(id).Eq(1)), 2)
	ids(t, db, q.Where(score.Expr().GteExpr(id), score.Expr().LteExpr(group)), 1, 2)
	ids(t, db, q.Where(arel.ColumnEqualKey[item]("id", arel.Arg("pg_catalog", "int4", int32(3)))), 3)
	w := arel.PartitionBy[item](group).Order(score.Asc())
	var lag, lead int32
	var rank, dense int64
	var above bool
	sql, args, err := q.Project(score.Lag().Over(w), score.Lead().Over(w), arel.Rank[item]().Over(w), arel.DenseRank[item]().Over(w), score.Gt(4)).Order(id.Asc()).Build()
	must(t, err)
	rows, err := db.Query(t.Context(), sql, args...)
	must(t, err)
	defer rows.Close()
	var count int
	for rows.Next() {
		var before, after *int32
		must(t, rows.Scan(&before, &after, &rank, &dense, &above))
		count++
		if before != nil {
			lag = *before
		}
		if after != nil {
			lead = *after
		}
		if rank != dense || rank != []int64{1, 2, 1}[count-1] || above != (count == 2) {
			t.Fatal(count, rank, dense, above)
		}
	}
	must(t, rows.Err())
	if count != 3 || lag != 3 || lead != 7 {
		t.Fatal(count, lag, lead)
	}
	_, err = db.Exec(t.Context(), "CREATE TABLE copies(id integer)")
	must(t, err)
	sql, args, err = arel.InsertFrom(arel.Insert[item](ns, "copies"), q.Where(score.Gt(4)).Project(id), id).Build()
	must(t, err)
	_, err = db.Exec(t.Context(), sql, args...)
	must(t, err)
	ids(t, db, arel.From[item](ns, "copies"), 2)
}
