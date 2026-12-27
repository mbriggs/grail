package model

import (
	"cmp"
	"regexp"
	"slices"
	"unicode/utf8"
)

// Check adds an issue with your own code unless ok, for a condition that the rules
// below don't cover, such as one from the database. Like them, it adds nothing to a
// field that already has an issue, so that a blank name isn't also too short. The
// earlier issue still refuses the value.
func (e *Errors[T]) Check(field Attribute[T], ok bool, code, message string) {
	if !ok && !e.Has(field) {
		e.AddCode(field, code, message)
	}
}

// MaxLength adds "too_long" for more characters than most. It counts Unicode code
// points, as varchar(n) does in PostgreSQL, so an accent typed separately counts too. Like the
// rules below, it adds nothing to a field that already has an issue.
func (e *Errors[T]) MaxLength(field TypedField[T, string], value string, most int, message string) {
	e.Check(field, utf8.RuneCountInString(value) <= most, "too_long", message)
}

// MinLength adds "too_short" for fewer characters than least, counted as MaxLength does.
func (e *Errors[T]) MinLength(field TypedField[T, string], value string, least int, message string) {
	e.Check(field, utf8.RuneCountInString(value) >= least, "too_short", message)
}

// Match adds "invalid" unless the pattern matches. A pattern without \A and \z also
// accepts text that only contains a match.
func (e *Errors[T]) Match(field TypedField[T, string], value string, pattern *regexp.Regexp, message string) {
	e.Check(field, pattern.MatchString(value), "invalid", message)
}

// OneOf adds "not_allowed" for a value that isn't in the list. Blank text isn't either,
// unless the list has it.
func (e *Errors[T]) OneOf[V comparable](field Attribute[T], value V, allowed []V, message string) {
	e.Check(field, slices.Contains(allowed, value), "not_allowed", message)
}

// Between adds "out_of_range" for a value below low or above high. NaN is out of
// every range.
func (e *Errors[T]) Between[V cmp.Ordered](field Attribute[T], value, low, high V, message string) {
	e.Check(field, low <= value && value <= high, "out_of_range", message)
}

// Value is what p points to, or the zero value for nil. Use it where a missing value
// and a zero one mean the same.
func Value[V any](p *V) V {
	if p == nil {
		var zero V
		return zero
	}
	return *p
}

// Optional is nil for "", to save an empty text as NULL. It doesn't trim.
func Optional[S ~string](text S) *S {
	if text == "" {
		return nil
	}
	return &text
}
