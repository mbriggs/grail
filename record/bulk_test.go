package record_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

type book struct{}

func TestBulkValidation(t *testing.T) {
	ctx := t.Context()
	id, title, author, version := record.Column[book, int]("id"), record.Column[book, string]("title"), record.Column[book, int]("author"), record.Column[book, int]("lock_version")
	s := record.NewStore[book]("public", "books", []string{"id"}, []string{"id", "title", "author"}, nil).WithLockVersion()
	// A nil database ensures these paths never reach Query.
	if rows, err := s.InsertAll(ctx, nil, nil, record.InsertOptions[book]{}); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if rows, err := s.UpsertAll(ctx, nil, nil, record.UpsertOptions[book]{}); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	row := record.Row[book]{id.Set(1), title.Set("one")}
	input := []record.Row[book]{row}
	for i, bad := range []record.Row[book]{{id.Set(2)}, {id.Set(2), author.Set(1)}, {title.Set("two"), title.Set("three")}, {version.Set(4), id.Set(2)}} {
		if _, err := s.InsertAll(ctx, nil, []record.Row[book]{row, bad}, record.InsertOptions[book]{}); err == nil {
			t.Fatal(i)
		}
	}
	if _, err := s.InsertAll(ctx, nil, []record.Row[book]{{version.Set(2)}}, record.InsertOptions[book]{}); err == nil {
		t.Fatal("manual version")
	}
	for i, opts := range []record.UpsertOptions[book]{
		{UniqueBy: record.Targets[book]{}}, {UniqueBy: record.Targets[book]{nil}}, {UniqueBy: record.Targets[book]{title, title}},
		{UpdateOnly: record.Targets[book]{}}, {UpdateOnly: record.Targets[book]{author}}, {UpdateOnly: record.Targets[book]{id}},
		{UniqueBy: record.Targets[book]{title}, UpdateOnly: record.Targets[book]{title}},
		{IndexWhere: []record.Predicate[book]{title.IsNotNull()}},
		{UniqueBy: record.Targets[book]{title}, IndexWhere: []record.Predicate[book]{{}}},
	} {
		if _, err := s.UpsertAll(ctx, nil, input, opts); err == nil {
			t.Fatal(i)
		}
	}
	if _, err := s.InsertAll(ctx, nil, input, record.InsertOptions[book]{Strict: true, UniqueBy: record.Targets[book]{title}}); err == nil {
		t.Fatal("strict skip")
	}
	noKey := record.NewStore[book]("", "books", nil, []string{"id", "title"}, nil)
	if _, err := noKey.UpsertAll(ctx, nil, input, record.UpsertOptions[book]{}); err == nil {
		t.Fatal("missing key")
	}
}

