package arel_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/catalogsql"
	"github.com/mbriggs/grail/internal/sqlcore"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

func TestWriteBounds(t *testing.T) {
	q := arel.From[item]("public", "items")
	filtered := q.Where(id.Eq(1))
	view := arel.FromView[item]("public", "items").Where(id.Eq(1))
	for _, unsafe := range []arel.Select[item]{view, q, filtered.Limit(1), filtered.Offset(1), filtered.Order(id.Desc()), filtered.As("alias"), filtered.ForUpdate(), filtered.Distinct()} {
		if _, err := sqlcore.FilteredDelete(unsafe); err == nil {
			t.Fatal("unsafe delete")
		}
		if _, err := sqlcore.FilteredUpdate(unsafe, score.Set(1)); err == nil {
			t.Fatal("unsafe update")
		}
	}
	for _, wait := range []func() arel.Select[item]{q.SkipLocked, q.NoWait} {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("wait without lock silently accepted")
				}
			}()
			wait()
		}()
	}
	stmt := arel.Insert[item]("public", "items").Values(id.Set(1))
	for _, bad := range []arel.Mutation[item]{stmt.OnConstraint(""), stmt.OnConflict(id, id), stmt.ConflictWhere(title.IsNotNull()), stmt.OnConstraint("pk").ConflictWhere(title.IsNotNull())} {
		if _, _, err := bad.Build(); err == nil {
			t.Fatal("invalid conflict target accepted")
		}
	}
	if got := arel.EscapeLike(`_%a\b`); got != `\_\%a\\b` {
		t.Fatal(got)
	}
}

func TestScopedWrites(t *testing.T) {
	db, ns, q := fixture(t)
	ctx := t.Context()
	rows := itemRelation(ns, "items").Where(group.Eq(10))
	for _, scope := range []record.Relation[itemRow]{rows.Limit(0), rows.Offset(2)} {
		ok, err := scope.Exists(ctx, pgdb.Wrap(db))
		must(t, err)
		if ok {
			t.Fatal("ignored pagination")
		}
	}
	first := rows.Order(id.Desc()).Reorder(id.Asc()).Limit(1)
	ids(t, db, first.Query(), 1)
	n, err := rows.UpdateAll(ctx, pgdb.Wrap(db), score.SetExpr(score.Add(1)))
	must(t, err)
	if n != 2 {
		t.Fatal(n)
	}
	ids(t, db, q.Where(score.Gt(3)), 1, 2)
	n, err = rows.DeleteAll(ctx, pgdb.Wrap(db))
	must(t, err)
	if n != 2 {
		t.Fatal(n)
	}
	ids(t, db, q, 3)
}

func TestConflictTargets(t *testing.T) {
	db, ns, q := fixture(t)
	ctx := t.Context()
	_, err := db.Exec(ctx, "CREATE UNIQUE INDEX titled ON items(title) WHERE title IS NOT NULL")
	must(t, err)
	m := arel.Insert[item](ns, "items").Values(id.Set(4), title.Set("Blue skies"), score.Set(8)).
		OnConflict(title).ConflictWhere(title.IsNotNull()).Set(score.SetExpr(score.Excluded())).Where(score.Lt(8))
	for _, want := range []int64{1, 0} {
		tag, execErr := pgdb.Exec(ctx, db, m)
		must(t, execErr)
		if tag.RowsAffected() != want {
			t.Fatal(tag)
		}
	}
	ids(t, db, q.Where(score.Eq(8)), 1)
	tag, err := pgdb.Exec(ctx, db, arel.Insert[item](ns, "items").Values(id.Set(1)).OnConstraint("items_pkey"))
	must(t, err)
	if tag.RowsAffected() != 0 {
		t.Fatal(tag)
	}
}

