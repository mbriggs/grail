package recordgen

import (
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
)

var (
	numericType = regexp.MustCompile(`^numeric\([0-9]{1,4},(-?[0-9]{1,4})\)$`)
	decimalText = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?$`)
)

// pg_get_expr emits decimal notation, sometimes with an explicit cast.
// Exact arithmetic here keeps generation independent of floating point.
func numericLiteral(decl, sql string) (string, bool) {
	if literal, cast, ok := strings.Cut(sql, "::"); ok {
		switch cast {
		case "numeric", "integer", "bigint", "smallint":
			sql = literal
		default:
			return "", false
		}
	}
	if text, ok := quotedLiteral(sql); ok {
		sql = text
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
