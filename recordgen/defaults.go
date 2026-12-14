package recordgen

import (
	"fmt"
	"strconv"
	"strings"

	"grail/schema"
)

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
	if c.Default == "" || c.Generated != "" || c.Identity != "" || c.Array || c.Sequence != "" {
		return "", false
	}
	sql := strings.TrimSpace(c.Default)
	if c.TypeSchema == "pg_catalog" {
		// pg_get_expr can include the result type even for a literal.
		switch c.Type {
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
	case "string":
		value, ok := quotedLiteral(sql)
		return strconv.Quote(value), ok
	case "bool":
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
		width := map[string]int{"int16": 16, "int32": 32, "int64": 64}[typ]
		n, err := strconv.ParseInt(sql, 10, width)
		return strconv.FormatInt(n, 10), err == nil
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
