package model

import (
	"regexp"
	"strings"
)

// UUIDPattern is the HTML pattern for an entire UUID control value.
const UUIDPattern = `[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}`

var (
	decimal = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)
	uuid    = regexp.MustCompile("^" + UUIDPattern + "$")
)

// Decimal converts a plain signed decimal to canonical text without
// floating-point conversion. It accepts up to 1000 bytes. Exponents,
// non-finite values and incomplete fractions are invalid.
func Decimal(s string) (string, bool) {
	if len(s) > 1000 || !decimal.MatchString(s) {
		return "", false
	}
	unsigned, negative := strings.CutPrefix(s, "-")
	whole, fraction, _ := strings.Cut(unsigned, ".")
	whole = strings.TrimLeft(whole, "0")
	if whole == "" {
		whole = "0"
	}
	if fraction = strings.TrimRight(fraction, "0"); fraction != "" {
		whole += "." + fraction
	}
	if negative && whole != "0" {
		whole = "-" + whole
	}
	return whole, true
}

// UUID converts an 8-4-4-4-12 hexadecimal UUID to lower case.
func UUID(s string) (string, bool) {
	if len(s) != 36 || !uuid.MatchString(s) {
		return "", false
	}
	return strings.ToLower(s), true
}
