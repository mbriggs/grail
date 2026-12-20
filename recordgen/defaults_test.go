package recordgen

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/schema"
)

func TestValueDefaults(t *testing.T) {
	for _, typ := range []string{"text", "integer", "character varying(3)", "numeric(10,2)"} {
		c := schema.Column{TypeSchema: "pg_catalog", SQLType: typ, Default: "NULL::" + typ}
		if hasValueDefault(c) {
			t.Errorf("%s must not suppress required zero", c.Default)
		}
		c.Default += " IS NULL"
		if !hasValueDefault(c) {
			t.Errorf("lost expression %s", c.Default)
		}
	}
	for _, pair := range [][2]string{
		{"character varying(100)", "character varying"}, {"character varying(5)", "character varying(3)"},
		{"character(4)", "bpchar"}, {"bit(8)", `"bit"`}, {"numeric(10,2)", "numeric"},
		{"interval(3)", "interval(2)"}, {"interval day to second(2)", "interval"},
		{"numeric(10,2)[]", "numeric[]"}, {"bigint", "integer"},
	} {
		c := schema.Column{TypeSchema: "pg_catalog", SQLType: pair[0], Default: "NULL::" + pair[1]}
		if hasValueDefault(c) {
			t.Errorf("%s on %s must not suppress required zero", c.Default, c.SQLType)
		}
	}
	for _, tc := range []struct {
		sql  string
		want bool
	}{
		{"", false}, {"NULL", false}, {"( ( NuLl ) )", false},
		{"NULL::time(0) without time zone", false}, {"NULL::date", false}, {"NULL::timestamp without time zone", false},
		{"NULL::timestamp(3) with time zone", false},
		{"'NULL'", true}, {"'NULL'::text", true}, {"NULL::date IS NULL", true},
		{"CURRENT_TIMESTAMP", true}, {"coalesce(NULL, now())", true}, {"NULL::custom", true},
	} {
		if got := hasValueDefault(schema.Column{TypeSchema: "pg_catalog", Default: tc.sql}); got != tc.want {
			t.Errorf("default %q: got %t, want %t", tc.sql, got, tc.want)
		}
	}
}

