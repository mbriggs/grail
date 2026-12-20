package recordgen

import (
	"cmp"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/internal/sqlrow"
	"github.com/mbriggs/grail/schema"
)

// SQLite retains extra parentheses around literals in pragma_table_xinfo.
// Callers still have to recognize the entire remaining expression.
func defaultSQL(c schema.Column) string {
	sql := strings.TrimSpace(c.Default)
	for strings.HasPrefix(sql, "(") && strings.HasSuffix(sql, ")") {
		sql = strings.TrimSpace(sql[1 : len(sql)-1])
	}
	return sql
}

// pg_get_expr can show the source type of an implicit coercion, drop
// column modifiers or spell character and bit types by catalog name.
// Match the entire cast so an expression like NULL::text IS NULL survives.
var nullSourceType = regexp.MustCompile(`^(?:smallint|integer|bigint|real|double precision|text|bpchar|"bit"|(?:numeric|character(?: varying)?|bit(?: varying)?)(?:\([0-9]+(?:,-?[0-9]+)?\))?)(?:\[\])?$`)

// A literal NULL supplies neither a timestamp nor a required field's
// zero value. Leave computed defaults and quoted strings to the database.
func hasValueDefault(c schema.Column) bool {
	sql := defaultSQL(c)
	if sql == "" || strings.EqualFold(sql, "NULL") {
		return false
	}
	cast, ok := strings.CutPrefix(sql, "NULL::")
	if !ok || cast == "" || c.TypeSchema == "" {
		return true
	}
	// A column default can override a domain default with a typed NULL
	// of the base type. citext also accepts an implicit cast from text.
	if cast == c.SQLType || cast == c.DomainBase || c.TypeExtension == "citext" && cast == "text" {
		return false
	}
	if c.TypeSchema != "pg_catalog" {
		return true
	}
	kind, _ := temporalUnit(cast)
	return kind == "" && !intervalType.MatchString(cast) && !nullSourceType.MatchString(cast)
}

// A draft can start with a value only if the catalog describes it exactly.
// Never execute a default during generation or splice SQL into Go source.
func (g *generator) newRecord(t schema.Table, model string) {
	if tracks(t) {
		fmt.Fprintf(&g.body, "func defaults%s() %s {\n", model, model)
	} else {
		fmt.Fprintf(&g.body, "func (ops%s) New() %s {\n", model, model)
	}
	var fields []string
	for _, c := range t.Columns {
		typ := g.backend.column(c).scalar
		if t.Strict && c.Type == "ANY" {
			// STRICT ANY preserves literal storage classes like an untyped column.
			c.Type = ""
		}
		value, ok := literalDefault(c, typ)
		if !ok {
			continue
		}
		g.defaultImports(c, typ, value)
		if c.Array {
			typ = "[]" + typ
		}
		field := GoName(c.Name)
		if g.pointerField(c) {
			fmt.Fprintf(&g.body, "var default%s %s = %s\n", field, typ, value)
			value = "&default" + field
		}
		fields = append(fields, field+":"+value)
	}
	fmt.Fprintf(&g.body, "return %s{%s}\n}\n\n", model, strings.Join(fields, ","))
}

func (g *generator) defaultImports(c schema.Column, typ, value string) {
	if typ == "pgtype.Hstore" {
		g.helpers["hstoreValue"] = "func hstoreValue(s string)*string{return &s}\n"
	}
	if c.Type == "bpchar" && strings.Contains(value, `strings.Repeat(" ",`) {
		g.imports["strings"] = true
	}
	if strings.Contains(typ, "pgtype.Numeric") && strings.Contains(value, "big.") {
		g.imports["math/big"] = true
	}
	if strings.Contains(typ, "pgtype.Range[") && strings.Contains(value, "time.Date(") {
		g.imports["time"] = true
	}
	if (typ == "float32" || typ == "float64") && strings.Contains(value, "math.") {
		g.imports["math"] = true
	}
}

func literalDefault(c schema.Column, typ string) (string, bool) {
	if c.Default == "" || c.Generated != "" || c.Identity != "" || c.Sequence != "" {
		return "", false
	}
	sql := defaultSQL(c)
	if c.Array {
		return arrayDefault(c, typ, sql)
	}
	return scalarDefault(c, typ, cmp.Or(c.DomainBase, c.SQLType), sql)
}

