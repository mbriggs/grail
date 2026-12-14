package recordgen

import (
	"cmp"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"grail/schema"
)

// pg_get_expr retains some typed NULLs, for example when the precision
// of a timestamp literal differs from that of its column.
var nullTimeDefault = regexp.MustCompile(`^NULL::(date|timestamp(\([0-6]\))? (with|without) time zone)$`)

// SQLite retains extra parentheses around literals in pragma_table_xinfo.
// Callers still have to recognize the entire remaining expression.
func defaultSQL(c schema.Column) string {
	sql := strings.TrimSpace(c.Default)
	for strings.HasPrefix(sql, "(") && strings.HasSuffix(sql, ")") {
		sql = strings.TrimSpace(sql[1 : len(sql)-1])
	}
	return sql
}

// A literal NULL supplies neither a timestamp nor a required field's
// zero value. Leave computed defaults and quoted strings to the database.
func hasValueDefault(c schema.Column) bool {
	sql := defaultSQL(c)
	if sql == "" || strings.EqualFold(sql, "NULL") {
		return false
	}
	return c.TypeSchema != "pg_catalog" || !nullTimeDefault.MatchString(sql)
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
		value, ok := literalDefault(c, typ)
		if !ok {
			continue
		}
		if typ == "pgtype.Numeric" && strings.Contains(value, "big.") {
			g.imports["math/big"] = true
		}
		if c.Array {
			typ = "[]" + typ
		}
		field := GoName(c.Name)
		if c.Nullable {
			fmt.Fprintf(&g.body, "var default%s %s = %s\n", field, typ, value)
			value = "&default" + field
		}
		fields = append(fields, field+":"+value)
	}
	fmt.Fprintf(&g.body, "return %s{%s}\n}\n\n", model, strings.Join(fields, ","))
}

func literalDefault(c schema.Column, typ string) (string, bool) {
	if c.Default == "" || c.Generated != "" || c.Identity != "" || c.Sequence != "" {
		return "", false
	}
	sql := defaultSQL(c)
	if c.Array {
		return arrayDefault(c, typ, sql)
	}
	decl := cmp.Or(c.DomainBase, c.SQLType)
	if typ == "time.Time" {
		return calendarDefault(c, decl, sql)
	}
	if c.EnumValues != nil || typ == "json.RawMessage" {
		return typedDefault(c, decl, sql)
	}
	if c.TypeSchema == "pg_catalog" {
		// pg_get_expr can include the result type even for a literal.
		switch c.Type {
		case "bytea":
			return typedDefault(c, decl, sql)
		case "numeric":
			return numericLiteral(decl, sql)
		case "int2", "int4", "int8":
			// The cast describes the literal, even for a bigint column
			// with a default like '-5'::integer.
			if n, suffix, found := strings.Cut(sql, "::"); found {
				switch suffix {
				case "smallint", "integer", "bigint":
					sql = n
				default:
					return "", false
				}
			}
		case "text", "varchar":
			sql = strings.TrimSuffix(strings.TrimSuffix(sql, "::character varying"), "::text")
		case "bool":
		default:
			return "", false
		}
	}
	switch typ {
	case "[]byte":
		return blobDefault(sql)
	case "string":
		value, ok := quotedLiteral(sql)
		return strconv.Quote(value), ok
	case "bool":
		if value, ok := quotedLiteral(sql); ok {
			sql = value
		}
		switch strings.ToLower(sql) {
		case "true", "1":
			return "true", true
		case "false", "0":
			return "false", true
		}
	case "int16", "int32", "int64":
		if value, ok := quotedLiteral(sql); ok {
			sql = value
		}
		return integerDefault(typ, sql)
	}
	return "", false
}

func blobDefault(sql string) (string, bool) {
	if len(sql) < 3 || (sql[0] != 'x' && sql[0] != 'X') || sql[1] != '\'' || sql[len(sql)-1] != '\'' {
		return "", false
	}
	return hexBytes(sql[2 : len(sql)-1])
}

func byteaDefault(value string) (string, bool) {
	digits, ok := strings.CutPrefix(value, `\x`)
	if !ok {
		return "", false
	}
	return hexBytes(digits)
}

func hexBytes(digits string) (string, bool) {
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
	value, ok := quotedLiteral(literal)
	if !cast || !ok {
		return "", false
	}
	if c.EnumValues != nil {
		return strconv.Quote(value), slices.Contains(c.EnumValues, value)
	}
	if c.Type == "bytea" {
		return byteaDefault(value)
	}
	// pgx scans the literal null into a nil *json.RawMessage. A non-nullable
	// column or an array element instead receives the four JSON bytes.
	if c.Nullable && value == "null" {
		return "", false
	}
	return jsonDefault(value)
}

func jsonDefault(value string) (string, bool) {
	// Match pgx's RawMessage scan, preserving internal whitespace, duplicate
	// keys and exact numbers without decoding through a map or float64.
	var raw json.RawMessage
	if err := json.Unmarshal([]byte(value), &raw); err != nil {
		return "", false
	}
	return "json.RawMessage(" + strconv.Quote(string(raw)) + ")", true
}

func integerDefault(typ, sql string) (string, bool) {
	width := map[string]int{"int16": 16, "int32": 32, "int64": 64}[typ]
	n, err := strconv.ParseInt(sql, 10, width)
	return strconv.FormatInt(n, 10), err == nil
}

var timestampType = regexp.MustCompile(`^timestamp(?:\(([0-6])\))? (with|without) time zone$`)

// Only same-type casts are independent of the inserting session's timezone.
// SQLite preserves fractional seconds regardless of declared precision.
func calendarDefault(c schema.Column, cast, sql string) (string, bool) {
	unit := time.Nanosecond
	if c.TypeSchema == "pg_catalog" {
		if parts := timestampType.FindStringSubmatch(cast); parts != nil {
			cast = "timestamp " + parts[2] + " time zone"
			if parts[1] != "" {
				unit = time.Second
				for range int(parts[1][0] - '0') {
					unit /= 10
				}
			}
		} else if cast != "date" {
			return "", false
		}
		var ok bool
		if sql, ok = strings.CutSuffix(sql, "::"+cast); !ok {
			return "", false
		}
	}
	value, ok := quotedLiteral(sql)
	if !ok || strings.EqualFold(c.Type, "date") && len(value) != len(time.DateOnly) {
		return "", false
	}
	for _, layout := range []string{time.DateOnly, time.DateTime, time.RFC3339Nano,
		"2006-01-02 15:04:05Z07:00", "2006-01-02 15:04:05-07", "2006-01-02T15:04:05"} {
		if at, err := time.Parse(layout, value); err == nil {
			at = at.UTC()
			// PostgreSQL rounds ties away from its epoch (2000-01-01).
			if at.Year() < 2000 && unit > 1 && time.Duration(at.Nanosecond())%unit == unit/2 {
				at = at.Add(-time.Nanosecond)
			}
			at = at.Round(unit)
			return fmt.Sprintf("time.Date(%d,%d,%d,%d,%d,%d,%d,time.UTC)", at.Year(), at.Month(), at.Day(), at.Hour(), at.Minute(), at.Second(), at.Nanosecond()), true
		}
	}
	return "", false
}

func quotedLiteral(sql string) (string, bool) {
	if len(sql) < 2 || sql[0] != '\'' || sql[len(sql)-1] != '\'' {
		return "", false
	}
	content := sql[1 : len(sql)-1]
	value := strings.ReplaceAll(content, "''", "'")
	// A single quote in the interior could delimit another SQL expression.
	return value, strings.ReplaceAll(value, "'", "''") == content
}
