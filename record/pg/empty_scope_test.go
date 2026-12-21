package pg_test

import (
	"errors"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
	"github.com/mbriggs/grail/record"
)

// A nil database makes even a statement that would affect zero rows fail.
// Exercise grouping too. It moves the limit inside a key subquery.
func TestEmptyScopeCompilation(t *testing.T) {
	type row struct{ ID int64 }
	ctx := t.Context()
	keys := &record.BatchSchema[row]{
		Keys:    []record.BatchKey{{Primary: true, Columns: []string{"id"}}},
		Columns: map[string]func(*row) any{"id": func(r *row) any { return r.ID }},
	}
	id := arel.NumericColumn[*row, int64, int64, int64]("id")
	n := arel.NumericColumn[*row, int64, int64, int64]("visits")
	add := record.Add(n, 1)
	pg := pgRelation[row]("", "items").WithBatchSchema(keys)
	sq := sqliteRelation("", "items", []string{"id"}, func(r *row) []any { return []any{&r.ID} }).WithBatchSchema(keys)
	writes, stamps := []string{"visits", "updated_at"}, []string{"updated_at"}
	ps := pgStore[row]("", "items", []string{"id"}, writes, stamps).WithBatchSchema(keys)
	ss := sqliteStore[row]("", "items", []string{"id"}, writes, stamps).WithBatchSchema(keys)
	bad := errors.New("bad scope")
	for _, page := range []string{"none", "zero", "grouped-zero"} {
		t.Run(page, func(t *testing.T) {
			p, s := pg.Where(id.Gt(0)), sq.Where(id.Gt(0))
			switch page {
			case "none":
				p, s = p.None(), s.None()
			case "zero":
				p, s = p.Limit(0), s.Limit(0)
			case "grouped-zero":
				p, s = p.GroupBy(id).Limit(0), s.GroupBy(id).Limit(0)
			}
			for _, test := range []struct {
				pg, sq arel.Predicate[*row]
				name   string
			}{
				{name: "valid", pg: id.Gt(1), sq: id.Gt(1)},
				{name: "invalid", pg: sqlcore.InvalidPredicate[*row](bad), sq: sqlcore.InvalidPredicate[*row](bad)},
				{name: "dialect", pg: arel.TextColumn[*row]("title").Glob("*"), sq: arel.TextColumn[*row]("title").ILike("%")},
			} {
				t.Run(test.name, func(t *testing.T) {
					a, b := p.Where(test.pg), s.Where(test.sq)
					_, _, pgErr := a.SQL()
					_, _, sqErr := b.SQL()
					for engine, err := range map[string]error{"postgres": pgErr, "sqlite": sqErr} {
						if test.name == "invalid" && !errors.Is(err, bad) || (test.name == "valid") != (err == nil) {
							t.Fatalf("%s unexpected select error %v", engine, err)
						}
					}
					result := func(_ any, err error) error { return err }
					check := func(op string, got, want error) {
						t.Helper()
						if (got == nil) != (want == nil) || want != nil && got.Error() != want.Error() {
							t.Errorf("%s got %v, want %v", op, got, want)
						}
					}
					check("postgres All", result(a.All(ctx, nil)), pgErr)
					check("sqlite All", result(b.All(ctx, nil)), sqErr)
					check("postgres Count", result(a.Count(ctx, nil)), pgErr)
					check("sqlite Count", result(b.Count(ctx, nil)), sqErr)
					check("postgres Exists", result(a.Exists(ctx, nil)), pgErr)
					check("sqlite Exists", result(b.Exists(ctx, nil)), sqErr)
					check("postgres FirstN", result(a.FirstN(ctx, nil, 1)), pgErr)
					check("sqlite FirstN", result(b.FirstN(ctx, nil, 1)), sqErr)
					check("postgres LastN", result(a.LastN(ctx, nil, 1)), pgErr)
					check("sqlite LastN", result(b.LastN(ctx, nil, 1)), sqErr)
					check("postgres FindMany", result(a.FindMany(ctx, nil)), pgErr)
					check("sqlite FindMany", result(b.FindMany(ctx, nil)), sqErr)

					// Only grouped writes support pagination. The write-shape
					// check precedes compilation of the remaining expressions.
					if page == "zero" {
						pgErr = errors.New("bulk write requires a table with only WHERE filters")
						sqErr = pgErr
					}
					check("postgres UpdateAll", result(a.UpdateAll(ctx, nil, n.Set(1))), pgErr)
					check("sqlite UpdateAll", result(b.UpdateAll(ctx, nil, n.Set(1))), sqErr)
					check("postgres DeleteAll", result(a.DeleteAll(ctx, nil)), pgErr)
					check("sqlite DeleteAll", result(b.DeleteAll(ctx, nil)), sqErr)
					check("postgres TouchWhere", result(ps.TouchWhere(ctx, nil, a)), pgErr)
					check("sqlite TouchWhere", result(ss.TouchWhere(ctx, nil, b)), sqErr)
					check("postgres UpdateCountersWhere", result(ps.UpdateCountersWhere(ctx, nil, a, add)), pgErr)
					check("sqlite UpdateCountersWhere", result(ss.UpdateCountersWhere(ctx, nil, b, add)), sqErr)
				})
			}
		})
	}
}