func scalarDefault(c schema.Column, typ, decl, sql string) (string, bool) {
	if typ == "time.Time" || typ == "pgtype.Time" {
		return calendarDefault(c, decl, sql)
	}
	if c.EnumValues != nil || extensionCodecs[c.Type] != "" {
		return typedDefault(c, decl, sql)
	}
	if c.TypeSchema == "pg_catalog" {
		return catalogDefault(c, typ, decl, sql)
	}
	return sqliteValueDefault(sql, typ, c.Type != "" && typ != "string" && typ != "[]byte")
}

func catalogDefault(c schema.Column, typ, decl, sql string) (string, bool) {
	if rangeTypes[rangeName(c.Type)].wrapper != "" {
		return typedDefault(c, decl, sql)
	}
	// pg_get_expr can include the result type even for a literal.
	switch c.Type {
	case "interval", "bit", "varbit", "bytea", "uuid", "json", "jsonb", "inet", "cidr", "macaddr", "macaddr8":
		return typedDefault(c, decl, sql)
	case "numeric":
		return numericLiteral(decl, sql)
	case "float4", "float8":
		return floatDefault(typ, sql)
	case "int2", "int4", "int8":
		value := numberText(sql, "smallint", "integer", "bigint", "numeric")
		// PostgreSQL rounds numeric assignments before checking the
		// integer width. A float conversion would lose bigint ties.
		if strings.Contains(value, ".") && decimalText.MatchString(value) {
			value = roundDecimal(value, 0)
		}
		return integerDefault(typ, value)
	case "text", "varchar", "bpchar":
		if c.Type == "bpchar" {
			sql = strings.TrimSuffix(sql, "::bpchar")
		}
		sql = strings.TrimSuffix(strings.TrimSuffix(sql, "::character varying"), "::text")
		value, ok := quotedLiteral(sql)
		if !ok {
			return "", false
		}
		return postgresLiteral(c, decl, value)
	case "bool":
		return sql, sql == "true" || sql == "false"
	default:
		return "", false
	}
}

func byteaDefault(value string) (string, bool) {
	digits, ok := strings.CutPrefix(value, `\x`)
	if !ok {
		return "", false
	}
	b, err := hex.DecodeString(digits)
	if err != nil {
		return "", false
	}
	return "[]byte(" + strconv.Quote(string(b)) + ")", true
}

// format_type and pg_get_expr use the same search path and quote
// identifiers alike. Only remove the resolved type's exact cast.
func typedDefault(c schema.Column, decl, sql string) (string, bool) {
	literal, cast := strings.CutSuffix(sql, "::"+decl)
	// pg_get_expr retains the source literal's type, often without
	// the target width. B and X literals both use the fixed bit type.
	if !cast && (c.Type == "bit" || c.Type == "varbit") {
		literal, cast = strings.CutSuffix(sql, `::"bit"`)
		if !cast {
			literal, cast = strings.CutSuffix(sql, "::bit varying")
		}
	}
	// PostgreSQL already applies an explicit interval cast to the
	// deparsed literal. The target column can still narrow it further.
	if !cast && c.Type == "interval" && c.TypeSchema == "pg_catalog" {
		var source string
		literal, source, cast = strings.Cut(sql, "::")
		cast = cast && intervalType.MatchString(source)
	}
	value, ok := quotedLiteral(literal)
	if !cast || !ok {
		return "", false
	}
	return postgresLiteral(c, decl, value)
}

// PostgreSQL outputs the same value inside a typed literal and an array
// element once the enclosing SQL and array quotes have been removed.
func postgresLiteral(c schema.Column, decl, value string) (string, bool) {
	if c.EnumValues != nil {
		return strconv.Quote(value), slices.Contains(c.EnumValues, value)
	}
	switch c.Type {
	case "ltree", "citext":
		return strconv.Quote(value), true
	case "hstore":
		return hstoreDefault(value)
	}
	if c.TypeSchema != "pg_catalog" {
		return "", false
	}
	if rangeTypes[rangeName(c.Type)].wrapper != "" {
		return rangeLiteral(c, value)
	}
	return catalogLiteral(c, decl, value)
}
func catalogLiteral(c schema.Column, decl, value string) (string, bool) {
	switch c.Type {
	case "text", "varchar", "bpchar":
		return postgresText(decl, value)
	case "int2", "int4", "int8":
		return integerDefault(scalar(c), value)
	case "bool":
		return strconv.FormatBool(value == "t"), value == "t" || value == "f"
	case "float4", "float8":
		return floatDefault(scalar(c), value)
	case "interval":
		return intervalLiteral(decl, value)
	case "bit", "varbit":
		return bitDefault(decl, value)
	case "date", "time", "timestamp", "timestamptz":
		return calendarLiteral(c, decl, decl, value)
	case "numeric":
		return numericLiteral(decl, value)
	}
	return encodedLiteral(c, value)
}
func encodedLiteral(c schema.Column, value string) (string, bool) {
	switch c.Type {
	case "bytea":
		return byteaDefault(value)
	case "inet", "cidr", "macaddr", "macaddr8":
		return networkDefault(c.Type, value)
	case "uuid":
		var id pgtype.UUID
		if err := id.Scan(value); err != nil || id.String() != value {
			return "", false
		}
		return fmt.Sprintf("%#v", id), true
	case "json", "jsonb":
		// pgx reads JSON null into a nil pointer only for nullable scalars.
		if !c.Array && c.Nullable && value == "null" {
			return "", false
		}
		return jsonDefault(value)
	}
	return "", false
}

