package helper

import (
	"encoding"
	"errors"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"regexp"
	"strconv"
	"strings"
)

// PrecisionOptions control rounding and separators. Halves round away from zero.
type PrecisionOptions struct {
	Precision               *int
	Separator, Delimiter    *string
	StripInsignificantZeros *bool
	Significant             *bool
}

// CurrencyOptions place the amount at %n and the unit at %u in a format.
type CurrencyOptions struct {
	Unit                   *string
	Format, NegativeFormat string
	PrecisionOptions
}

// PercentageOptions place the number at %n in a format.
type PercentageOptions struct {
	Format string
	PrecisionOptions
}

// HumanOptions can rename units, as in units: {thousand: "K", million: "M"}.
type HumanOptions struct {
	Units  map[string]string
	Format string
	PrecisionOptions
}

// PhoneOptions describe the parts around a phone number.
type PhoneOptions struct {
	CountryCode, Extension Content
	Delimiter              *string
	AreaCode               bool
}

type numberFormat struct {
	separator, delimiter string
	precision            int
	strip, significant   bool
}

func (f numberFormat) with(o PrecisionOptions) (numberFormat, error) {
	override(&f.precision, o.Precision)
	override(&f.separator, o.Separator)
	override(&f.delimiter, o.Delimiter)
	override(&f.strip, o.StripInsignificantZeros)
	override(&f.significant, o.Significant)
	// A template can compute this. Bound the digits a request can ask for.
	if f.precision < 0 || f.precision > 100 {
		return f, errors.New("helper: precision must be between 0 and 100")
	}
	return f, nil
}

func override[T any](dst, src *T) {
	if src != nil {
		*dst = *src
	}
}

// amount is an exact decimal, or the original text when it is not a number.
type amount struct {
	value *big.Rat
	text  string
}

var decimalText = regexp.MustCompile(`^[+-]?([0-9]+(\.[0-9]+)?|\.[0-9]+)$`)

const maxDigits = 1000

func parseNumber(n Number) (amount, bool, error) {
	n, ok, err := storedNumber(n)
	if !ok || err != nil {
		return amount{}, false, err
	}
	text, err := numberText(n)
	if err != nil {
		return amount{}, false, err
	}
	a := amount{text: text}
	if trimmed := strings.TrimSpace(text); decimalText.MatchString(trimmed) {
		if len(trimmed) > maxDigits {
			return amount{}, false, errors.New("helper: number has too many digits")
		}
		a.value, _ = new(big.Rat).SetString(trimmed)
	}
	return a, true, nil
}

// storedNumber follows pointers and unwraps decimal types. It reports false
// when there is no value.
func storedNumber(n Number) (any, bool, error) {
	v := reflect.ValueOf(n)
	for v.Kind() == reflect.Pointer {
		v = v.Elem() // A nil pointer yields the invalid value.
	}
	if !v.IsValid() {
		return nil, false, nil
	}
	switch d := v.Interface().(type) {
	case Valuer:
		stored, err := d.Value()
		if text, ok := stored.([]byte); ok {
			return string(text), true, err
		}
		return stored, stored != nil, err
	case encoding.TextMarshaler:
		text, err := d.MarshalText()
		return string(text), true, err
	case fmt.Stringer:
		return d.String(), true, nil
	default:
		return d, true, nil
	}
}

func numberText(n any) (string, error) {
	v := reflect.ValueOf(n)
	switch k := v.Kind(); {
	case k >= reflect.Int && k <= reflect.Int64:
		return strconv.FormatInt(v.Int(), 10), nil
	case k >= reflect.Uint && k <= reflect.Uint64:
		return strconv.FormatUint(v.Uint(), 10), nil
	case k == reflect.Float32 || k == reflect.Float64:
		// The shortest spelling of 1.005 rounds up, although the stored bits are lower.
		return strconv.FormatFloat(v.Float(), 'f', -1, v.Type().Bits()), nil
	case k == reflect.String:
		return v.String(), nil
	}
	return "", fmt.Errorf("helper: %T is not a number", n)
}

var ten = big.NewInt(10)

func power(n int) *big.Rat {
	p := new(big.Rat).SetInt(new(big.Int).Exp(ten, big.NewInt(int64(max(n, -n))), nil))
	if n < 0 {
		p.Inv(p)
	}
	return p
}

// digits counts the digits before the decimal point. It is zero or negative
// for a fraction with leading zeros.
func digits(r *big.Rat) int {
	if r.Sign() == 0 {
		return 1
	}
	abs := new(big.Rat).Abs(r)
	n := len(abs.Num().String()) - len(abs.Denom().String())
	for abs.Cmp(power(n)) >= 0 {
		n++
	}
	for abs.Cmp(power(n-1)) < 0 {
		n--
	}
	return n
}