// A sixth run is the first for which PostgreSQL considers a plan without the values.
func TestConflictPredicateValues(t *testing.T) {
	db, ns, q := fixture(t)
	ctx := t.Context()
	awkward := `it's a \' "test"`
	_, err := db.Exec(ctx, "CREATE UNIQUE INDEX hot ON items(score) WHERE title = E'it''s a \\\\'' \"test\"'; CREATE UNIQUE INDEX team ON items(title) WHERE team = -7")
	must(t, err)
	for i := range int32(8) {
		m := arel.Insert[item](ns, "items").Values(id.Set(10+i), title.Set(awkward), score.Set(50)).
			OnConflict(score).ConflictWhere(title.Eq(awkward)).Set(score.SetExpr(score.Excluded()))
		_, err = pgdb.Exec(ctx, db, m)
		must(t, err)
	}
	ids(t, db, q.Where(score.Eq(50)), 10)
	_, err = db.Exec(ctx, "SET plan_cache_mode=force_generic_plan")
	must(t, err)
	for i := range int32(2) {
		m := arel.Insert[item](ns, "items").Values(id.Set(20+i), title.Set("x"), group.Set(-7)).OnConflict(title).ConflictWhere(group.Eq(-7))
		_, err = pgdb.Exec(ctx, db, m)
		must(t, err)
	}
	ids(t, db, q.Where(group.Eq(-7)), 20)
	// One predicate in both places. The second needs a parameter of its own.
	hot := title.Eq(awkward)
	tag, err := pgdb.Exec(ctx, db, arel.Insert[item](ns, "items").Values(id.Set(10), title.Set(awkward), score.Set(50), group.Set(3)).
		OnConflict(score).ConflictWhere(hot).Set(group.SetExpr(group.Excluded())).Where(hot))
	must(t, err)
	if tag.RowsAffected() != 1 {
		t.Errorf("a predicate used twice updated %d rows", tag.RowsAffected())
	}
	m := arel.Insert[item](ns, "items").Values(id.Set(30)).OnConflict(title).ConflictWhere(title.Eq("a\x00b"))
	if _, _, err := m.Build(); err == nil {
		t.Fatal("accepted NUL")
	}
}

func TestTransactionOptions(t *testing.T) {
	db, ns, q := fixture(t)
	ctx := t.Context()
	got, err := pgdb.Transaction(ctx, db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) (int, error) {
		var isolation string
		must(t, tx.QueryRow(ctx, "SHOW transaction_isolation").Scan(&isolation))
		if isolation != "repeatable read" {
			t.Fatal(isolation)
		}
		_, err := itemRelation(ns, "items").Where(id.Eq(3)).DeleteAll(ctx, pgdb.Wrap(tx))
		must(t, err)
		_, err = pgdb.Exec(ctx, tx, arel.Insert[item](ns, "items").Values(id.Set(1)))
		return 1, fmt.Errorf("insert: %w", err)
	})
	if got != 0 || !pgdb.Constraint(err, pgdb.UniqueViolation, "items_pkey") || pgdb.Constraint(err, pgdb.UniqueViolation, "other") {
		t.Fatalf("%v %v", got, err)
	}
	ids(t, db, q, 1, 2, 3)
}

func TestTupleBounds(t *testing.T) {
	q := arel.From[item]("public", "items")
	fields := []arel.Expr[item, any]{arel.Column[item, any]("id").Expr(), arel.Column[item, any]("score").Expr()}
	for _, bad := range []arel.Predicate[item]{sqlcore.InTuples[item](nil, nil), sqlcore.InTuples([]arel.Expr[item, any]{{}}, [][]any{{1}}), sqlcore.InTuples(fields, [][]any{{1}})} {
		if _, _, err := q.Where(bad).Build(); err == nil {
			t.Fatal("invalid tuple accepted")
		}
	}
	if sql, args, err := q.Where(sqlcore.InTuples(fields, nil)).Build(); err != nil || !strings.Contains(sql, "FALSE") || len(args) != 0 {
		t.Fatal(sql, args, err)
	}
	keys := [][]any{{1, 2}, {3, 4}}
	scoped := q.Where(sqlcore.InTuples(fields, keys))
	keys[0][0] = 9
	for d, want := range map[arel.Dialect]string{arel.PostgreSQL: "IN (($1, $2), ($3, $4))", arel.SQLite: "IN (VALUES (?1, ?2), (?3, ?4))"} {
		sql, args, err := scoped.BuildFor(d)
		if err != nil || !strings.Contains(sql, want) || !slices.Equal(args, []any{1, 2, 3, 4}) {
			t.Fatal(sql, args, err)
		}
	}
}

