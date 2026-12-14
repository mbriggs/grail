package recordgen

import (
	"strconv"
	"strings"
	"testing"

	"grail/schema"
)

func TestValueDefaults(t *testing.T) {
	for _, tc := range []struct {
		sql  string
		want bool
	}{
		{"", false}, {"NULL", false}, {"( ( NuLl ) )", false},
		{"NULL::date", false}, {"NULL::timestamp without time zone", false},
		{"NULL::timestamp(3) with time zone", false},
		{"'NULL'", true}, {"'NULL'::text", true}, {"NULL::date IS NULL", true},
		{"CURRENT_TIMESTAMP", true}, {"coalesce(NULL, now())", true}, {"NULL::custom", true},
	} {
		if got := hasValueDefault(schema.Column{TypeSchema: "pg_catalog", Default: tc.sql}); got != tc.want {
			t.Errorf("default %q: got %t, want %t", tc.sql, got, tc.want)
		}
	}
}

func TestEnumDefaults(t *testing.T) {
	c := schema.Column{Type: "Mood", TypeSchema: "app", SQLType: `app."Mood"`, EnumValues: []string{"ready::now", "can't", "NULL"}}
	for _, tc := range []struct{ sql, want string }{
		{`'ready::now'::app."Mood"`, `"ready::now"`},
		{`'can''t'::app."Mood"`, `"can't"`},
		{`'NULL'::app."Mood"`, `"NULL"`},
		{`NULL::app."Mood"`, ""},
		{`'missing'::app."Mood"`, ""},
		{`'NULL'::other."Mood"`, ""},
		{`'NULL'::text::app."Mood"`, ""},
		{`current_mood()::app."Mood"`, ""},
	} {
		c.Default = tc.sql
		got, ok := literalDefault(c, scalar(c))
		if ok != (tc.want != "") || ok && got != tc.want {
			t.Errorf("%s: got %q, %v, want %q", tc.sql, got, ok, tc.want)
		}
	}
}

func TestLiteralDefaults(t *testing.T) {
	for _, tc := range []struct{ column, value, want string }{
		{"int2", "'-5'::integer", "-5"}, {"int2", "32768", ""}, {"int4", "'0'::smallint", "0"},
		{"int8", "'-5000000000'::bigint", "-5000000000"}, {"int8", "abs(-9)", ""},
		{"int8", "'1'::integer + 2", ""}, {"int8", "1::numeric", ""}, {"int8", "nextval('items_id_seq')", ""},
		{"text", "'O''Connor'::text", `"O'Connor"`}, {"text", "''::text", `""`}, {"text", "'a' || 'b'::text", ""},
		{"varchar", "'word'::character varying", `"word"`}, {"text", "NULL::text", ""},
		{"bool", "false", "false"}, {"bool", "true", "true"}, {"bool", "now() is null", ""},
		{"timestamptz", "now()", ""}, {"numeric", "2.78", ""},
	} {
		c := schema.Column{TypeSchema: "pg_catalog", Type: tc.column, Default: tc.value}
		got, ok := literalDefault(c, scalar(c))
		if ok != (tc.want != "") || ok && got != tc.want {
			t.Errorf("%s default %s: got %q, %v, want %q", tc.column, tc.value, got, ok, tc.want)
		}
	}
}

// Exercise the catalog boundary with both valid quoted input and arbitrary
// expressions. Every accepted text literal must round trip exactly.
func FuzzQuotedDefault(f *testing.F) {
	for _, seed := range []string{"", "O'Connor", "'a' || 'b'", "a\nb", "''", "\\", "`"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
		if value, ok := quotedLiteral(input); ok && quote(value) != input {
			t.Fatal(input, value)
		}
		encoded, ok := literalDefault(schema.Column{Default: quote(input)}, "string")
		decoded, err := strconv.Unquote(encoded)
		if !ok || err != nil || decoded != input {
			t.Fatal(input, encoded, err)
		}
	})
}
