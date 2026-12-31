package ast

import (
	"database/sql"
	"math"
	"testing"
	"time"
)

// A wrong literal either misses the index or changes the statement.
func TestLiterals(t *testing.T) {
	type label string
	n := int32(-4)
	at := time.Date(2026, 1, 2, 3, 4, 5, 600, time.FixedZone("", 3600))
	for _, tc := range []struct {
		value            any
		postgres, sqlite string // Empty if refused.
	}{
		{nil, "NULL", "NULL"},
		{(*int32)(nil), "NULL", "NULL"},
		{&n, "(-4)", "(-4)"},
		{uint8(7), "7", "7"},
		{uint64(math.MaxUint64), "18446744073709551615", ""},
		{1.5, "1.5", "1.5"},
		{float32(0.1), "0.1", "0.10000000149011612"},
		{math.Inf(1), "", ""},
		{math.NaN(), "", ""},
		{true, "TRUE", "1"},
		{false, "FALSE", "0"},
		{label("it's"), "'it''s'", "'it''s'"},
		{`a\'; --`, `E'a\\''; --'`, `'a\''; --'`},
		{"a\x00b", "", ""},
		{sql.NullInt64{Int64: 3, Valid: true}, "3", "3"},
		{sql.NullString{}, "NULL", "NULL"},
		{at, "'2026-01-02 02:04:05.0000006Z'", "'2026-01-02 02:04:05.000000600'"},
		{sql.NullTime{Time: at, Valid: true}, "'2026-01-02 02:04:05.0000006Z'", "'2026-01-02 02:04:05.000000600'"},
		{time.Date(2026, 1, 2, 0, 30, 0, 0, time.FixedZone("", 7200)), "", "'2026-01-01 22:30:00'"},
		{[]byte("x"), "", ""},
	} {
		for dialect, want := range map[Dialect]string{PostgreSQL: tc.postgres, SQLite: tc.sqlite} {
			got, err := literalText(tc.value, dialect)
			if got != want || (err != nil) != (want == "") {
				t.Errorf("%T %v on %d: got %s, %v, want %s", tc.value, tc.value, dialect, got, err, want)
			}
		}
	}
}

func TestDateLiteralKeepsItsDay(t *testing.T) {
	c := Compiler{dialect: PostgreSQL, inline: true}
	DateLiteral(time.Date(2026, 1, 2, 0, 30, 0, 0, time.FixedZone("", 7200)))(&c, "")
	if got := c.sql.String(); got != "'2026-01-02'" || c.err != nil {
		t.Errorf("got %s, %v", got, c.err)
	}
}