func TestNativeConflictTarget(t *testing.T) {
	base := arel.Insert[item]("", "items").Values(title.Set("A"), score.Set(3))
	target := sqlcore.OnConflictSQL(base, arel.SQLite, catalogsql.Trusted("(lower(title)) WHERE score > 0")).Set(score.SetExpr(score.Excluded()))
	sql, args, err := target.BuildFor(arel.SQLite)
	if err != nil || len(args) != 2 || !strings.Contains(sql, "ON CONFLICT (lower(title)) WHERE score > 0 DO UPDATE SET") {
		t.Fatal(sql, args, err)
	}
	if _, _, err := target.BuildFor(arel.PostgreSQL); err == nil {
		t.Fatal("wrong dialect")
	}
	if _, _, err := target.ConflictWhere(score.Gt(2)).BuildFor(arel.SQLite); err == nil {
		t.Fatal("extra predicate")
	}
	if _, _, err := sqlcore.OnConflictSQL(base, arel.PostgreSQL, catalogsql.Trusted("")).Build(); err == nil {
		t.Fatal("empty index")
	}
	for _, m := range []arel.Mutation[item]{target.OnConstraint("items_unique"), target.OnConflict(title)} {
		sql, _, err := m.Build()
		if err != nil || strings.Contains(sql, "lower") {
			t.Fatal(sql, err)
		}
	}
}

func TestAssociationCountScope(t *testing.T) {
	type node struct{}
	table := arel.From[node]("", "_grail_child")
	label := arel.Column[node, string]("label")
	keys := []string{"id"}
	count := sqlcore.AssociationCount[node](table.Where(label.Eq("draft")), "", keys, []string{"parent_id"})
	keys[0] = "changed"
	for _, dialect := range []arel.Dialect{arel.PostgreSQL, arel.SQLite} {
		query, args, err := table.Project(count).Where(label.Eq("root")).BuildFor(dialect)
		child := `"_grail_child_"."parent_id"`
		if dialect == arel.SQLite {
			child = "+" + child
		}
		if err != nil || !strings.Contains(query, `"_grail_child"."id" = `+child) ||
			!slices.Equal(args, []any{"draft", "root"}) {
			t.Fatal(query, args, err)
		}
	}
	for _, dialect := range []arel.Dialect{arel.PostgreSQL, arel.SQLite} {
		query, _, err := table.As("_GRAIL_CHILD").Project(count).BuildFor(dialect)
		if err != nil || strings.Contains(query, `"_grail_child_"."parent_id"`) != (dialect == arel.SQLite) {
			t.Fatal(query, err)
		}
	}
	for _, keys := range [][]string{nil, {"a", "b"}} {
		invalid := sqlcore.AssociationCount[node](table, "", keys, []string{"parent_id"})
		if _, _, err := table.Project(invalid).Build(); err == nil {
			t.Fatal("accepted mismatched association keys")
		}
	}
}

