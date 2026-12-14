package recordgen

import (
	"fmt"
	"strings"
	"testing"

	"grail/internal/testdb"
)

func TestNumericScales(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t)
	for _, scale := range []int{-3, -1, 0, 1, 2, 6, 22} {
		// Ask PostgreSQL to coerce the input, independently of the Go
		// rounding implementation. Include both signs around each tie.
		for _, input := range []string{"0", "0.005", "-0.005", "2.785", "-12.345", "0.0000005", "0.49", "-0.5", "145", "-145", "2500", "3.14159265358979323846"} {
			var want string
			stmt := fmt.Sprintf("SELECT ($1::text::numeric(30,%d))::text", scale)
			if err := db.QueryRow(t.Context(), stmt, input).Scan(&want); err != nil {
				t.Fatal(err)
			}
			got := roundDecimal(input, scale)
			if got != want && !(got == "-"+want && strings.Trim(want, ".0") == "") {
				t.Errorf("%s scale %d: got %s, PostgreSQL returned %s", input, scale, got, want)
			}
		}
	}
}

func TestNumericLiteral(t *testing.T) {
	for _, sql := range []string{"08", "CURRENT_TIMESTAMP", "NULL::numeric", "1 + 2", "'-1'::double precision", "'Infinity'::numeric", "'NaN'::numeric", "'1'::numeric + '2'::numeric"} {
		if got, ok := numericLiteral("numeric", sql); ok {
			t.Errorf("unexpected default from %q: %s", sql, got)
		}
	}
	if _, ok := numericLiteral("app.price", "1.234"); ok {
		t.Fatal("guessed domain scale")
	}
}
