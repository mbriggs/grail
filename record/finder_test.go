package record

import (
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
)

func TestPageTails(t *testing.T) {
	id := arel.Column[*int, int]("id")
	q := arel.From[*int]("", "items").Order(id.Asc()).Offset(1)
	for n := 0; n <= 40; n++ {
		input := make([]int, n)
		for i := range input {
			input[i] = i
		}
		scan := func(_ arel.Select[*int], emit func(int)) error {
			for _, v := range input {
				emit(v)
			}
			return nil
		}
		for k := 0; k <= n+2; k++ {
			got, err := readPage(q, request{Count: k, FromEnd: true}, arel.PostgreSQL, scan)
			if err != nil || !slices.Equal(got, input[max(0, n-k):]) {
				t.Fatal(n, k, got, err)
			}
			got, err = readPage(q, atIndex(-k-1), arel.PostgreSQL, scan)
			if err != nil || !slices.Equal(got, input[max(0, n-k-1):max(0, n-k)]) {
				t.Fatal(n, k, got, err)
			}
		}
	}
}

func TestFinderSQL(t *testing.T) {
	id := arel.Column[*int, int]("id")
	base := arel.From[*int]("", "items")
	q := base.Order(id.Desc().NullsFirst())
	_, err := readPage(q, atIndex(-3), arel.PostgreSQL, func(query arel.Select[*int], emit func(int)) error {
		sql, args, err := query.Build()
		if err != nil {
			return err
		}
		if !strings.HasSuffix(sql, " ASC NULLS LAST LIMIT $1 OFFSET $2") || len(args) != 2 || args[0] != 1 || args[1] != 2 {
			t.Fatal(sql, args)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if sql, _, err := q.Build(); err != nil || !strings.HasSuffix(sql, " DESC NULLS FIRST") {
		t.Fatal(sql, err)
	}
	fail := func(arel.Select[*int], func(int)) error { t.Fatal("unexpected query"); return nil }
	if _, err := readPage(q, request{Count: 0}, arel.PostgreSQL, fail); err != nil {
		t.Fatal(err)
	}
	if _, err := readPage(q.Offset(math.MaxInt), atIndex(1), arel.PostgreSQL, fail); err == nil {
		t.Fatal("overflow")
	}
	if _, err := readPage(q.Limit(-1), atIndex(-1), arel.PostgreSQL, fail); err == nil {
		t.Fatal("negative limit")
	}
	for _, req := range []request{atIndex(-1), atIndex(math.MinInt), {Count: -1}} {
		if _, err := readPage(base, req, arel.PostgreSQL, fail); err == nil {
			t.Fatal(req)
		}
	}
}

func TestTailKeepsOriginalScan(t *testing.T) {
	id := arel.Column[*int, int]("id")
	name := arel.TextColumn[*int]("name")
	base := arel.From[*int]("", "items").Offset(1)
	for _, q := range []arel.Select[*int]{
		base.Order(name.Asc()),
		base.Order(name.Lower().Asc(), id.Asc()),
		base.Order(id.Desc()).ForUpdate().SkipLocked(),
		base.Order(id.Asc()).None(),
		base.Order(id.Asc()).Limit(-1),
		arel.Function[*int]("", "items").Order(id.Asc()).Limit(2),
	} {
		got, _, err := sqlcore.TailSource(q, id.Asc()).Build()
		want, _, wantErr := q.Build()
		if (err != nil) != (wantErr != nil) {
			t.Fatal(err, wantErr)
		}
		if got != want {
			t.Fatalf("reordered unsafe page: %s; want %s", got, want)
		}
	}
}
