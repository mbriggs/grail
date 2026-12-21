package pg_test

import (
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

func TestViewWrites(t *testing.T) {
	type item struct{ ID int64 }
	id := arel.Column[*item, int64]("id")
	view := pgView[item]("public", "visible")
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

func TestQueryBranches(t *testing.T) {
	type post struct{}
	title := arel.Column[*post, string]("post\"title")
	visible := arel.Column[*post, bool]("visible")
	base := record.Function(record.NewTable(testDefinition[post]("blog", "published")), "blog", "published", arel.Arg("pg_catalog", "int8", int64(3))).
		Where(visible.Eq(true), title.IsNotNull(), visible.IsNotNull())
	input := "O'Brien"
	first := base.Where(title.Eq(input)).Order(title.Desc()).Limit(4).Offset(2)
	_ = base.Where(title.Eq("different"))
	sql, args, err := first.SQL()
	if err != nil {
		t.Fatal(err)
	}
	const want = `SELECT "published"."id" FROM "blog"."published"($1::"pg_catalog"."int8") WHERE "published"."visible" = $2 AND "published"."post""title" IS NOT NULL AND "published"."visible" IS NOT NULL AND "published"."post""title" = $3 ORDER BY "published"."post""title" DESC LIMIT $4 OFFSET $5`
	if sql != want || !reflect.DeepEqual(args, []any{int64(3), true, input, 4, 2}) {
		t.Fatalf("query %s %#v", sql, args)
	}
	args[0] = false
	_, original, err := base.SQL()
	if err != nil {
		t.Fatal(err)
	}
	if text, args, err := first.Where(arel.Predicate[*post]{}).SQL(); err == nil || text != "" || args != nil {
		t.Fatal(text, args, err)
	}
	if !reflect.DeepEqual(original, []any{int64(3), true}) {
		t.Fatalf("modified original query: %v", original)
	}
}

func TestStoreRequiresCompleteKey(t *testing.T) {
	type member struct{}
	store := pgStore[member]("public", "members", []string{"team", "id"}, []string{"name"}, nil)
	name := arel.Column[*member, string]("name")
	if _, err := store.Update(t.Context(), nil, []any{3}, name.Set("Ada")); err == nil {
		t.Fatal("accepted a partial key for update")
	}
	if _, err := store.Destroy(t.Context(), nil, 3); err == nil {
		t.Fatal("accepted a partial key for delete")
	}
}

func TestCardinalityWithoutDatabase(t *testing.T) {
	ctx := t.Context()
	page := pgRelation[struct{}]("", "items").Limit(0)
	if row, err := page.Last(ctx, nil); !errors.Is(err, sql.ErrNoRows) || row != nil {
		t.Fatal(row, err)
	}
	if sql, _, err := page.ForNoKeyUpdate().SQL(); err != nil || !strings.HasSuffix(sql, " FOR NO KEY UPDATE") {
		t.Fatal(sql, err)
	}
	text, _, err := page.ForKeyShare().SQL()
	if err != nil || !strings.HasSuffix(text, " FOR KEY SHARE") {
		t.Fatal(text, err)
	}
	if found, err := page.Exists(ctx, nil); err != nil || found {
		t.Fatal(found, err)
	}
	if one, err := page.One(ctx, nil); err != nil || one {
		t.Fatal(one, err)
	}
	if many, err := page.Many(ctx, nil); err != nil || many {
		t.Fatal(many, err)
	}
	// A zero limit can skip execution, but must still report compiler errors.
	bad := page.Where(arel.TextColumn[*struct{}]("name").Glob("A*"))
	if found, err := bad.Exists(ctx, nil); err == nil || found {
		t.Fatal(found, err)
	}
	if one, err := bad.One(ctx, nil); err == nil || one {
		t.Fatal(one, err)
	}
	if many, err := bad.Many(ctx, nil); err == nil || many {
		t.Fatal(many, err)
	}
}

func TestMembershipRequiresCompleteKey(t *testing.T) {
	type item struct{ ID int }
	q := pgRelation[item]("", "items")
	partial := &record.BatchSchema[item]{
		Keys:    []record.BatchKey{{Primary: true, Columns: []string{"id", "tenant"}}},
		Columns: map[string]func(*item) any{"id": func(v *item) any { return v.ID }},
	}
	for _, scope := range []record.Relation[item]{q, q.WithBatchSchema(partial), q.WithBatchSchema(partial).Limit(0), q.WithBatchSchema(partial).Offset(-1)} {
		if ok, err := scope.Contains(t.Context(), nil, item{ID: 1}); err == nil || ok {
			t.Fatal(ok, err)
		}
	}
}
