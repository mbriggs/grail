package recordgen

import (
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/schema"
)

// pg_get_expr omits column modifiers from timestamp and array casts.
var typeModifier = regexp.MustCompile(`\([0-9]+(,-?[0-9]+)?\)`)

func arrayDefault(c schema.Column, typ, sql string) (string, bool) {
	decl, ok := strings.CutSuffix(c.SQLType, "[]")
	if !ok {
		return "", false
	}
	cast := arrayCast(c)
	literal, ok := strings.CutSuffix(sql, "::"+cast)
	if !ok {
		if body, constructor := strings.CutPrefix(sql, "ARRAY["); constructor && strings.HasSuffix(body, "]") {
			return arrayConstructor(c, typ, decl, body[:len(body)-1])
		}
		return "", false
	}
	if literal == "ARRAY[]" || literal == "'{}'" {
		return "[]" + typ + "{}", true
	}
	raw, ok := quotedLiteral(literal)
	if !ok || !strings.HasPrefix(raw, "{") {
		return "", false
	}
	// Use the driver for quoting and escapes. Scanning into string rejects
	// NULL elements, which a slice of scalar Go values cannot represent.
	var values pgtype.Array[string]
	if err := pgtype.NewMap().Scan(pgtype.TextArrayOID, pgtype.TextFormatCode, []byte(raw), &values); err != nil || len(values.Dims) != 1 {
		return "", false
	}
	for i, v := range values.Elements {
		value, ok := postgresLiteral(c, decl, v)
		if !ok {
			return "", false
		}
		values.Elements[i] = value
	}
	return "[]" + typ + "{" + strings.Join(values.Elements, ",") + "}", true
}

// pg_get_expr emits ARRAY constructors with casts on individual elements.
// Skip commas in quoted text, identifiers and type modifiers. Doubled quotes close
// and immediately reopen a span. Every element must pass the scalar decoder.
func arrayConstructor(c schema.Column, typ, decl, body string) (string, bool) {
	var values []string
	var quote rune
	start, depth := 0, 0
	for i, r := range body + "," {
		if quote != 0 {
			if r == quote {
				quote = 0
			}
			continue
		}
		switch r {
		case '\'', '"':
			quote = r
		case '(':
			depth++
		case ')':
			depth--
			if depth < 0 {
				return "", false
			}
		case ',':
			if depth != 0 {
				continue
			}
			v, ok := scalarDefault(c, typ, decl, strings.TrimSpace(body[start:i]))
			if !ok {
				return "", false
			}
			values = append(values, v)
			start = i + 1
		}
	}
	if quote != 0 || depth != 0 {
		return "", false
	}
	return "[]" + typ + "{" + strings.Join(values, ",") + "}", true
}

func arrayCast(c schema.Column) string {
	cast := c.SQLType
	if c.TypeSchema == "pg_catalog" {
		cast = typeModifier.ReplaceAllString(cast, "")
		switch c.Type {
		case "bpchar":
			cast = "bpchar[]"
		case "bit":
			cast = `"bit"[]`
		case "interval":
			cast = "interval[]"
		}
	}
	return cast
}
