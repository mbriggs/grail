// Package calendar applies ordered calendar and elapsed intervals to time.Time.
package calendar

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Duration keeps units in order. Its zero value leaves a time unchanged.
// Use time.Duration directly when every component measures elapsed time.
type Duration struct {
	parts    []part
	overflow bool
}

// Active Support uses the mean Gregorian year (365.2425 days) and
// one twelfth of that year for conversions without a starting date.
type unit struct {
	name    string
	code    byte
	clock   bool
	seconds int64
}

var units = [...]unit{
	{"years", 'Y', false, 31556952},
	{"months", 'M', false, 2629746},
	{"weeks", 'W', false, 604800},
	{"days", 'D', false, 86400},
	{"hours", 'H', true, 3600},
	{"minutes", 'M', true, 60},
	{"nanoseconds", 'S', true, 1},
}

func (p part) definition() unit {
	for _, u := range units {
		if u.name == p.unit {
			return u
		}
	}
	return unit{}
}

// Each amount is in billionths of its unit. The final unit is seconds,
// represented directly by the existing nanoseconds wire field.
const scale int64 = 1_000_000_000

type part struct {
	unit   string
	amount int64
}

type wirePart struct {
	Unit   string         `json:"unit"`
	Amount jsontext.Value `json:"amount"`
}

func single(unit string, n int64) Duration {
	if n == 0 {
		return Duration{}
	}
	if unit != "nanoseconds" {
		if n > math.MaxInt64/scale || n < math.MinInt64/scale {
			return Duration{overflow: true}
		}
		n *= scale
	}
	return Duration{parts: []part{{unit, n}}}
}

func Years(n int) Duration   { return single("years", int64(n)) }
func Months(n int) Duration  { return single("months", int64(n)) }
func Weeks(n int) Duration   { return single("weeks", int64(n)) }
func Days(n int) Duration    { return single("days", int64(n)) }
func Hours(n int) Duration   { return single("hours", int64(n)) }
func Minutes(n int) Duration { return single("minutes", int64(n)) }

// Elapsed retains nanosecond precision, including sub-second intervals.
func Elapsed(d time.Duration) Duration { return single("nanoseconds", int64(d)) }

// Add combines like units at their first position. For example, two months
// advance January 31 to March 31 without an intermediate February clamp.
func (d Duration) Add(other Duration) Duration { return d.combine(other, false) }

// Sub subtracts like units at their first position and appends new units
// in the order they appear in other.
func (d Duration) Sub(other Duration) Duration { return d.combine(other, true) }

// Neg reverses each sign without reversing the order of the steps.
func (d Duration) Neg() Duration { return d.Scale(-1) }

// Scale multiplies each component by factor, preserving step order.
// Months(1).Scale(2) advances January 31 to March 31 in one step.
func (d Duration) Scale(factor int64) Duration {
	if d.overflow || factor == 1 {
		return d
	}
	if factor == 0 {
		return Duration{}
	}
	parts := slices.Clone(d.parts)
	for i, p := range parts {
		product := p.amount * factor
		// MinInt64 / -1 wraps, so division alone misses this overflow.
		if (factor == -1 && p.amount == math.MinInt64) || product/factor != p.amount {
			return Duration{overflow: true}
		}
		parts[i].amount = product
	}
	return Duration{parts: parts}
}

// Subtract directly so MinInt64 - MinInt64 can cancel even though the
// positive magnitude of either operand cannot fit in an int64.
func combineAmount(a, b int64, subtract bool) (int64, bool) {
	if subtract {
		return a - b, (b > 0 && a < math.MinInt64+b) || (b < 0 && a > math.MaxInt64+b)
	}
	return a + b, (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b)
}

func (d Duration) combine(other Duration, subtract bool) Duration {
	if d.overflow || other.overflow {
		return Duration{overflow: true}
	}
	if !subtract && len(d.parts) == 0 {
		return other
	}
	if len(other.parts) == 0 {
		return d
	}
	parts := slices.Clone(d.parts)
	for _, p := range other.parts {
		i := slices.IndexFunc(parts, func(old part) bool { return old.unit == p.unit })
		var n int64
		if i >= 0 {
			n = parts[i].amount
		}
		amount, overflow := combineAmount(n, p.amount, subtract)
		if overflow {
			return Duration{overflow: true}
		}
		switch {
		case i < 0:
			parts = append(parts, part{p.unit, amount})
		case amount == 0:
			parts = slices.Delete(parts, i, i+1)
		default:
			parts[i].amount = amount
		}
	}
	return fromParts(parts)
}

// Keep an empty duration identical to the Go zero value for JSON omitzero.
func fromParts(parts []part) Duration {
	if len(parts) == 0 {
		return Duration{}
	}
	return Duration{parts: parts}
}

// Limit each date component to the span of the four-digit civil calendar.
// Validate before narrowing to int or multiplying a clock unit.
func (p part) validate() error {
	var limit int64
	switch p.unit {
	case "years":
		limit = 9999
	case "months":
		limit = 12*10000 - 1
	case "weeks":
		limit = 3652425 / 7
	case "days":
		limit = 3652425
	case "hours", "minutes":
		limit = math.MaxInt64 / p.definition().seconds
	case "nanoseconds":
		return nil
	default:
		return errors.New("calendar: unknown duration unit")
	}
	if p.calendar() {
		limit *= scale
	}
	if p.amount < -limit || p.amount > limit {
		return fmt.Errorf("calendar: %s out of range", p.unit)
	}
	return nil
}

