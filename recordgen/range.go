package recordgen

import (
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/schema"
)

// pg_get_expr emits canonical ranges, including merged multirange members.
// Let pgx handle their quoting and punctuation, then reuse the scalar
// literal encoders. A single unsupported bound defers the entire default.
func rangeLiteral(c schema.Column, value string) (string, bool) {
	m := pgtype.NewMap()
	t, ok := m.TypeForName(c.Type)
	if !ok {
		return "", false
	}
	name := rangeName(c.Type)
	if name == c.Type {
		var r pgtype.Range[string]
		if m.Scan(t.OID, pgtype.TextFormatCode, []byte(value), &r) != nil {
			return "", false
		}
		return rangeExpression(name, r)
	}
	var ranges pgtype.Multirange[pgtype.Range[string]]
	if m.Scan(t.OID, pgtype.TextFormatCode, []byte(value), &ranges) != nil {
		return "", false
	}
	var members []string
	for _, r := range ranges {
		member, ok := rangeExpression(name, r)
		if !ok {
			return "", false
		}
		members = append(members, member)
	}
	return scalar(c) + "{" + strings.Join(members, ",") + "}", true
}

func rangeExpression(name string, r pgtype.Range[string]) (string, bool) {
	sub := rangeTypes[name]
	kinds := map[pgtype.BoundType]string{pgtype.Empty: "Empty", pgtype.Unbounded: "Unbounded", pgtype.Inclusive: "Inclusive", pgtype.Exclusive: "Exclusive"}
	var fields []string
	for _, b := range []struct {
		side, text string
		kind       pgtype.BoundType
	}{{"Lower", r.Lower, r.LowerType}, {"Upper", r.Upper, r.UpperType}} {
		fields = append(fields, b.side+"Type:pgtype."+kinds[b.kind])
		if b.kind == pgtype.Unbounded || b.kind == pgtype.Empty {
			continue
		}
		value, ok := rangeBound(sub.subtype, sub.wrapper, b.text)
		if !ok {
			return "", false
		}
		fields = append(fields, b.side+":"+value)
	}
	return "pgtype.Range[pgtype." + sub.wrapper + "]{Valid:true," + strings.Join(fields, ",") + "}", true
}

func rangeBound(subtype, wrapper, text string) (string, bool) {
	typ := "pgtype." + wrapper
	switch subtype {
	case "numeric":
		return numericLiteral("numeric", text)
	case "int4", "int8":
		value, ok := integerDefault(goTypes[subtype], text)
		return typ + "{" + GoName(goTypes[subtype]) + ":" + value + ",Valid:true}", ok
	}
	switch text {
	case "-infinity":
		return typ + "{InfinityModifier:pgtype.NegativeInfinity,Valid:true}", true
	case "infinity":
		return typ + "{InfinityModifier:pgtype.Infinity,Valid:true}", true
	}
	decl := map[string]string{"date": "date", "timestamp": "timestamp without time zone", "timestamptz": "timestamp with time zone"}[subtype]
	at, ok := calendarLiteral(schema.Column{TypeSchema: "pg_catalog", Type: subtype}, decl, decl, text)
	return typ + "{Time:" + at + ",Valid:true}", ok
}