func TestGroupedWriteBounds(t *testing.T) {
	base := arel.From[item]("public", "items")
	q := base.GroupBy(id).Having(arel.Count[item]().Gt(1))
	for i, bad := range []arel.Select[item]{
		base.GroupBy(id), base.Having(id.Eq(1)), q.As("alias"), q.Distinct(), q.DistinctOn(id),
		q.ForUpdate(), q.Project(score),
		arel.Derived(base, "derived").GroupBy(id).Where(id.Eq(1)),
		arel.Function[item]("public", "f").GroupBy(id).Where(id.Eq(1)),
	} {
		if _, err := sqlcore.GroupedWriteScope(bad, []string{"id"}, nil); err == nil {
			t.Errorf("accepted unsafe scope %d", i)
		}
	}
	for _, key := range [][]string{nil, {""}, {"id", "tenant_id"}} {
		if _, err := sqlcore.GroupedWriteScope(q, key, nil); err == nil {
			t.Errorf("accepted incomplete key %v", key)
		}
	}
}

func TestGroupedWriteComparisons(t *testing.T) {
	ctx := t.Context()
	db, _, base := fixture(t)
	// The joined source is absent outside the subquery. Base-row
	// comparisons can be repeated there with their original bind slots,
	// preserving the entire OR and NOT.
	joined, alias := sqlcore.JoinParent(base, "items", "", []string{"team"}, []string{"team"})
	q := sqlcore.WhereAssociationKey(joined, alias, []string{"id"}, []arel.Argument{arel.Arg("pg_catalog", "int4", 1)}, []string{"team"}).
		Where(group.Eq(10).And(score.Eq(3).Or(title.Eq("red skies"))), id.Eq(3).Not()).GroupBy(id)
	scope, err := sqlcore.GroupedWriteScope(q, []string{"id"}, nil)
	must(t, err)
	stmt, err := sqlcore.FilteredUpdate(scope, score.Set(11))
	must(t, err)
	text, args, err := stmt.Build()
	must(t, err)
	if len(args) != 6 {
		t.Fatalf("expected a shared team bind: %s %v", text, args)
	}
	tag, err := db.Exec(ctx, text, args...)
	must(t, err)
	if tag.RowsAffected() != 2 {
		t.Fatal(tag)
	}
	ids(t, db, base.Where(score.Eq(11)), 1, 2)
}

// Without a concurrent change, rechecking base-row comparisons must preserve
// the exact page. The joined row varies independently, including SQL NULL.
func TestGroupedWriteBooleanScopes(t *testing.T) {
	ctx := t.Context()
	db, _, base := fixture(t)
	other := base.As("other")
	joined := base.Join(arel.JoinOn[item](other))
	local := title.Like("%skies")
	remote := arel.Ref[item]("other", title).Eq("red skies")
	terms := []arel.Predicate[item]{
		local, remote, local.And(remote), remote.And(local), local.Or(remote), local.And(remote).Not(),
		group.Expr().EqExpr(arel.Ref[item]("other", group)),
		arel.Ref[item]("other", score).IsDistinctFromExpr(score),
	}
	for i, a := range terms {
		for j, b := range terms {
			for k, p := range []arel.Predicate[item]{a.And(b), a.Or(b), a.And(b).Not(), a.Or(b).Not()} {
				q := joined.Where(p).GroupBy(id).Order(id.Asc()).Limit(2)
				want, err := record.Pluck(ctx, pgdb.Wrap(db), id.SelectFrom(q))
				must(t, err)
				scope, err := sqlcore.GroupedWriteScope(q, []string{"id"}, nil)
				must(t, err)
				got, err := record.Pluck(ctx, pgdb.Wrap(db), id.SelectFrom(scope.Order(id.Asc())))
				if err != nil || !slices.Equal(want, got) {
					t.Fatalf("terms %d %d operation %d got %v want %v: %v", i, j, k, got, want, err)
				}
			}
		}
	}
}

func itemRelation(schema, name string) record.Relation[itemRow] {
	table := record.NewTable(record.Definition[itemRow]{Schema: schema, Name: name, Columns: []string{"id"}, Dest: func(*itemRow) []any { return []any{new(int32)} }})
	return record.RelationOf(table.Collection)
}
