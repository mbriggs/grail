package record

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/sqlcore"
)

type item struct {
	Body []byte
	ID   int
}

func TestCursorBoundsStayConstant(t *testing.T) {
	id := arel.Column[*item, int]("id")
	s := BatchSchema[item]{Keys: []BatchKey{{Primary: true, Columns: []string{"id"}}}, Columns: map[string]func(*item) any{"id": func(i *item) any { return i.ID }}}
	q := arel.From[*item]("public", "items").Where(id.Ne(-1)).Offset(5).Limit(7)
	opts := BatchOptions[item]{Size: 2, Order: []arel.Order[*item]{id.Desc()}, Start: &item{ID: 20}, Finish: &item{ID: 1}}
	fetches := 0
	read := func(page arel.Select[*item], _ []arel.Term[*item]) ([]item, []any, error) {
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
	err := walkBatches(t.Context(), q, arel.PostgreSQL, &s, opts, read, func(rows []item) error {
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
	q := arel.From[*item]("", "items")
	s := BatchSchema[item]{Keys: []BatchKey{{Primary: true, Columns: []string{"body"}}}, Columns: map[string]func(*item) any{"body": func(i *item) any { return i.Body }}}
	for _, opts := range []BatchOptions[item]{{Size: -1}, {Start: &item{}}, {Finish: &item{}}} {
		if walkBatches(t.Context(), q, arel.PostgreSQL, &s, opts, nil, func([]item) error { return nil }) == nil {
			t.Fatal("accepted invalid cursor")
		}
	}
	if walkBatches(t.Context(), q, arel.PostgreSQL, &s, BatchOptions[item]{}, nil, each[item](t.Context(), nil)) == nil {
		t.Fatal("accepted nil visitor")
	}
	failure := errors.New("database error")
	fetches := 0
	read := func(page arel.Select[*item], _ []arel.Term[*item]) ([]item, []any, error) {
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
	err := walkBatches(context.Background(), q, arel.PostgreSQL, &s, BatchOptions[item]{Size: 1}, read, func(rows []item) error { clear(rows[0].Body); return nil })
	if !errtree.Exact(err, failure) || fetches != 2 {
		t.Fatal(fetches, err)
	}
}

func TestRelationQueryShape(t *testing.T) {
	id := arel.Column[*item, int]("id")
	s := BatchSchema[item]{Keys: []BatchKey{{Primary: true, Columns: []string{"id"}}}, Columns: map[string]func(*item) any{"id": func(i *item) any { return i.ID }}}
	q := arel.From[*item]("public", "items").Where(id.Expr().Gt(0)).Limit(3)
	for _, ranges := range []bool{false, true} {
		reads, visits := 0, 0
		read := func(page arel.Select[*item], width int) ([][]any, error) {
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
		visit := func(page arel.Select[*item]) error {
			visits++
			stmt, err := sqlcore.FilteredDelete(page)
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
		err := walkRelations(t.Context(), q, arel.PostgreSQL, &s, BatchOptions[item]{Size: 5, UseRanges: ranges}, read, visit)
		if err != nil || reads != 1 || visits != 1 {
			t.Fatal(err, reads, visits)
		}
	}
	for _, row := range [][]any{{nil}, {[]byte(nil)}, {sql.NullString{}}, {}, {1, 2}} {
		err := walkRelations(t.Context(), q, arel.PostgreSQL, &s, BatchOptions[item]{}, func(arel.Select[*item], int) ([][]any, error) { return [][]any{row}, nil }, func(arel.Select[*item]) error { t.Fatal("invalid cursor reached callback"); return nil })
		if err == nil {
			t.Fatal(row)
		}
	}
}

func TestRetainedBatchKeys(t *testing.T) {
	q := arel.From[*item]("", "items")
	s := BatchSchema[item]{Keys: []BatchKey{{Primary: true, Columns: []string{"body"}}}, Columns: map[string]func(*item) any{"body": func(i *item) any { return i.Body }}}
	for _, ranges := range []bool{false, true} {
		key := []byte{7}
		read := func(arel.Select[*item], int) ([][]any, error) { return [][]any{{key}}, nil }
		var retained arel.Select[*item]
		err := walkRelations(t.Context(), q.Limit(1), arel.PostgreSQL, &s, BatchOptions[item]{Size: 1, UseRanges: ranges}, read, func(page arel.Select[*item]) error {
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
	// A two-column tuple fits in two slots. A second read needs two
	// comparisons plus LIMIT, even if the first page needs no bounds.
	for _, tc := range []struct{ slots, remaining, endpoints, want int }{
		{1, 1, 0, 0}, {2, 1, 0, 1}, {2, -1, 0, 0}, {3, -1, 0, 1}, {4, -1, 0, 2},
		{7, 3, 2, 3}, {6, 4, 2, 0}, {7, 4, 2, 3}, {10, -1, 2, 5},
	} {
		n, err := exact.pageSize(int(^uint(0)>>1), 2, tc.slots, tc.remaining, tc.endpoints, false)
		if n != tc.want || (err != nil) != (tc.want == 0) {
			t.Errorf("%+v: got %d, %v", tc, n, err)
		}
	}
}

// Measure the statements generated by full pages and a truncated last page.
// The smallest safe budget must agree with the peak observed across reads,
// endpoint probes and visitor scopes, including the first continuation.
func TestBatchBudgetMatchesCompiler(t *testing.T) {
	for _, d := range []arel.Dialect{arel.SQLite, arel.PostgreSQL} {
		for _, kind := range []pageKind{loadedPage, exact, ranges} {
			for width := 1; width <= 2; width++ {
				for endpoints := 0; endpoints <= 2; endpoints++ {
					for _, offset := range []bool{false, true} {
						for size := 1; size <= 3; size++ {
							for total := 1; total <= 7; total++ {
								peak := compiledPeak(t, d, kind, width, endpoints, offset, size, total)
								for _, slots := range []int{peak - 1, peak} {
									n, err := kind.pageSize(size, width, slots, total, endpoints, offset)
									fits := err == nil && n >= min(size, total)
									if fits != (slots == peak) {
										t.Fatalf("dialect %d kind %d width %d endpoints %d offset %t size %d total %d: compiled peak %d, slots %d yielded %d, %v", d, kind, width, endpoints, offset, size, total, peak, slots, n, err)
									}
								}
							}
						}
					}
				}
			}
		}
	}
}

func compiledPeak(t *testing.T, d arel.Dialect, kind pageKind, width, endpoints int, offset bool, size, total int) int {
	t.Helper()
	s := BatchSchema[item]{Keys: []BatchKey{{Primary: true, Columns: []string{"id", "body"}[:width]}}, Columns: map[string]func(*item) any{
		"id": func(i *item) any { return i.ID }, "body": func(i *item) any { return i.Body },
	}}
	q := arel.From[*item]("", "items").Limit(total)
	if offset {
		q = q.Offset(2)
	}
	opts := BatchOptions[item]{Size: size, UseRanges: kind == ranges}
	if endpoints > 0 {
		opts.Start = &item{Body: []byte{1}}
	}
	if endpoints > 1 {
		opts.Finish = &item{ID: 99, Body: []byte{9}}
	}
	peak := 0
	measure := func(page arel.Select[*item]) int {
		sql, args, err := page.BuildFor(d)
		if err != nil {
			t.Fatal(err)
		}
		peak = max(peak, len(args))
		if !strings.Contains(sql, " LIMIT ") {
			return 0
		}
		if strings.Contains(sql, " OFFSET ") {
			args = args[:len(args)-1]
		}
		return args[len(args)-1].(int)
	}
	var err error
	if kind == loadedPage {
		err = walkBatches(t.Context(), q, d, &s, opts, func(page arel.Select[*item], _ []arel.Term[*item]) ([]item, []any, error) {
			rows := make([]item, measure(page))
			rows[len(rows)-1].Body = []byte{2}
			return rows, nil, nil
		}, func([]item) error { return nil })
	} else {
		err = walkRelations(t.Context(), q, d, &s, opts, func(page arel.Select[*item], _ int) ([][]any, error) {
			keys := make([][]any, measure(page))
			for i := range keys {
				keys[i] = []any{i, []byte{2}}[:width]
			}
			return keys, nil
		}, func(page arel.Select[*item]) error { measure(page); return nil })
	}
	if err != nil {
		t.Fatal(err)
	}
	return peak
}

func TestIdentityOnlyKeyCannotAuthorizePagination(t *testing.T) {
	s := BatchSchema[item]{Keys: []BatchKey{{Primary: true, IdentityOnly: true, Columns: []string{"id"}}}, Columns: map[string]func(*item) any{"id": func(i *item) any { return i.ID }}}
	if v, err := s.Identity(&item{ID: 42}); err != nil || len(v) != 1 || v[0] != 42 {
		t.Fatal(v, err)
	}
	if _, err := s.cursor(nil); err == nil {
		t.Fatal("used identity-only key for pagination")
	}
}
