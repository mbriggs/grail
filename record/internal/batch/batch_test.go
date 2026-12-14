package batch

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"grail/arel"
)

type item struct {
	ID   int
	Body []byte
}

func TestCursorBoundsStayConstant(t *testing.T) {
	id := arel.Column[item, int]("id")
	s := Schema[item]{Keys: []Key{{Primary: true, Columns: []string{"id"}}}, Columns: map[string]func(*item) any{"id": func(i *item) any { return i.ID }}}
	q := arel.From[item]("public", "items").Where(id.Ne(-1)).Offset(5).Limit(7)
	opts := Options[item]{Size: 2, Order: []arel.Order[item]{id.Desc()}, Start: &item{ID: 20}, Finish: &item{ID: 1}}
	fetches := 0
	read := func(page arel.Select[item], _ []arel.Term[item]) ([]item, []any, error) {
		text, args, err := page.Build()
		if err != nil {
			t.Fatal(err)
		}
		limit := min(2, 7-fetches*2)
		want := []any{-1, 20, 1}
		if fetches == 0 {
			want = append(want, limit, 5)
		} else {
			want = append(want, 16-fetches*2, limit)
		}
		if !slices.Equal(args, want) || strings.Contains(text, "OFFSET") != (fetches == 0) || !strings.Contains(text, `"id" DESC`) || !strings.Contains(text, " <= ") || !strings.Contains(text, " >= ") {
			t.Fatal(text, args, want)
		}
		rows := make([]item, limit)
		for i := range rows {
			rows[i].ID = 15 - fetches*2 - i
		}
		fetches++
		return rows, nil, nil
	}
	total := 0
	err := Run(t.Context(), q, &s, opts, read, func(rows []item) error {
		total += len(rows)
		clear(rows)
		opts.Finish.ID = -99
		return nil
	})
	if err != nil || fetches != 4 || total != 7 {
		t.Fatal(fetches, total, err)
	}
}

func TestCursorErrorsAndBlobSnapshot(t *testing.T) {
	q := arel.From[item]("", "items")
	s := Schema[item]{Keys: []Key{{Primary: true, Columns: []string{"body"}}}, Columns: map[string]func(*item) any{"body": func(i *item) any { return i.Body }}}
	for _, opts := range []Options[item]{{Size: -1}, {Start: &item{}}, {Finish: &item{}}} {
		if Run(t.Context(), q, &s, opts, nil, func([]item) error { return nil }) == nil {
			t.Fatal("accepted invalid cursor")
		}
	}
	if Run(t.Context(), q, &s, Options[item]{}, nil, Each[item](t.Context(), nil)) == nil {
		t.Fatal("accepted nil visitor")
	}
	failure := errors.New("database error")
	fetches := 0
	read := func(page arel.Select[item], _ []arel.Term[item]) ([]item, []any, error) {
		fetches++
		if fetches == 1 {
			return []item{{Body: []byte("abc")}}, nil, nil
		}
		_, args, err := page.Build()
		if err != nil || string(args[0].([]byte)) != "abc" {
			t.Fatal(args, err)
		}
		return nil, nil, failure
	}
	err := Run(context.Background(), q, &s, Options[item]{Size: 1}, read, func(rows []item) error { clear(rows[0].Body); return nil })
	if err != failure || fetches != 2 {
		t.Fatal(fetches, err)
	}
}

func TestRelationQueryShape(t *testing.T) {
	id := arel.Column[item, int]("id")
	s := Schema[item]{Keys: []Key{{Primary: true, Columns: []string{"id"}}}, Columns: map[string]func(*item) any{"id": func(i *item) any { return i.ID }}}
	q := arel.From[item]("public", "items").Where(id.Expr().Gt(0)).Limit(3)
	for _, ranges := range []bool{false, true} {
		reads, visits := 0, 0
		read := func(page arel.Select[item], width int) ([][]any, error) {
			reads++
			sql, args, err := page.Build()
			if err != nil || width != 1 || !strings.HasPrefix(sql, `SELECT "items"."id" FROM`) {
				t.Fatal(sql, width, err)
			}
			if ranges {
				if !slices.Equal(args, []any{0, 1, 2}) || !strings.Contains(sql, "OFFSET") {
					t.Fatal(sql, args)
				}
				return [][]any{{9}}, nil
			}
			if !slices.Equal(args, []any{0, 3}) {
				t.Fatal(sql, args)
			}
			return [][]any{{1}, {3}, {9}}, nil
		}
		visit := func(page arel.Select[item]) error {
			visits++
			stmt, err := page.FilteredDelete()
			if err != nil {
				t.Fatal(err)
			}
			sql, args, err := stmt.Build()
			want := []any{0, 1, 3, 9}
			if ranges {
				want = []any{0, 9}
			}
			if err != nil || !slices.Equal(args, want) || strings.Contains(sql, " IN ") == ranges {
				t.Fatal(sql, args, err)
			}
			return nil
		}
		err := Relations(t.Context(), q, arel.PostgreSQL, &s, Options[item]{Size: 5, UseRanges: ranges}, read, visit)
		if err != nil || reads != 1 || visits != 1 {
			t.Fatal(err, reads, visits)
		}
	}
	for _, row := range [][]any{{nil}, {[]byte(nil)}, {sql.NullString{}}, {}, {1, 2}} {
		err := Relations(t.Context(), q, arel.PostgreSQL, &s, Options[item]{}, func(arel.Select[item], int) ([][]any, error) { return [][]any{row}, nil }, func(arel.Select[item]) error { t.Fatal("invalid cursor reached callback"); return nil })
		if err == nil {
			t.Fatal(row)
		}
	}
}

func TestRetainedBatchKeys(t *testing.T) {
	q := arel.From[item]("", "items")
	s := Schema[item]{Keys: []Key{{Primary: true, Columns: []string{"body"}}}, Columns: map[string]func(*item) any{"body": func(i *item) any { return i.Body }}}
	for _, ranges := range []bool{false, true} {
		key := []byte{7}
		read := func(arel.Select[item], int) ([][]any, error) { return [][]any{{key}}, nil }
		var retained arel.Select[item]
		err := Relations(t.Context(), q.Limit(1), arel.PostgreSQL, &s, Options[item]{Size: 1, UseRanges: ranges}, read, func(page arel.Select[item]) error {
			retained = page
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		key[0] = 9
		_, args, err := retained.Build()
		if err != nil || len(args) != 1 || !slices.Equal(args[0].([]byte), []byte{7}) {
			t.Fatal(ranges, args, err)
		}
	}
}

func TestExactPageBudget(t *testing.T) {
	// A two-column tuple fits in two slots. A second read needs three
	// comparisons plus LIMIT, even if the first page needs no bounds.
	for _, tc := range []struct{ slots, remaining, endpoints, want int }{
		{1, 1, 0, 0}, {2, 1, 0, 1}, {3, -1, 0, 0}, {4, -1, 0, 2},
		{7, 3, 2, 3}, {7, 4, 2, 0}, {10, -1, 2, 5},
	} {
		n, err := exactPageSize(int(^uint(0)>>1), 2, tc.slots, tc.remaining, tc.endpoints)
		if n != tc.want || (err != nil) != (tc.want == 0) {
			t.Errorf("%+v: got %d, %v", tc, n, err)
		}
	}
}
