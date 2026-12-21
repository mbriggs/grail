package ast_test

import (
	"math"
	"testing"

	"github.com/mbriggs/grail/internal/sqlcore/ast"
	"github.com/mbriggs/grail/internal/testdb"
)

// PostgreSQL decides which values share a row. Check both scalar and
// array keys without using the Go implementation to derive expectations.
func TestFloatKeys(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t)
	values := []float64{
		math.NaN(), math.Float64frombits(0xfff8000000000002),
		math.Inf(-1), math.Inf(1), 0, math.Copysign(0, -1),
		-1, 1, math.Nextafter(1, 2), math.SmallestNonzeroFloat32, math.MaxFloat32,
	}
	rows, err := db.Query(t.Context(), `
		WITH samples AS (SELECT * FROM unnest($1::float8[]) WITH ORDINALITY AS x(v,i))
		SELECT a.i-1, b.i-1, a.v = b.v, a.v::real = b.v::real
		FROM samples a CROSS JOIN samples b`, values)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var i, j int
		var double, single bool
		if err := rows.Scan(&i, &j, &double, &single); err != nil {
			t.Fatal(err)
		}
		a, b := values[i], values[j]
		x, y := float32(a), float32(b)
		for _, tc := range []struct {
			a, b  any
			equal bool
		}{
			{a, b, double}, {[]float64{a}, []float64{b}, double},
			{x, y, single}, {[]float32{x}, []float32{y}, single},
		} {
			if ast.KeyEqual(tc.a, tc.b) != tc.equal {
				t.Fatalf("%T %v vs %v: PostgreSQL equality %t", tc.a, tc.a, tc.b, tc.equal)
			}
			if tc.equal && ast.KeyHash([]any{tc.a}) != ast.KeyHash([]any{tc.b}) {
				t.Fatalf("%T %v and %v have different hashes", tc.a, tc.a, tc.b)
			}
		}
		count++
	}
	if rows.Err() != nil || count != len(values)*len(values) {
		t.Fatal(count, rows.Err())
	}
}
