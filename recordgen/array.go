package recordgen

import (
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"grail/schema"
)

// pg_get_expr omits column modifiers from timestamp and array casts.
var typeModifier = regexp.MustCompile(`\([0-9]+(,-?[0-9]+)?\)`)

func arrayDefault(c schema.Column, typ, sql string) (string, bool) {
	decl, ok := strings.CutSuffix(c.SQLType, "[]")
	if !ok {
		return "", false
	}
	cast := c.SQLType
	if c.TypeSchema == "pg_catalog" {
		cast = typeModifier.ReplaceAllString(cast, "")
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
		value, ok := postgresLiteral(c, decl, v)
		if !ok {
			return "", false
		}
		values.Elements[i] = value
	}
	return "[]" + typ + "{" + strings.Join(values.Elements, ",") + "}", true
}
