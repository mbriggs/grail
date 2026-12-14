package recordgen

import (
	"fmt"
	"math"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

var intervalType = regexp.MustCompile(`^interval(?: (year|month|year to month|day|hour|day to hour|minute|hour to minute|day to minute)|(?: (?:day to |hour to |minute to )?second)?(?:\(([0-6])\))?)$`)

// PostgreSQL's least significant field controls truncation. Larger
// fields survive even when not named, including days in INTERVAL HOUR.
func intervalLiteral(decl, value string) (string, bool) {
	fields := intervalType.FindStringSubmatch(decl)
	var v pgtype.Interval
	if fields == nil || v.Scan(value) != nil {
		return "", false
	}
	switch fields[1] {
	case "year":
		v.Months -= v.Months % 12
		fallthrough
	case "month", "year to month":
		v.Days = 0
		fallthrough
	case "day":
		v.Microseconds = 0
	case "hour", "day to hour":
		v.Microseconds -= v.Microseconds % time.Hour.Microseconds()
	case "minute", "hour to minute", "day to minute":
		v.Microseconds -= v.Microseconds % time.Minute.Microseconds()
	default:
		rounded, ok := roundMicros(v.Microseconds, precisionUnit(fields[2]).Microseconds())
		if !ok {
			return "", false
		}
		v.Microseconds = rounded
	}
	return fmt.Sprintf("%#v", v), true
}

// An interval's elapsed component can exceed time.Duration. Round ties
// away from zero without overflowing at either end of int64.
func roundMicros(value, unit int64) (int64, bool) {
	remainder := value % unit
	whole := value - remainder
	if 2*remainder >= unit {
		if whole > math.MaxInt64-unit {
			return 0, false
		}
		return whole + unit, true
	}
	if 2*remainder <= -unit {
		if whole < math.MinInt64+unit {
			return 0, false
		}
		return whole - unit, true
	}
	return whole, true
}
