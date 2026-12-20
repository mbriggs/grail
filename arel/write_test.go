package arel_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

func TestWriteCTE(t *testing.T) {
	ctx := t.Context()
	db, ns, items := fixture(t)
	add := arel.Insert[item](ns, "items").Values(id.Set(4), score.Set(5)).OnConflict(id).Returning(id)
	inserted := arel.From[item]("", "inserted").With(arel.Write("inserted", add))
	ids(t, db, inserted, 4)
	ids(t, db, inserted) // A conflict returns no row.

	// Read the old value from the table and the new one from RETURNING.
	update := arel.Update[item](ns, "items").Where(id.Eq(4)).Set(score.Set(8)).Returning(score)
	changed := arel.From[item]("", "changed")
	query := items.With(arel.Write("changed", update)).Where(id.Eq(4)).
		Project(score, arel.Scalar[item](score.SelectFrom(changed)))
	stmt, args, err := query.Build()
	must(t, err)
	var old, next int
	must(t, db.QueryRow(ctx, stmt, args...).Scan(&old, &next))
	if old != 5 || next != 8 {
		t.Fatal(old, next)
	}

	// DELETE and archive its output in one statement. A duplicate key in
	// the archive must roll back the DELETE too.
	remove := arel.Delete[item](ns, "items").Where(id.Eq(4)).Returning(id)
	archive := arel.Insert[item](ns, "archive").With(arel.Write("removed", remove)).
		FromSelect(arel.From[item]("", "removed").Project(id), id)
	_, err = db.Exec(ctx, "CREATE TABLE arel_test.archive(id integer PRIMARY KEY); INSERT INTO arel_test.archive VALUES (4)")
	must(t, err)
	var conflict *pgconn.PgError
	if _, execErr := record.Exec(ctx, db, archive); !errors.As(execErr, &conflict) || conflict.Code != "23505" {
		t.Fatal("expected duplicate key", execErr)
	}
	ids(t, db, items, 1, 2, 3, 4)
	_, err = db.Exec(ctx, "DELETE FROM arel_test.archive")
	must(t, err)
	_, err = record.Exec(ctx, db, archive)
	must(t, err)
	ids(t, db, arel.From[item](ns, "archive"), 4)
	ids(t, db, items, 1, 2, 3)

	// Known-empty selections must still execute the write, even without RETURNING.
	for i, q := range []arel.Select[item]{items.None(), items.Limit(0)} {
		key := int32(i + 1)
		del := arel.Delete[item](ns, "items").Where(id.Eq(key))
		ids(t, db, q.With(arel.Write("discard", del)))
		ids(t, db, items.Where(id.Eq(key)))
	}
	ids(t, db, items, 3)
}

func TestWriteCTEBounds(t *testing.T) {
	q := arel.From[item]("", "items")
	shared := arel.Bind[item](int32(2))
	edit := arel.Update[item]("", "items").Set(score.SetExpr(shared)).Where(id.Eq(3)).Returning(id)
	write := arel.Write("edited", edit)
	stmt := q.With(arel.Named("first", q.Where(id.Eq(1))), write).
		Where(score.Expr().EqExpr(shared), id.Eq(4))
	sql, args, err := stmt.Build()
	if err != nil || !reflect.DeepEqual(args, []any{int32(1), int32(2), int32(3), int32(4)}) || strings.Count(sql, "$2") != 2 {
		t.Fatal(sql, args, err)
	}
	if sql, args, err := stmt.BuildFor(arel.SQLite); err == nil || sql != "" || args != nil {
		t.Fatal(sql, args, err)
	}
	for name, bad := range map[string]arel.Statement{
		"unfiltered": q.With(arel.Write("bad", arel.Delete[item]("", "items"))),
		"nested":     arel.Derived(stmt, "nested"),
		"source":     edit.From(write),
		"hint":       q.With(write.Materialized()),
		"empty":      q.With(arel.Write("bad", arel.Mutation[item]{})),
	} {
		if sql, args, err := bad.Build(); err == nil || sql != "" || args != nil {
			t.Fatal(name, sql, args, err)
		}
	}
}