// Both widths count characters. Assignment discards only excess ASCII
// spaces. Fixed-width character also pads shorter values on the right.
func postgresText(decl, value string) (string, bool) {
	kind, size, sized := strings.Cut(decl, "(")
	if !sized || kind != "character" && kind != "character varying" {
		return strconv.Quote(value), true
	}
	width, err := strconv.Atoi(strings.TrimSuffix(size, ")"))
	if err != nil || width < 1 {
		return "", false
	}
	extra := utf8.RuneCountInString(value) - width
	if extra > 0 {
		if extra > len(value)-len(strings.TrimRight(value, " ")) {
			return "", false
		}
		value = value[:len(value)-extra]
	} else if extra < 0 && kind == "character" {
		// Fold common widths into a constant. Keep wide defaults compact.
		if -extra > 32 {
			return fmt.Sprintf(`%s+strings.Repeat(" ",%d)`, strconv.Quote(value), -extra), true
		}
		value += strings.Repeat(" ", -extra)
	}
	return strconv.Quote(value), true
}

func jsonDefault(value string) (string, bool) {
	// Match pgx's RawMessage scan, preserving internal whitespace, duplicate
	// keys and exact numbers without decoding through a map or float64.
	var raw jsontext.Value
	if err := json.Unmarshal([]byte(value), &raw, jsontext.AllowDuplicateNames(true)); err != nil {
		return "", false
	}
	return "jsontext.Value(" + strconv.Quote(string(raw)) + ")", true
}

var temporalType = regexp.MustCompile(`^(timestamp|time)(?:\(([0-6])\))?( (?:with|without) time zone)$`)

func temporalUnit(decl string) (string, time.Duration) {
	if decl == "date" {
		return decl, time.Nanosecond
	}
	parts := temporalType.FindStringSubmatch(decl)
	if parts == nil || parts[1] == "time" && parts[3] == " with time zone" {
		return "", 0
	}
	return parts[1] + parts[3], precisionUnit(parts[2])
}

// Catalog declarations omit precision or specify one digit from 0 to 6.
func precisionUnit(digit string) time.Duration {
	if digit == "" {
		return time.Microsecond
	}
	unit := time.Second
	for range int(digit[0] - '0') {
		unit /= 10
	}
	return unit
}

func calendarDefault(c schema.Column, decl, sql string) (string, bool) {
	cast, quote := decl, "'"
	if c.TypeSchema == "pg_catalog" {
		var ok bool
		sql, cast, ok = strings.Cut(sql, "::")
		if !ok {
			return "", false
		}
	} else if strings.HasPrefix(sql, `"`) {
		quote = `"`
	}
	value, ok := delimitedLiteral(sql, quote)
	if !ok {
		return "", false
	}
	return calendarLiteral(c, decl, cast, value)
}

// PostgreSQL applies the literal cast before the column modifier. Cross-type
// casts may depend on the inserting session's timezone. SQLite preserves
// fractional seconds regardless of declared precision.
func calendarLiteral(c schema.Column, decl, cast, value string) (string, bool) {
	source, target := time.Nanosecond, time.Nanosecond
	if c.TypeSchema == "pg_catalog" {
		var from, to string
		from, source = temporalUnit(cast)
		to, target = temporalUnit(decl)
		if from == "" || from != to {
			return "", false
		}
		if to == "time without time zone" {
			return clockLiteral(value, source, target)
		}
	}
	if strings.EqualFold(c.Type, "date") && len(value) != len(time.DateOnly) {
		return "", false
	}
	at, ok := sqlrow.ParseTimestamp(value)
	if !ok && c.TypeSchema == "pg_catalog" {
		// PostgreSQL omits the minutes on whole-hour UTC offsets.
		var err error
		at, err = time.Parse("2006-01-02 15:04:05-07", value)
		ok = err == nil
	}
	if !ok {
		return "", false
	}
	at = roundTimestamp(roundTimestamp(at.UTC(), source), target)
	return fmt.Sprintf("time.Date(%d,%d,%d,%d,%d,%d,%d,time.UTC)", at.Year(), at.Month(), at.Day(), at.Hour(), at.Minute(), at.Second(), at.Nanosecond()), true
}