func TestBulkDefaults(t *testing.T) {
	s := record.NewStore[book]("", "books", nil, nil, nil)
	calls := 0
	s = s.WithBulkScanner(func(_ context.Context, _ record.DB, m arel.Mutation[*book]) ([]book, error) {
		calls++
		sql, args, err := m.Build()
		if err != nil || len(args) != 0 || !strings.Contains(sql, "DEFAULT VALUES ON CONFLICT DO NOTHING") {
			t.Fatal(sql, args, err)
		}
		if _, _, err := m.BuildFor(arel.SQLite); err == nil {
			t.Fatal("invalid SQLite syntax")
		}
		return []book{{}}, nil
	})
	if _, err := s.InsertAll(t.Context(), nil, []record.Row[book]{{}}, record.InsertOptions[book]{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertAll(t.Context(), nil, []record.Row[book]{{}, {}}, record.InsertOptions[book]{}); err == nil || calls != 1 {
		t.Fatal(calls, err)
	}
}

func TestNamedConflictValidation(t *testing.T) {
	id, title := record.Column[book, int]("id"), record.Column[book, string]("title")
	indexes := []record.UniqueIndex{{Name: "books_unique", Constraint: "books unique", Columns: []string{"title"}}}
	store := record.NewStore[book]("public", "books", []string{"id"}, []string{"id", "title"}, nil).WithUniqueIndexes(indexes...)
	indexes[0].Columns[0] = "id"
	indexes[0].Name = "changed"
	rows := []record.Row[book]{{id.Set(1), title.Set("book")}}
	cols := record.Targets[book]{title}
	for _, opts := range []record.InsertOptions[book]{
		{Strict: true, UniqueIndex: "books_unique"},
		{UniqueIndex: "books_unique", UniqueBy: cols},
		{UniqueIndex: "books_unique", IndexWhere: []record.Predicate[book]{title.IsNotNull()}},
		{UniqueIndex: "books_unique) DO NOTHING --"},
	} {
		if _, err := store.InsertAll(t.Context(), nil, rows, opts); err == nil {
			t.Fatal(opts)
		}
	}
	for _, opts := range []record.UpsertOptions[book]{
		{UniqueIndex: "books_unique", UpdateOnly: cols},
		{UniqueIndex: "books_unique", UniqueBy: cols},
		{UniqueIndex: "changed"},
	} {
		if _, err := store.UpsertAll(t.Context(), nil, rows, opts); err == nil {
			t.Fatal(opts)
		}
	}
	store = store.WithBulkScanner(func(_ context.Context, _ record.DB, m arel.Mutation[*book]) ([]book, error) {
		sql, _, err := m.Build()
		if err != nil || !strings.Contains(sql, `ON CONFLICT ON CONSTRAINT "books unique" DO NOTHING`) {
			t.Fatal(sql, err)
		}
		return nil, nil
	})
	if _, err := store.UpsertAll(t.Context(), nil, rows, record.UpsertOptions[book]{UniqueIndex: "books_unique"}); err != nil {
		t.Fatal(err)
	}
}

func TestBuildBulk(t *testing.T) {
	s := record.NewStore[book]("", "books", []string{"id"}, []string{"id", "title"}, nil)
	if _, err := s.BuildInsert(nil, record.InsertOptions[book]{}); err == nil {
		t.Fatal("empty insert")
	}
	if _, err := s.BuildUpsert(nil, record.UpsertOptions[book]{}); err == nil {
		t.Fatal("empty upsert")
	}
	id, title := record.Column[book, int]("id"), record.Column[book, string]("title")
	input := []record.Row[book]{{id.Set(1), title.Set("old")}}
	m, err := s.BuildUpsert(input, record.UpsertOptions[book]{})
	if err != nil {
		t.Fatal(err)
	}
	input[0][1] = title.Set("new")
	for _, dialect := range []arel.Dialect{arel.PostgreSQL, arel.SQLite} {
		projected, _, err := m.Returning(id).BuildFor(dialect)
		if err != nil || !strings.Contains(projected, " RETURNING ") {
			t.Fatal(projected, err)
		}
		plain, args, err := m.BuildFor(dialect)
		if err != nil || strings.Contains(plain, " RETURNING ") || len(args) != 2 || args[1] != "old" {
			t.Fatal(plain, args, err)
		}
	}
}

func TestCreationScopeValidation(t *testing.T) {
	store := record.NewStore[book]("public", "books", []string{"id"}, []string{"id", "title"}, nil).WithLockVersion()
	title := record.Column[book, string]("title")
	id := record.Column[book, int]("id")
	version := record.Column[book, int]("lock_version")
	base := store.Table()
	for _, scope := range []arel.Select[*book]{base.CreateWith(version.Set(9)), base.Where(version.Eq(9)), base.CreateWith(record.Column[book, string]("missing").Set("bad")), arel.From[*book]("other", "books")} {
		if _, err := store.BuildInsert([]record.Row[book]{{title.Set("a")}}, record.InsertOptions[book]{CreateFrom: scope}); err == nil {
			t.Fatal("accepted invalid creation scope")
		}
	}
	opts := record.UpsertOptions[book]{CreateFrom: base.Where(title.Eq("scoped"))}
	for _, input := range [][]record.Row[book]{
		{{id.Set(1), title.Set("first"), title.Set("second")}},
		{{id.Set(1)}, {title.Set("missing id")}},
		{{id.Set(1)}, {id.Set(2), title.Set("first"), title.Set("second")}},
	} {
		if _, err := store.BuildUpsert(input, opts); err == nil {
			t.Fatal("invalid input hidden by scope", input)
		}
	}
	stmt, err := store.BuildUpsert([]record.Row[book]{{id.Set(1)}, {id.Set(2), title.Set("ignored")}}, opts)
	if err != nil {
		t.Fatal(err)
	}
	sql, args, err := stmt.Build()
	want := []any{1, "scoped", int64(0), 2, int64(0), int64(1)}
	if err != nil || !strings.Contains(sql, "DO UPDATE") || !strings.Contains(sql, "VALUES ($1, $2, $3), ($4, $2, $5)") || !slices.Equal(args, want) {
		t.Fatal(sql, args, err)
	}
}

func TestCustomConflictValidation(t *testing.T) {
	id := record.Column[book, int]("id")
	title := record.Column[book, string]("title")
	version := record.Column[book, int]("lock_version")
	s := record.NewStore[book]("", "books", []string{"id"}, []string{"id", "title", "created_at"}, nil).WithLockVersion()
	rows := []record.Row[book]{{id.Set(1), title.Set("a")}}
	for _, opts := range []record.UpsertOptions[book]{
		{UpdateSet: record.Row[book]{}},
		{UpdateSet: record.Row[book]{title.Set("x")}, UpdateOnly: record.Targets[book]{title}},
		{UpdateSet: record.Row[book]{title.Set("x"), title.Set("y")}},
		{UpdateSet: record.Row[book]{version.Set(1)}},
		{UpdateSet: record.Row[book]{id.Set(1)}, UniqueBy: record.Targets[book]{title}},
		{UpdateSet: record.Row[book]{title.Set("a")}, UniqueBy: record.Targets[book]{title}},
		{UpdateSet: record.Row[book]{record.Column[book, string]("created_at").Null()}},
		{UpdateSet: record.Row[book]{record.Column[book, string]("computed").Null()}},
		{UpdateSet: record.Row[book]{title.SetExpr(arel.Expr[*book, string]{})}},
		{UpdateSet: record.Row[book]{title.SetExpr(nil)}},
		{UpdateWhere: []record.Predicate[book]{}},
		{UpdateWhere: []record.Predicate[book]{{}}},
	} {
		if _, err := s.UpsertAll(t.Context(), nil, rows, opts); err == nil {
			t.Fatal(opts)
		}
	}
	if _, err := s.BuildUpsert([]record.Row[book]{{id.Set(1)}}, record.UpsertOptions[book]{UpdateWhere: []record.Predicate[book]{id.Eq(1)}}); err == nil {
		t.Fatal("accepted predicate without conflict update")
	}
	// The version assignment must not overwrite spare capacity in caller slices.
	fields := record.Row[book]{title.Set("custom"), id.Set(123)}
	predicates := []record.Predicate[book]{version.Eq(9)}
	stmt, err := s.BuildUpsert(rows, record.UpsertOptions[book]{UpdateSet: fields[:1], UpdateWhere: predicates})
	if err != nil || fields[1].Name() != "id" {
		t.Fatal(fields, err)
	}
	fields[0] = title.Set("other")
	predicates[0] = version.Eq(10)
	for _, d := range []arel.Dialect{arel.PostgreSQL, arel.SQLite} {
		sql, args, err := stmt.BuildFor(d)
		if err != nil || len(args) != 6 || args[3] != "custom" || args[5] != 9 || strings.Contains(sql, "custom") {
			t.Fatal(sql, args, err)
		}
	}
}

func TestUpsertComparisonPolicy(t *testing.T) {
	id := record.Column[book, int]("id")
	doc := record.Column[book, string]("doc")
	title := record.Column[book, string]("title")
	send := map[string]string{"doc": "xml_send"}
	store := record.NewStore[book]("", "books", []string{"id"}, []string{"id", "doc", "title"}, []string{"updated_at"}).WithPostgresBinaryEquality(send)
	delete(send, "doc")
	rows := []record.Row[book]{{id.Set(1), doc.Set("<a/>"), title.Set("Ink")}}
	for _, tc := range []struct {
		only  record.Targets[book]
		calls int
	}{
		{nil, 2},
		{record.Targets[book]{title}, 0},
	} {
		m, err := store.BuildUpsert(rows, record.UpsertOptions[book]{UpdateOnly: tc.only})
		if err != nil {
			t.Fatal(err)
		}
		sql, _, err := m.BuildFor(arel.PostgreSQL)
		if err != nil || strings.Count(sql, `"pg_catalog"."xml_send"(`) != tc.calls || !strings.Contains(sql, `"title" IS NOT DISTINCT FROM "excluded"."title"`) {
			t.Fatal(sql, err)
		}
		if _, _, err := m.BuildFor(arel.SQLite); err == nil {
			t.Fatal("accepted PostgreSQL timestamp logic on SQLite")
		}
	}
}