func TestCustomNullDefaults(t *testing.T) {
	for _, c := range []schema.Column{
		{TypeSchema: "app", SQLType: `app."Mood"`, Default: `NULL::app."Mood"`},
		{TypeSchema: "ext", SQLType: "app.label", DomainBase: "ext.citext", Default: "NULL::ext.citext"},
		{TypeSchema: "ext", TypeExtension: "citext", SQLType: "ext.citext", Default: "NULL::text"},
	} {
		if hasValueDefault(c) {
			t.Errorf("unexpected value for %s", c.Default)
		}
		c.Default += " IS NULL"
		if !hasValueDefault(c) {
			t.Errorf("lost expression %s", c.Default)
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

func TestSQLiteBooleanDefaults(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	for _, literal := range []string{
		"0", "1", "TRUE", "false", "'1'", "'F'", "'t'", "'True'", "'FALSE'", "'TrUe'",
		"1e0", "' 0.0 '", "'01'", "2", "0.5", "'off'", "'yes'", "X'31'", "X'00'", "NULL",
	} {
		col := schema.Column{Type: "BOOLEAN", Default: literal}
		got, ok := literalDefault(col, sqliteType(col))
		ctx := t.Context()
		if _, err := db.ExecContext(ctx, "CREATE TABLE flags(v BOOLEAN DEFAULT "+literal+"); INSERT INTO flags DEFAULT VALUES"); err != nil {
			t.Fatal(err)
		}
		var want bool
		err := db.QueryRowContext(ctx, "SELECT v FROM flags").Scan(&want)
		if ok != (err == nil) || ok && got != strconv.FormatBool(want) {
			t.Errorf("%s generated %q, %t, SQLite scanned %t, %v", literal, got, ok, want, err)
		}
		if _, err := db.ExecContext(ctx, "DROP TABLE flags"); err != nil {
			t.Fatal(err)
		}
	}
}

// Probe each bit and its complement against SQLite's own expression
// evaluator, including the one bit pattern that cannot be negated.
func TestSQLiteHexMasks(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	for bit := range 64 {
		mask := uint64(1) << bit
		for _, bits := range []uint64{mask, ^mask} {
			for _, sign := range []string{"", "-"} {
				literal := fmt.Sprintf("%s0x%08x_%08x", sign, bits>>32, bits&0xffff_ffff)
				var want int64
				err := db.QueryRowContext(t.Context(), "SELECT "+literal).Scan(&want)
				got := sqliteLiteral(literal, true)
				if sign == "-" && bits == 1<<63 {
					if err == nil || got != nil {
						t.Fatalf("%s got %v, SQLite error %v", literal, got, err)
					}
				} else if err != nil || got != want {
					t.Fatalf("%s got %v, SQLite %d, %v", literal, got, want, err)
				}
			}
		}
	}
}

func TestSQLiteNumericDefaults(t *testing.T) {
	for _, tc := range []struct{ sql, integer, real string }{
		{"0xFF_FF", "65535", "65535"}, {"- 0Xffffffffffffffff", "1", "1"},
		{"+0x8000000000000000", "-9223372036854775808", "-9223372036854775808"},
		{"0x7fffffffffffffff", "9223372036854775807", "9223372036854775807"},
		{"-0x8000000000000000", "", ""}, {"0x10000000000000000", "", ""},
		{"0x", "", ""}, {"0x_1", "", ""}, {"0x1 + 2", "", ""}, {"- -3", "", ""},
		{"9_007_199_254_740_993", "9007199254740993", "9007199254740993"},
		{"0_07", "7", "7"}, {"- 1_2.5e+0_1", "-125", "-125"},
		{"1__2", "", ""}, {"1_.2", "", ""}, {"1_e2", "", ""}, {"1_", "", ""},
		{"3e2", "300", "300"}, {"' 7.5e1 '", "75", "75"}, {`"2.75"`, "", "2.75"},
		{"TRUE", "1", "1"}, {"FALSE", "0", "0"}, {"'true'", "", ""},
		{"'9007199254740993'", "9007199254740993", "9007199254740993"},
		{"9223372036854775808", "", "9.223372036854776e+18"},
		{"'NaN'", "", ""}, {"'Infinity'", "", ""}, {"0x1p3", "", ""},
		{"1e999", "", ""}, {"2 + 3", "", ""}, {"1::real", "", ""}, {"X'31'", "", ""},
	} {
		for _, c := range []struct{ typ, want string }{{"INTEGER", tc.integer}, {"REAL", tc.real}} {
			col := schema.Column{Type: c.typ, Default: tc.sql}
			got, ok := literalDefault(col, sqliteType(col))
			if ok != (c.want != "") || got != c.want {
				t.Errorf("%s default %s got %q, %t, want %q", c.typ, tc.sql, got, ok, c.want)
			}
		}
	}
}

func TestSQLiteDynamicDefaults(t *testing.T) {
	for _, tc := range []struct{ sql, untyped, numeric string }{
		{"'007'", `"007"`, "int64(7)"},
		{"'true'", `"true"`, `"true"`},
		{"'0x10'", `"0x10"`, `"0x10"`},
		{"'1_000'", `"1_000"`, `"1_000"`},
		{"0x10", "int64(16)", "int64(16)"},
		{"' 1e2 '", `" 1e2 "`, "int64(100)"},
		{"2.0", "float64(2)", "int64(2)"},
		{"'9007199254740993'", `"9007199254740993"`, "int64(9007199254740993)"},
		{"9223372036854775808", "float64(9.223372036854776e+18)", "float64(9.223372036854776e+18)"},
		{"abs(-4)", "", ""}, {"1e9999", "", ""}, {"NULL", "", ""},
		{"'a' || 'b'", "", ""}, {"X'0G'", "", ""},
	} {
		for _, c := range []struct{ typ, want string }{{"", tc.untyped}, {"NUMERIC", tc.numeric}} {
			got, ok := literalDefault(schema.Column{Type: c.typ, Default: tc.sql}, "any")
			if ok != (c.want != "") || got != c.want {
				t.Errorf("%s default %s got %q, %t, want %q", c.typ, tc.sql, got, ok, c.want)
			}
		}
	}
}

func TestSQLiteTextDefaults(t *testing.T) {
	for _, tc := range []struct{ sql, want string }{
		{"'007'", "007"}, {`"007"`, "007"}, {`"say ""yes"""`, `say "yes"`},
		{"007", "7"}, {"+0002", "2"}, {"((-0005))", "-5"}, {"-0", "0"},
		{"-9223372036854775808", "-9223372036854775808"},
		{"TRUE", "1"}, {"false", "0"}, {"'false'", "false"},
	} {
		value, ok := literalDefault(schema.Column{Type: "TEXT", Default: tc.sql}, "string")
		if !ok || value != strconv.Quote(tc.want) {
			t.Errorf("%s got %s, %v, want %q", tc.sql, value, ok, tc.want)
		}
	}
	for _, sql := range []string{`"one" || "two"`, "('one') || ('two')", "((1) + (2))", "CURRENT_TIMESTAMP", "TRUE OR FALSE", "abs(7)", "1.25", "9223372036854775808"} {
		if _, ok := literalDefault(schema.Column{Type: "TEXT", Default: sql}, "string"); ok {
			t.Errorf("accepted %s", sql)
		}
	}
}

func TestLiteralDefaults(t *testing.T) {
	for _, tc := range []struct{ column, value, want string }{
		{"int2", "'-5'::integer", "-5"}, {"int2", "32768", ""}, {"int4", "'0'::smallint", "0"},
		{"int8", "'-5000000000'::bigint", "-5000000000"}, {"int8", "abs(-9)", ""},
		{"int8", "'1'::integer + 2", ""}, {"int8", "1::numeric", "1"}, {"int8", "nextval('items_id_seq')", ""},
		{"int2", "'-0.5'::numeric", "-1"}, {"int4", "2.5", "3"}, {"int4", "'3000'::numeric", "3000"},
		{"int2", "32767.49", "32767"}, {"int2", "32767.5", ""}, {"int2", "'-32768.5'::numeric", ""},
		{"int8", "9223372036854775806.5", "9223372036854775807"}, {"int8", "9223372036854775807.5", ""},
		{"int4", "1.45::numeric(5,1)", ""}, {"int4", "'2.5'::double precision", ""}, {"int4", "2.5 + 3", ""},
		{"text", "'O''Connor'::text", `"O'Connor"`}, {"text", "''::text", `""`}, {"text", "'a' || 'b'::text", ""},
		{"varchar", "'word'::character varying", `"word"`}, {"text", "NULL::text", ""},
		{"bpchar", "'word'::bpchar", `"word"`}, {"bpchar", "upper('a')::bpchar", ""},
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
		double := `"` + strings.ReplaceAll(input, `"`, `""`) + `"`
		if value := sqliteLiteral(double, false); value != input {
			t.Fatal(double, value)
		}
		encoded, ok := literalDefault(schema.Column{Default: quote(input)}, "string")
		decoded, err := strconv.Unquote(encoded)
		if !ok || err != nil || decoded != input {
			t.Fatal(input, encoded, err)
		}
	})
}

func TestCalendarDefaults(t *testing.T) {
	for _, tc := range []struct{ decl, sql, want string }{
		{"date", "'2024-02-29'::date", "time.Date(2024,2,29,0,0,0,0,time.UTC)"},
		{"date", "'2023-02-29'::date", ""},
		{"timestamp without time zone", "'2000-02-29'::date", ""},
		{"timestamp with time zone", "'2001-01-01 01:00:00+02'::timestamp with time zone", "time.Date(2000,12,31,23,0,0,0,time.UTC)"},
		{"timestamp with time zone", "'2001-01-01 01:00:00'::timestamp without time zone", ""},
		{"timestamp with time zone", "now()", ""},
		{"timestamp with time zone", "'infinity'::timestamp with time zone", ""},
		{"timestamp(0) without time zone", "'2024-02-29 23:59:59.5'::timestamp without time zone", "time.Date(2024,3,1,0,0,0,0,time.UTC)"},
		{"DATE", "'2024-01-01 01:00:00+02:00'", ""},
		{"TIMESTAMP(3)", "'2024-02-29T01:02:03.123456789Z'", "time.Date(2024,2,29,1,2,3,123456789,time.UTC)"},
		{"DATETIME", "'2024-02-29 09:30'", "time.Date(2024,2,29,9,30,0,0,time.UTC)"},
		{"TIMESTAMP(6)", "'2024-02-29T17:45'", "time.Date(2024,2,29,17,45,0,0,time.UTC)"},
		{"DATETIME", `"2024-02-29 19:30:00+05:45"`, "time.Date(2024,2,29,13,45,0,0,time.UTC)"},
		{"DATETIME", `"2024-02-29" || " 09:30"`, ""},
		{"DATETIME", "'2024-02-29 09:60'", ""},
		{"DATETIME", "CURRENT_TIMESTAMP", ""},
	} {
		c := schema.Column{SQLType: tc.decl, Type: tc.decl, Default: tc.sql}
		if tc.decl == strings.ToLower(tc.decl) {
			c.TypeSchema = "pg_catalog"
		}
		got, ok := literalDefault(c, "time.Time")
		if ok != (tc.want != "") || got != tc.want {
			t.Errorf("%s default %s: got %q, %t, want %q", tc.decl, tc.sql, got, ok, tc.want)
		}
	}
}

func TestArrayDefaults(t *testing.T) {
	for _, tc := range []struct{ column, decl, sql, want string }{
		{"int4", "integer[]", "'{4,4,2}'::integer[]", "[]int32{4,4,2}"},
		{"int4", "integer[]", "ARRAY[4, 4, 2]", "[]int32{4,4,2}"},
		{"json", "json[]", "ARRAY['null'::json]", `[]jsontext.Value{jsontext.Value("null")}`},
		{"int4", "integer[]", "ARRAY[4, NULL::integer, 2]", ""},
		{"int4", "integer[]", "ARRAY[1, 2 + 3]", ""},
		{"int4", "integer[]", "ARRAY[1, 2] || ARRAY[3]", ""},
		{"int4", "integer[]", "ARRAY[ARRAY[1], ARRAY[2]]", ""},
		{"int4", "integer[]", "ARRAY[1,]", ""},
		{"text", "text[]", "ARRAY['a'::text, 'unterminated]", ""},
		{"text", "text[]", "ARRAY['a'::text, current_user]", ""},
		{"varchar", "character varying(2)[]", "ARRAY['ßé   '::text,'X '::text]", `[]string{"ßé","X "}`},
		{"varchar", "character varying(2)[]", "ARRAY['XYZ'::text]", ""},
		{"bpchar", "character(2)[]", "'{a,雪}'::bpchar[]", `[]string{"a ","雪 "}`},
		{"bpchar", "character(2)[]", "ARRAY['雪é  '::text,''::text]", `[]string{"雪é","  "}`},
		{"bpchar", "character(2)[]", "ARRAY['雪éX'::text]", ""},
		{"bpchar", "character(1000000)[]", "'{X}'::bpchar[]", `[]string{"X"+strings.Repeat(" ",999999)}`},
		{"bool", "boolean[]", "'{t,f,t}'::boolean[]", "[]bool{true,false,true}"},
		{"text", "text[]", `'{"NULL","a,b","",it''s}'::text[]`, `[]string{"NULL","a,b","","it's"}`},
		{"numeric", "numeric(10,2)[]", "'{}'::numeric[]", "[]pgtype.Numeric{}"},
		{"timestamp", "timestamp(6) without time zone[]", "ARRAY[]::timestamp without time zone[]", "[]time.Time{}"},
		{"date", "date[]", "'{2024-02-29}'::date[]", "[]time.Time{time.Date(2024,2,29,0,0,0,0,time.UTC)}"},
		{"date", "date[]", "'{2024-02-29,infinity}'::date[]", ""},
		{"timestamp", "timestamp without time zone[]", "'{}'::timestamp with time zone[]", ""},
		{"text", "text[]", "'{a,NULL}'::text[]", ""},
		{"text", "text[]", "'{{a,b},{c,d}}'::text[]", ""},
		{"text", "text[]", "'[0:1]={a,b}'::text[]", ""},
		{"text", "text[]", "'{a}'::character varying[]", ""},
		{"text", "text[]", "ARRAY[current_user]::text[]", ""},
		{"text", "text[]", "'{a}'::text[] || '{b}'::text[]", ""},
		{"text", "text[]", "NULL::text[]", ""},
		{"int2", "smallint[]", "'{32768}'::smallint[]", ""},
		{"numeric", "numeric(6,2)[]", "ARRAY[1.2449::numeric(6,3)]", ""},
		{"numeric", "numeric(6,2)[]", "ARRAY[1,2::numeric(6,2]", ""},
		{"numeric", "numeric(6,2)[]", "ARRAY[1),2]", ""},
		{"numeric", "numeric[]", "'{NaN}'::numeric[]", ""},
	} {
		c := schema.Column{TypeSchema: "pg_catalog", Type: tc.column, SQLType: tc.decl, Array: true, Default: tc.sql}
		got, ok := literalDefault(c, scalar(c))
		if ok != (tc.want != "") || got != tc.want {
			t.Errorf("%s default %s: got %q, %t, want %q", tc.decl, tc.sql, got, ok, tc.want)
		}
	}
}

// Mutate the element before array and SQL quoting so the decoder sees
// valid catalog literals even for nested delimiters and escape characters.
func FuzzArrayDefault(f *testing.F) {
	for _, s := range []string{"", "NULL", "it's", "{a,b}", `a\"b`, "a\nb", "💬"} {
		f.Add(s)
	}
	f.Add("a\x00b")
	f.Add("\xff")
	f.Fuzz(func(t *testing.T, value string) {
		if len(value) > 4096 || !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
			return
		}
		raw, err := pgtype.NewMap().Encode(pgtype.TextArrayOID, pgtype.TextFormatCode, []string{value}, nil)
		if err != nil {
			t.Fatal(err)
		}
		sql := "'" + strings.ReplaceAll(string(raw), "'", "''") + "'::text[]"
		c := schema.Column{TypeSchema: "pg_catalog", Type: "text", SQLType: "text[]", Array: true, Default: sql}
		got, ok := literalDefault(c, "string")
		if !ok || got != "[]string{"+strconv.Quote(value)+"}" {
			t.Fatalf("%s yielded %q", sql, got)
		}
		c.Default = "ARRAY['a'::text, '" + strings.ReplaceAll(value, "'", "''") + "'::text, 'b'::text]"
		got, ok = literalDefault(c, "string")
		if !ok || got != `[]string{"a",`+strconv.Quote(value)+`,"b"}` {
			t.Fatalf("%s yielded %q", c.Default, got)
		}
	})
}

func TestJSONDefaults(t *testing.T) {
	c := schema.Column{TypeSchema: "pg_catalog", Type: "json", SQLType: "json", Nullable: true}
	for _, tc := range []struct{ sql, want string }{
		{`'  {"a":9007199254740993, "a":"it''s"}  '::json`, `jsontext.Value("{\"a\":9007199254740993, \"a\":\"it's\"}")`},
		{`'"null"'::json`, `jsontext.Value("\"null\"")`},
		{`'null'::json`, ""},
		{`NULL::json`, ""},
		{`'{}'::jsonb`, ""},
		{`'[]'::json::jsonb::json`, ""},
		{`json_build_object('x',1)`, ""},
		{`'{'::json`, ""},
	} {
		c.Default = tc.sql
		got, ok := literalDefault(c, scalar(c))
		if ok != (tc.want != "") || got != tc.want {
			t.Errorf("%s: got %q, %t, want %q", tc.sql, got, ok, tc.want)
		}
	}
}

func TestBinaryDefaults(t *testing.T) {
	for _, tc := range []struct{ pg, sqlite, want string }{
		{`'\x'::bytea`, "X''", `[]byte("")`},
		{`'\x00275cff'::bytea`, "(x'00275CFF')", `[]byte("\x00'\\\xff")`},
		{`'\x0'::bytea`, "x'0'", ""},
		{`'\xZZ'::bytea`, "X'ZZ'", ""},
		{`'\x42'::text`, "'0x42' || '0x43'", ""},
		{`'42'::bytea`, "42 + 1", ""},
		{`decode('42','hex')`, "zeroblob(1)", ""},
	} {
		for _, c := range []schema.Column{
			{TypeSchema: "pg_catalog", Type: "bytea", SQLType: "bytea", Default: tc.pg},
			{Type: "BLOB", SQLType: "BLOB", Default: tc.sqlite},
		} {
			got, ok := literalDefault(c, "[]byte")
			if ok != (tc.want != "") || got != tc.want {
				t.Errorf("%s default %s: got %q, %t, want %q", c.Type, c.Default, got, ok, tc.want)
			}
		}
	}
}

func TestUUIDDefaults(t *testing.T) {
	c := schema.Column{TypeSchema: "pg_catalog", Type: "uuid", SQLType: "uuid"}
	for _, sql := range []string{
		"gen_random_uuid()", "NULL::uuid",
		"'00000000-0000-0000-0000-000000000000'::text",
		"'00000000-0000-0000-0000-000000000000'::text::uuid",
		"'00000000_0000_0000_0000_000000000000'::uuid",
		"'not a uuid'::uuid",
	} {
		c.Default = sql
		if got, ok := literalDefault(c, scalar(c)); ok {
			t.Errorf("unexpected UUID default %q: %s", sql, got)
		}
	}
}

func TestHstoreDefaults(t *testing.T) {
	c := schema.Column{Type: "hstore", TypeSchema: "app", TypeExtension: "hstore", SQLType: "app.hstore"}
	for _, tc := range []struct{ sql, want string }{
		{`''::app.hstore`, `pgtype.Hstore{}`},
		{`'"z"=>NULL, "a"=>"NULL", "i"=>"can''t"'::app.hstore`, `pgtype.Hstore{"a":hstoreValue("NULL"),"i":hstoreValue("can't"),"z":nil}`},
		{`'"a"=>"b"'::other.hstore`, ""},
		{`'bad'::app.hstore`, ""},
		{`app.hstore('key','value')`, ""},
	} {
		c.Default = tc.sql
		got, ok := literalDefault(c, scalar(c))
		if ok != (tc.want != "") || got != tc.want {
			t.Errorf("%s got %q, %t, want %q", tc.sql, got, ok, tc.want)
		}
	}
}

func TestNetworkDefaults(t *testing.T) {
	for _, tc := range []struct {
		typ, value string
		ok         bool
	}{
		{"inet", "192.168.1.1", true}, {"inet", "2001:db8::abcd/64", true},
		{"cidr", "192.168.1.0/25", true}, {"cidr", "192.168.1.1/25", false},
		{"inet", "::1/129", false}, {"inet", "fe80::1%eth0", false}, {"inet", "invalid", false},
		{"macaddr", "01:23:45:67:89:0a", true}, {"macaddr", "ff:ff", false},
		{"macaddr8", "01:23:45:67:89:0a", false}, {"macaddr", "00:11:22:33:44:55:66:77", false},
		{"macaddr8", "00:11:22:33:44:55:66:77", true},
	} {
		c := schema.Column{TypeSchema: "pg_catalog", SQLType: tc.typ, Type: tc.typ, Default: "'" + tc.value + "'::" + tc.typ}
		if got, ok := literalDefault(c, scalar(c)); ok != tc.ok {
			t.Errorf("%s got %q, %v", c.Default, got, ok)
		}
	}
}

func TestBitDefaults(t *testing.T) {
	for _, tc := range []struct {
		decl, sql string
		ok        bool
	}{
		{"bit(8)", `'00000011'::"bit"`, true},
		{"bit(4)", `'0011'::bit(4)`, true},
		{"bit varying", `''::"bit"`, true},
		{"bit varying(8)", `'0011'::bit varying`, true},
		{"bit(4)", `'1'::"bit"`, false},
		{"bit(4)", `'0011'::text`, false},
		{"bit(4)", `'000x'::"bit"`, false},
		{"bit varying(4)", `'10101'::bit varying`, false},
		{"bit(8)", `(127)::bit(8)`, false},
		{"bit(8)", `'1010'::"bit" || '1010'::"bit"`, false},
		{"bit(8)", `NULL::"bit"`, false},
	} {
		c := schema.Column{SQLType: tc.decl, TypeSchema: "pg_catalog", Type: "bit", Default: tc.sql}
		if strings.HasPrefix(tc.decl, "bit varying") {
			c.Type = "varbit"
		}
		if got, ok := literalDefault(c, scalar(c)); ok != tc.ok {
			t.Errorf("%s default %s: %q %t", tc.decl, tc.sql, got, ok)
		}
	}
}

func TestClockExpressionDefaults(t *testing.T) {
	for _, sql := range []string{
		"CURRENT_TIME", "LOCALTIME", "now()::time without time zone",
		"'00:00:00'::time with time zone", "'2024-03-01'::date",
		"'24:00:01'::time without time zone", "'12:61:00'::time without time zone",
		"'12:34:00.0000001'::time without time zone", "'12:34:56'::time(7) without time zone",
	} {
		c := schema.Column{TypeSchema: "pg_catalog", Type: "time", SQLType: "time without time zone", Default: sql}
		if got, ok := literalDefault(c, scalar(c)); ok {
			t.Errorf("%s generated %q", sql, got)
		}
	}
}

// Compare all cast and storage precisions with PostgreSQL, especially
// double rounding, fractional ties and carry into 24:00.
func TestClockDefaults(t *testing.T) {
	values := []string{"00:00:00", "00:00:00.000001", "12:34:56.123456", "23:59:59.999994", "23:59:59.999995", "23:59:59.999996", "24:00:00"}
	for precision := 0; precision < 5; precision++ {
		for _, suffix := range []string{"49", "50", "51"} {
			values = append(values, "23:59:59."+strings.Repeat("9", precision)+suffix)
		}
	}
	db := testdb.Postgres(t)
	for source := 0; source <= 6; source++ {
		for target := 0; target <= 6; target++ {
			cast := fmt.Sprintf("time(%d) without time zone", source)
			decl := fmt.Sprintf("time(%d) without time zone", target)
			var stored []pgtype.Time
			err := db.QueryRow(t.Context(), "SELECT ARRAY(SELECT v::"+cast+"::"+decl+" FROM unnest($1::text[]) AS v)", values).Scan(&stored)
			if err != nil || len(stored) != len(values) {
				t.Fatal(err, len(stored))
			}
			for i, value := range values {
				c := schema.Column{TypeSchema: "pg_catalog", Type: "time", SQLType: decl, Default: "'" + value + "'::" + cast}
				got, ok := literalDefault(c, scalar(c))
				if !ok || got != fmt.Sprintf("%#v", stored[i]) {
					t.Fatalf("%s to %s: got %q want %#v", c.Default, decl, got, stored[i])
				}
			}
		}
	}
}

func TestDeferredRangeDefaults(t *testing.T) {
	for _, tc := range []struct{ typ, sql string }{
		{"daterange", "daterange(CURRENT_DATE, NULL)"},
		{"daterange", "'[2024-02-29,10000-01-01)'::daterange"},
		{"int4range", "'[1,3)'::int4range + '[2,5)'::int4range"},
		{"int4range", "'[1,2147483648)'::int4range"},
		{"int8range", "'bad'::int8range"},
		{"nummultirange", "'{[1,2),[3,Infinity)}'::nummultirange"},
		{"datemultirange", "'bad'::datemultirange"},
	} {
		c := schema.Column{TypeSchema: "pg_catalog", SQLType: tc.typ, Type: tc.typ, Default: tc.sql}
		if got, ok := literalDefault(c, scalar(c)); ok || got != "" {
			t.Errorf("generated %s from %s", got, tc.sql)
		}
	}
}
