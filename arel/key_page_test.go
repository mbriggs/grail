package arel_test

import (
	"math"
	"slices"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
)

// Compare with the ordered and unordered limit/offset cases in
// Active Record's finder_test.rb, including an offset past the final key.
func TestKeyPage(t *testing.T) {
	q := arel.From[post]("", "posts")
	order := arel.Column[post, int64]("id").Asc()
	for _, n := range []int{0, 1, 11} {
		for _, skip := range []int{0, 2, 7, 9, 11, 15, math.MaxInt} {
			for _, limit := range []int{0, 1, 3, 4, 5, 11, math.MaxInt} {
				page := q.Limit(limit).Offset(skip)
				expected := min(limit, max(n-skip, 0))
				for _, src := range []arel.Select[post]{page, page.Order(order)} {
					result, start, count, err := sqlcore.KeyPage(src, n)
					if err != nil || count != expected {
						t.Fatal(n, skip, limit, count, err)
					}
					_, args, err := result.Build()
					if err != nil {
						t.Fatal(err)
					}
					if sqlcore.HasOrder(src) {
						if start != 0 || !slices.Equal(args, []any{limit, skip}) {
							t.Fatal(start, args)
						}
					} else if start != min(skip, n) || len(args) != 0 {
						t.Fatal(start, args)
					}
					_, original, _ := src.Build()
					if !slices.Equal(original, []any{limit, skip}) {
						t.Fatal("changed original page", original)
					}
				}
			}
		}
	}
	for _, bad := range []arel.Select[post]{q.Limit(-1), q.Offset(-1)} {
		if _, _, _, err := sqlcore.KeyPage(bad, 1); err == nil {
			t.Fatal("negative bound accepted")
		}
	}
}