// MarshalJSON preserves unit order in an array even if storage reorders object keys.
func (d Duration) MarshalJSON() ([]byte, error) {
	if d.overflow {
		return nil, errors.New("calendar: duration overflow")
	}
	if len(d.parts) == 0 {
		return []byte("[]"), nil
	}
	wire := make([]wirePart, len(d.parts))
	for i, p := range d.parts {
		if err := p.validate(); err != nil {
			return nil, err
		}
		var amount string
		if p.unit == "nanoseconds" {
			amount = strconv.FormatInt(p.amount, 10)
		} else {
			amount = decimal(p.amount, -1)
		}
		wire[i] = wirePart{p.unit, jsontext.Value(amount)}
	}
	return json.Marshal(wire)
}

func (d *Duration) UnmarshalJSON(data []byte) error {
	var parts []wirePart
	if err := json.Unmarshal(data, &parts); err != nil {
		return err
	}
	if parts == nil || len(parts) > len(units) {
		return errors.New("calendar: invalid duration")
	}
	var result Duration
	for _, v := range parts {
		if v.Amount == nil {
			return errors.New("calendar: missing duration amount")
		}
		places := int64(9)
		if v.Unit == "nanoseconds" {
			places = 0
		}
		n, err := parseDecimal(string(v.Amount), places, false)
		if err != nil {
			return errors.New("calendar: invalid duration amount")
		}
		if err := result.appendPart(part{v.Unit, n}); err != nil {
			return err
		}
	}
	result.trimZeros()
	*d = result
	return nil
}

// JSON and the ISO component pattern already validate number syntax. Scale
// the digits directly so that neither a float conversion nor a large power
// of ten can lose precision or allocate memory proportional to an exponent.
func parseDecimal(s string, places int64, negate bool) (int64, error) {
	s, negative := strings.CutPrefix(s, "-")
	if s == "" || s[0] < '0' || s[0] > '9' {
		return 0, errSyntax
	}
	var exponent string
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		s, exponent = s[:i], s[i+1:]
	}
	whole, fraction, _ := strings.Cut(s, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return 0, nil
	}
	if exponent != "" {
		shift, err := strconv.ParseInt(exponent, 10, 32)
		if err != nil {
			return 0, errSyntax
		}
		places += shift
	}
	significant := strings.TrimRight(digits, "0")
	zeros := places - int64(len(fraction)) + int64(len(digits)-len(significant))
	if zeros < 0 {
		return 0, errors.New("calendar: duration exceeds supported precision")
	}
	if zeros+int64(len(significant)) > 19 {
		return 0, errSyntax
	}
	digits = significant + strings.Repeat("0", int(zeros))
	if negative != negate {
		digits = "-" + digits
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return 0, errSyntax
	}
	return n, nil
}

// Both decoders accept one value per unit, including explicit zeros.
func (d *Duration) appendPart(p part) error {
	if err := p.validate(); err != nil {
		return err
	}
	for _, old := range d.parts {
		if old.unit == p.unit {
			return errors.New("calendar: duplicate duration unit")
		}
	}
	d.parts = append(d.parts, p)
	return nil
}

func (d *Duration) trimZeros() {
	*d = fromParts(slices.DeleteFunc(d.parts, func(p part) bool { return p.amount == 0 }))
}

// Since applies each part in order. Calendar steps resolve in the local
// zone before the next step. Hours, minutes and elapsed time use the timeline.
func (d Duration) Since(t time.Time) (time.Time, error) { return d.apply(t, 1, false) }

// Ago reverses the sign of each part while retaining the order.
func (d Duration) Ago(t time.Time) (time.Time, error) { return d.apply(t, -1, false) }

// Shift applies a mixed duration on the wall clock and resolves the zone
// once, as in Rails TimeWithZone + duration. Pure clock intervals still
// measure elapsed time.
func (d Duration) Shift(t time.Time) (time.Time, error) { return d.apply(t, 1, true) }

// ShiftBack applies the same wall-clock rules as Shift with reversed signs.
func (d Duration) ShiftBack(t time.Time) (time.Time, error) { return d.apply(t, -1, true) }

func (d Duration) apply(t time.Time, sign int64, group bool) (time.Time, error) {
	if d.overflow {
		return time.Time{}, errors.New("calendar: duration overflow")
	}
	original := t
	group = group && slices.ContainsFunc(d.parts, part.calendar)
	if group {
		t = wall(t)
	}
	for i, p := range d.parts {
		if err := p.validate(); err != nil {
			return time.Time{}, err
		}
		switch {
		case p.calendar():
			target := p.advance(wall(t), sign*p.amount)
			t = resolve(target, t)
		case sign < 0 && p.amount == math.MinInt64:
			t = t.Add(math.MaxInt64).Add(1)
		default:
			t = t.Add(time.Duration(sign * p.amount * p.definition().seconds))
		}
		// A final gap can move the local result into the next year.
		if group && i == len(d.parts)-1 {
			t = resolve(t, original)
		}
		if year := t.Year(); year < 0 || year > 9999 {
			return time.Time{}, errors.New("calendar: result outside years 0000 through 9999")
		}
	}
	return t, nil
}

func (p part) calendar() bool {
	return !p.definition().clock
}

// t holds local clock fields in UTC so month-end adjustment happens before
// any gap or overlap is resolved.
func (p part) advance(t time.Time, n int64) time.Time {
	switch p.unit {
	case "weeks", "days":
		if p.unit == "weeks" {
			n *= 7
		}
		// One billionth of a civil day is exactly 86,400 nanoseconds.
		return t.AddDate(0, 0, int(n/scale)).Add(time.Duration(n%scale) * 86400)
	case "years":
		n *= 12
	}
	// Date#>> floors the month index, including negative fractions.
	months := n / scale
	if n%scale < 0 {
		months--
	}
	y, m, day := t.Date()
	last := time.Date(y, m+time.Month(months)+1, 0, 0, 0, 0, 0, time.UTC)
	return time.Date(last.Year(), last.Month(), min(day, last.Day()), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
}
