package recordgen

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"grail/schema"
)

// pg_get_expr omits column modifiers from the array cast.
var arrayModifier = regexp.MustCompile(`\([0-9]+(,-?[0-9]+)?\)`)

func arrayDefault(c schema.Column, typ, sql string) (string, bool) {
	decl, ok := strings.CutSuffix(c.SQLType, "[]")
	if !ok {
		return "", false
	}
	cast := c.SQLType
	if c.TypeSchema == "pg_catalog" {
		cast = arrayModifier.ReplaceAllString(cast, "")
	}
	literal, ok := strings.CutSuffix(sql, "::"+cast)
	if !ok {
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
		value, ok := arrayElement(c, decl, typ, v)
		if !ok {
			return "", false
		}
		values.Elements[i] = value
	}
	return "[]" + typ + "{" + strings.Join(values.Elements, ",") + "}", true
}

func arrayElement(c schema.Column, decl, typ, v string) (string, bool) {
	if c.EnumValues != nil {
		return strconv.Quote(v), slices.Contains(c.EnumValues, v)
	}
	if c.TypeSchema != "pg_catalog" {
		return "", false
	}
	switch c.Type {
	case "text", "varchar":
		return strconv.Quote(v), true
	case "int2", "int4", "int8":
		return integerDefault(typ, v)
	case "bool":
		return strconv.FormatBool(v == "t"), v == "t" || v == "f"
	case "bytea":
		return byteaDefault(v)
	case "json", "jsonb":
		return jsonDefault(v)
	case "float4", "float8":
		return floatDefault(typ, v, true)
	case "numeric":
		return numericLiteral(decl, v)
	}
	return "", false
}
