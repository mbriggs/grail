package calendar

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	errFraction = errors.New("calendar: only the last nonzero unit can be fractional")
	errSyntax   = errors.New("calendar: invalid ISO 8601 duration")
	component   = regexp.MustCompile(`^(-?[0-9]+(?:[.,][0-9]+)?)([YMWDHS])`)
)

// ParseISO8601 parses a duration with up to nine fractional digits. Like
// Rails, it accepts a leading sign and independently signed components.
// In a date part M means months. After T it means minutes.
func ParseISO8601(s string) (Duration, error) {
	negative := strings.HasPrefix(s, "-")
	if negative || strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	s, ok := strings.CutPrefix(s, "P")
	if !ok || s == "" {
		return Duration{}, errSyntax
	}
	var d Duration
	var clock, fraction, week, date bool
	for s != "" {
		if !clock && s[0] == 'T' {
			clock = true
			s = s[1:]
			if s == "" {
				return Duration{}, errSyntax
			}
		}
		m := component.FindStringSubmatch(s)
		if m == nil {
			return Duration{}, errSyntax
		}
		s = s[len(m[0]):]
		var unit string
		for _, u := range units {
			if u.code == m[2][0] && u.clock == clock {
				unit = u.name
				break
			}
		}
		if unit == "" {
			return Duration{}, errSyntax
		}
		if unit == "weeks" {
			week = true
		} else if !clock {
			date = true
		}
		if week && date {
			return Duration{}, errors.New("calendar: mixed week and other date units")
		}
		n, err := parseDecimal(strings.Replace(m[1], ",", ".", 1), negative)
		if err != nil {
			return Duration{}, err
		}
		if fraction && n != 0 {
			return Duration{}, errFraction
		}
		fraction = fraction || n%scale != 0
		if err := d.appendPart(part{unit, n}); err != nil {
			return Duration{}, err
		}
	}
	d.trimZeros()
	return d, nil
}

// Parse a signed decimal directly into billionths. Applying the leading
// sign before ParseInt also handles the most negative time.Duration.
func parseDecimal(s string, negate bool) (int64, error) {
	s, negative := strings.CutPrefix(s, "-")
	whole, fraction, point := strings.Cut(s, ".")
	if whole == "" || (point && fraction == "") {
		return 0, errSyntax
	}
	fraction = strings.TrimRight(fraction, "0")
	if len(fraction) > 9 {
		return 0, errors.New("calendar: duration exceeds nine decimal places")
	}
	digits := strings.TrimLeft(whole, "0") + fraction + strings.Repeat("0", 9-len(fraction))
	if negative != negate {
		digits = "-" + digits
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return 0, errSyntax
	}
	return n, nil
}

// ISO8601 formats in standard unit order. Use JSON to preserve the
// application order of a composed duration.
func (d Duration) ISO8601() (string, error) { return d.formatISO(-1) }

// ISO8601Precision rounds the seconds component to 0 through 9 decimal
// places, breaking ties toward the even digit.
func (d Duration) ISO8601Precision(places int) (string, error) {
	if places < 0 || places > 9 {
		return "", errors.New("calendar: precision must be 0 through 9")
	}
	return d.formatISO(places)
}

func (d Duration) formatISO(places int) (string, error) {
	if d.overflow {
		return "", errors.New("calendar: duration overflow")
	}
	amounts := make(map[string]int64, len(d.parts))
	for _, p := range d.parts {
		if err := p.validate(); err != nil {
			return "", err
		}
		amounts[p.unit] = p.amount
	}
	if amounts["years"] != 0 || amounts["months"] != 0 || amounts["days"] != 0 {
		amounts["days"] += 7 * amounts["weeks"]
		delete(amounts, "weeks")
		if err := (part{"days", amounts["days"]}).validate(); err != nil {
			return "", err
		}
	}
	var out strings.Builder
	out.WriteString("P")
	var clock, fraction bool
	for _, u := range units {
		n := amounts[u.name]
		if n == 0 {
			continue
		}
		if fraction {
			return "", errFraction
		}
		fraction = n%scale != 0
		if u.clock && !clock {
			out.WriteByte('T')
			clock = true
		}
		precision := -1
		if u.code == 'S' {
			precision = places
		}
		number := decimal(n, precision)
		if precision >= 0 {
			// Rounding the largest representable interval up to a whole
			// second can put it outside the time.Duration range.
			if _, err := parseDecimal(number, false); err != nil {
				return "", errors.New("calendar: rounded seconds out of range")
			}
		}
		out.WriteString(number)
		out.WriteByte(u.code)
	}
	if out.Len() == 1 {
		return "PT0S", nil
	}
	return out.String(), nil
}

func decimal(n int64, places int) string {
	sign := ""
	whole, frac := n/scale, n%scale
	if n < 0 {
		sign = "-"
		whole = -whole
		frac = -frac
	}
	if places >= 0 {
		divisor := int64(1)
		for i := places; i < 9; i++ {
			divisor *= 10
		}
		digits, remainder := frac/divisor, frac%divisor
		odd := digits%2 != 0
		if places == 0 {
			odd = whole%2 != 0
		}
		if 2*remainder > divisor || (2*remainder == divisor && odd) {
			digits++
		}
		frac = digits * divisor
		if frac == scale {
			whole++
			frac = 0
		}
	}
	result := sign + strconv.FormatInt(whole, 10)
	if places == 0 || (places < 0 && frac == 0) {
		return result
	}
	tail := fmt.Sprintf("%09d", frac)
	if places < 0 {
		tail = strings.TrimRight(tail, "0")
	} else {
		tail = tail[:places]
	}
	return result + "." + tail
}
