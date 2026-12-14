package recordgen

import (
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
)

var (
	numericType = regexp.MustCompile(`^numeric\([0-9]{1,4},(-?[0-9]{1,4})\)$`)
	decimalText = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?$`)
)

// The cast in pg_get_expr describes the literal. For example a bigint
// column may have '-5'::integer as its default. Reject extra operations,
// including casts that can change the value before assignment.
func numberText(sql string, casts ...string) string {
	if literal, cast, ok := strings.Cut(sql, "::"); ok {
		if !slices.Contains(casts, cast) {
			return ""
		}
		sql = literal
	}
	if text, ok := quotedLiteral(sql); ok {
		return text
	}
	return sql
}

func integerDefault(typ, sql string) (string, bool) {
	width := map[string]int{"int16": 16, "int32": 32, "int64": 64}[typ]
	n, err := strconv.ParseInt(sql, 10, width)
	return strconv.FormatInt(n, 10), err == nil
}

// Exact arithmetic keeps generation independent of floating point.
func numericLiteral(decl, sql string) (string, bool) {
	// An explicit cast to the destination scale needs only one rounding.
	// A different scale could round twice, so leave it to PostgreSQL.
	if numericType.MatchString(decl) && strings.HasSuffix(sql, "::"+decl) {
		sql = numberText(sql, decl)
	} else {
		sql = numberText(sql, "numeric", "integer", "bigint", "smallint")
	}
	if !decimalText.MatchString(sql) {
		return "", false
	}
	var n pgtype.Numeric
	if err := n.Scan(sql); err != nil {
		return "", false
	}
	if n.Int.Sign() != 0 && decl != "numeric" {
		parts := numericType.FindStringSubmatch(decl)
		if parts == nil {
			return "", false // A domain can hide the underlying scale.
		}
		scale, _ := strconv.Atoi(parts[1])
		if err := n.Scan(roundDecimal(sql, scale)); err != nil {
			return "", false
		}
	}
	if n.Int.Sign() == 0 {
		n.Exp = 0 // pgx binary zero carries no scale.
	}
	coefficient := fmt.Sprintf("big.NewInt(%s)", n.Int)
	if !n.Int.IsInt64() {
		coefficient = fmt.Sprintf("func()*big.Int{v,_:=new(big.Int).SetString(%q,10);return v}()", n.Int.String())
	}
	return fmt.Sprintf("pgtype.Numeric{Int:%s,Exp:%d,Valid:true}", coefficient, n.Exp), true
}

// Rat.FloatString rounds ties away from zero, as PostgreSQL numeric does.
// Negative scales round to the left of the decimal point.
func roundDecimal(sql string, scale int) string {
	value, ok := new(big.Rat).SetString(sql)
	if !ok {
		return ""
	}
	if scale >= 0 {
		return value.FloatString(scale)
	}
	factor := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(-scale)), nil)
	value.Quo(value, new(big.Rat).SetInt(factor))
	rounded := value.FloatString(0)
	if rounded == "0" || rounded == "-0" {
		return "0"
	}
	return rounded + strings.Repeat("0", -scale)
}

// Restrict ParseFloat to decimal SQL literals. In particular, SQLite's
// hexadecimal integer syntax has different semantics from Go hex floats.
var floatText = regexp.MustCompile(`^[+-]?([0-9]+(\.[0-9]*)?|\.[0-9]+)([eE][+-]?[0-9]+)?$`)

func floatDefault(typ, sql string, postgres bool) (string, bool) {
	bits := 64
	native := "double precision"
	if typ == "float32" {
		bits, native = 32, "real"
	}
	if postgres {
		sql = numberText(sql, native, "numeric", "integer", "bigint", "smallint")
		switch sql {
		case "NaN":
			return typ + "(math.NaN())", true
		case "Infinity":
			return typ + "(math.Inf(1))", true
		case "-Infinity":
			return typ + "(math.Inf(-1))", true
		}
	} else {
		sql = numberText(sql)
	}
	if !floatText.MatchString(sql) {
		return "", false
	}
	v, err := strconv.ParseFloat(sql, bits)
	if err != nil {
		return "", false
	}
	if v == 0 && postgres && strings.HasPrefix(sql, "-") {
		return typ + "(math.Copysign(0,-1))", true
	}
	return strconv.FormatFloat(v, 'g', -1, bits), true
}