func round(r *big.Rat, places int) *big.Rat {
	scaled := new(big.Rat).Mul(new(big.Rat).Abs(r), power(places))
	scaled.Add(scaled, big.NewRat(1, 2))
	whole := new(big.Int).Quo(scaled.Num(), scaled.Denom())
	out := new(big.Rat).Mul(new(big.Rat).SetInt(whole), power(-places))
	if r.Sign() < 0 {
		out.Neg(out)
	}
	return out
}

func (f numberFormat) places(r *big.Rat) int {
	if f.significant && f.precision > 0 {
		return f.precision - digits(r)
	}
	return f.precision
}

func (f numberFormat) format(r *big.Rat) string {
	rounded := round(r, f.places(r))
	text := f.delimit(rounded.FloatString(max(0, f.places(rounded))))
	if f.strip && f.separator != "" {
		if i := strings.LastIndex(text, f.separator); i >= 0 {
			text = strings.TrimSuffix(text[:i+len(f.separator)]+strings.TrimRight(text[i+len(f.separator):], "0"), f.separator)
		}
	}
	return text
}

func (f numberFormat) delimit(text string) string {
	whole, fraction, decimal := strings.Cut(text, ".")
	sign := ""
	if strings.HasPrefix(whole, "-") || strings.HasPrefix(whole, "+") {
		sign, whole = whole[:1], whole[1:]
	}
	var out strings.Builder
	out.WriteString(sign)
	for i, digit := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			out.WriteString(f.delimiter)
		}
		out.WriteRune(digit)
	}
	if decimal {
		out.WriteString(f.separator + fraction)
	}
	return out.String()
}

func fill(format, number, unit string) string {
	return strings.ReplaceAll(strings.ReplaceAll(format, "%n", number), "%u", unit)
}

// NumberToCurrency writes an amount such as $1,234.50. Text that is not a
// number is shown as it is, next to the unit.
func (Base) NumberToCurrency(n Number, options ...CurrencyOptions) (string, error) {
	o := first(options)
	f, err := numberFormat{separator: ".", delimiter: ",", precision: 2}.with(o.PrecisionOptions)
	if err != nil {
		return "", err
	}
	a, ok, err := parseNumber(n)
	if !ok || err != nil {
		return "", err
	}
	unit := "$"
	override(&unit, o.Unit)
	format, negative := "%u%n", "-%u%n"
	if o.Format != "" {
		format, negative = o.Format, "-"+o.Format
	}
	if o.NegativeFormat != "" {
		negative = o.NegativeFormat
	}
	if a.value == nil {
		text, minus := strings.CutPrefix(strings.TrimSpace(a.text), "-")
		if minus {
			format = negative
		}
		return fill(format, text, unit), nil
	}
	// An amount that rounds to zero has no sign. Rails also drops the sign from
	// some small amounts it shows with significant digits.
	if round(a.value, f.places(a.value)).Sign() < 0 {
		format = negative
	}
	return fill(format, f.format(new(big.Rat).Abs(a.value)), unit), nil
}

// NumberWithPrecision rounds to three decimal places by default.
func (Base) NumberWithPrecision(n Number, options ...PrecisionOptions) (string, error) {
	return rounded(n, numberFormat{separator: ".", precision: 3}, first(options))
}

// NumberToPercentage writes a number such as 12.500%.
func (Base) NumberToPercentage(n Number, options ...PercentageOptions) (string, error) {
	o := first(options)
	a, ok, err := parseNumber(n)
	if !ok || err != nil {
		return "", err
	}
	number, err := rounded(a.plain(), numberFormat{separator: ".", precision: 3}, o.PrecisionOptions)
	if o.Format == "" {
		o.Format = "%n%"
	}
	return strings.ReplaceAll(o.Format, "%n", number), err
}

func (a amount) plain() string { return a.text }

func rounded(n Number, f numberFormat, o PrecisionOptions) (string, error) {
	f, err := f.with(o)
	if err != nil {
		return "", err
	}
	a, ok, err := parseNumber(n)
	if !ok || err != nil {
		return "", err
	}
	if a.value == nil {
		return a.text, nil
	}
	return f.format(a.value), nil
}

// DelimiterOptions choose the marks between groups and before decimals.
type DelimiterOptions struct{ Delimiter, Separator *string }

// NumberWithDelimiter groups digits, as in 1,234,567.
func (Base) NumberWithDelimiter(n Number, options ...DelimiterOptions) (string, error) {
	o := first(options)
	f := numberFormat{separator: ".", delimiter: ","}
	override(&f.separator, o.Separator)
	override(&f.delimiter, o.Delimiter)
	a, ok, err := parseNumber(n)
	if !ok || err != nil {
		return "", err
	}
	if a.value == nil {
		return a.text, nil
	}
	return f.delimit(strings.TrimSpace(a.text)), nil
}