func roundTimestamp(at time.Time, unit time.Duration) time.Time {
	// PostgreSQL rounds ties away from its epoch (2000-01-01).
	if at.Year() < 2000 && unit > 1 && time.Duration(at.Nanosecond())%unit == unit/2 {
		at = at.Add(-time.Nanosecond)
	}
	return at.Round(unit)
}

// PostgreSQL's final time of day cannot be represented by time.Time.
var clockText = regexp.MustCompile(`^(?:24:00:00|(?:[01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9](?:\.[0-9]{1,6})?)$`)

func clockLiteral(value string, source, target time.Duration) (string, bool) {
	var clock pgtype.Time
	if !clockText.MatchString(value) || clock.Scan(value) != nil {
		return "", false
	}
	elapsed := time.Duration(clock.Microseconds) * time.Microsecond
	clock.Microseconds = elapsed.Round(source).Round(target).Microseconds()
	return fmt.Sprintf("%#v", clock), true
}

func quotedLiteral(sql string) (string, bool) {
	return delimitedLiteral(sql, "'")
}

func delimitedLiteral(sql, quote string) (string, bool) {
	if len(sql) < 2 || !strings.HasPrefix(sql, quote) || !strings.HasSuffix(sql, quote) {
		return "", false
	}
	content := sql[1 : len(sql)-1]
	value := strings.ReplaceAll(content, quote+quote, quote)
	// An unmatched interior quote could delimit another SQL expression.
	return value, strings.ReplaceAll(value, quote, quote+quote) == content
}

func hstoreDefault(value string) (string, bool) {
	var h pgtype.Hstore
	if err := h.Scan(value); err != nil {
		return "", false
	}
	var pairs []string
	for _, key := range slices.Sorted(maps.Keys(h)) {
		v := "nil"
		if h[key] != nil {
			v = "hstoreValue(" + strconv.Quote(*h[key]) + ")"
		}
		pairs = append(pairs, strconv.Quote(key)+":"+v)
	}
	return "pgtype.Hstore{" + strings.Join(pairs, ",") + "}", true
}

// PostgreSQL omits a full-width mask on inet hosts. Preserve the host
// bits of shorter prefixes, including IPv4-mapped IPv6 addresses.
func networkDefault(typ, value string) (string, bool) {
	if typ == "macaddr" || typ == "macaddr8" {
		addr, err := net.ParseMAC(value)
		if err != nil || typ == "macaddr" && len(addr) != 6 || typ == "macaddr8" && len(addr) != 8 {
			return "", false
		}
		return fmt.Sprintf("%#v", addr), true
	}
	var prefix netip.Prefix
	if strings.Contains(value, "/") {
		var err error
		prefix, err = netip.ParsePrefix(value)
		if err != nil || typ == "cidr" && prefix != prefix.Masked() {
			return "", false
		}
	} else {
		addr, err := netip.ParseAddr(value)
		if err != nil || addr.Zone() != "" {
			return "", false
		}
		prefix = netip.PrefixFrom(addr, addr.BitLen())
	}
	// Emit bytes so New neither reparses input nor needs a panic path.
	if prefix.Addr().Is4() {
		return fmt.Sprintf("netip.PrefixFrom(netip.AddrFrom4(%#v),%d)", prefix.Addr().As4(), prefix.Bits()), true
	}
	return fmt.Sprintf("netip.PrefixFrom(netip.AddrFrom16(%#v),%d)", prefix.Addr().As16(), prefix.Bits()), true
}

// pgx's text scanner treats every character other than 1 as zero.
// Require a canonical literal and leave any width conversion to PostgreSQL.
var bitDeclaration = regexp.MustCompile(`^bit( varying)?\(([0-9]+)\)$`)

func bitDefault(decl, value string) (string, bool) {
	if decl != "bit varying" {
		parts := bitDeclaration.FindStringSubmatch(decl)
		if parts == nil {
			return "", false
		}
		width, err := strconv.Atoi(parts[2])
		if err != nil || width < 1 || len(value) > width || parts[1] == "" && len(value) != width {
			return "", false
		}
	}
	if strings.Trim(value, "01") != "" {
		return "", false
	}
	var bits pgtype.Bits
	if err := bits.Scan(value); err != nil {
		return "", false
	}
	return fmt.Sprintf("%#v", bits), true
}
