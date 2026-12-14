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

func TestFloatDefaults(t *testing.T) {
	for _, tc := range []struct{ typ, sql, want string }{
		{"float32", "1.23456789", "1.2345679"},
		{"float32", "'NaN'::real", "float32(math.NaN())"},
		{"float64", "'-1.25'::numeric", "-1.25"},
		{"float64", "'1.0000000000000002'::double precision", "1.0000000000000002"},
		{"float64", "500", "500"},
		{"float64", "'1.23456789'::real", ""},
		{"float32", "'1'::double precision", ""},
		{"float64", "'2'::integer::double precision", ""},
		{"float64", "abs(-1.5)", ""},
		{"float32", "1e39", ""},
	} {
		got, ok := floatDefault(tc.typ, tc.sql, true)
		if ok != (tc.want != "") || got != tc.want {
			t.Errorf("%s %s: got %q, %t, want %q", tc.typ, tc.sql, got, ok, tc.want)
		}
	}
	for _, sql := range []string{"'NaN'", "'Infinity'", "0x1p3", "1e999", "2 + 3", "1::real"} {
		if got, ok := floatDefault("float64", sql, false); ok {
			t.Errorf("unexpected SQLite default %q: %s", sql, got)
		}
	}
}