var storageUnits = []string{"Bytes", "KB", "MB", "GB", "TB", "PB", "EB", "ZB"}

// NumberToHumanSize writes a byte count such as 1.21 GB. One KB is 1024 bytes.
func (Base) NumberToHumanSize(n Number, options ...PrecisionOptions) (string, error) {
	f, err := numberFormat{separator: ".", precision: 3, significant: true, strip: true}.with(first(options))
	if err != nil {
		return "", err
	}
	a, ok, err := parseNumber(n)
	if !ok || err != nil {
		return "", err
	}
	if a.value == nil {
		return a.text, nil
	}
	size, _ := a.value.Float64()
	if math.IsInf(size, 0) {
		return "", errors.New("helper: size is too large")
	}
	if whole := math.Trunc(size); math.Abs(whole) < 1024 {
		unit := "Bytes"
		if whole == 1 {
			unit = "Byte"
		}
		return strconv.FormatInt(int64(whole), 10) + " " + unit, nil
	}
	exponent := min(int(math.Log(math.Abs(size))/math.Log(1024)), len(storageUnits)-1)
	return f.format(shortest(size/math.Pow(1024, float64(exponent)))) + " " + storageUnits[exponent], nil
}

func shortest(f float64) *big.Rat {
	r, _ := new(big.Rat).SetString(strconv.FormatFloat(f, 'f', -1, 64))
	return r
}

var humanUnits = []struct {
	name, label string
	exponent    int
}{
	{"quadrillion", "Quadrillion", 15}, {"trillion", "Trillion", 12}, {"billion", "Billion", 9}, {"million", "Million", 6}, {"thousand", "Thousand", 3},
	{"hundred", "", 2}, {"ten", "", 1}, {"unit", "", 0},
	{"deci", "", -1}, {"centi", "", -2}, {"mili", "", -3}, {"micro", "", -6}, {"nano", "", -9}, {"pico", "", -12}, {"femto", "", -15},
}

// NumberToHuman writes a rounded number in words, such as 1.23 Million.
func (Base) NumberToHuman(n Number, options ...HumanOptions) (string, error) {
	o := first(options)
	f, err := numberFormat{separator: ".", precision: 3, significant: true, strip: true}.with(o.PrecisionOptions)
	if err != nil {
		return "", err
	}
	a, ok, err := parseNumber(n)
	if !ok || err != nil {
		return "", err
	}
	if a.value == nil {
		return a.text, nil
	}
	value := round(a.value, f.places(a.value))
	magnitude := 0
	if value.Sign() != 0 {
		magnitude = digits(value) - 1
	}
	exponent, label, known := 0, o.Units["unit"], 0
	found := false
	for _, unit := range humanUnits {
		text, custom := o.Units[unit.name]
		if custom {
			known++
		}
		if o.Units == nil {
			text, custom = unit.label, unit.label != "" || unit.exponent == 0
		}
		if custom && !found && magnitude >= unit.exponent {
			exponent, label, found = unit.exponent, text, true
		}
	}
	if known != len(o.Units) {
		return "", errors.New("helper: unknown name in units")
	}
	if o.Format == "" {
		o.Format = "%n %u"
	}
	number := f.format(new(big.Rat).Mul(value, power(-exponent)))
	return strings.TrimSpace(fill(o.Format, number, label)), nil
}

var (
	phoneWithArea = regexp.MustCompile(`([0-9]{1,3})([0-9]{3})([0-9]{4}$)`)
	phonePlain    = regexp.MustCompile(`([0-9]{0,3})([0-9]{3})([0-9]{4})$`)
)

// NumberToPhone writes digits as a North American number, such as 123-555-1234.
func (Base) NumberToPhone(n Number, options ...PhoneOptions) (string, error) {
	o := first(options)
	a, ok, err := parseNumber(n)
	if !ok || err != nil {
		return "", err
	}
	delimiter := "-"
	override(&delimiter, o.Delimiter)
	number := strings.TrimSpace(a.text)
	pattern := phonePlain
	if o.AreaCode {
		pattern = phoneWithArea
	}
	if m := pattern.FindStringSubmatchIndex(number); m != nil {
		area, middle, last := number[m[2]:m[3]], number[m[4]:m[5]], number[m[6]:m[7]]
		switch {
		case o.AreaCode:
			area = "(" + area + ") "
		case area != "":
			area += delimiter
		}
		number = number[:m[0]] + area + middle + delimiter + last
	}
	if code := phonePart(o.CountryCode); code != "" {
		number = "+" + code + delimiter + number
	}
	if extension := phonePart(o.Extension); extension != "" {
		number += " x " + extension
	}
	return number, nil
}

func phonePart(v Content) string {
	return strings.TrimSpace(Text(v))
}
