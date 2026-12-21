package web

import (
	"net/url"

	"github.com/mbriggs/grail/model"
)

// Tests exercise scalar parsing and markup independently of record reflection.
type FormHelpers = formHelpers

func Text[T any](f *Form[T], col model.TypedField[T, string], label, initial string) string {
	return text(f, col, label, initial)
}
func Integer[T any, V int | int16 | int32 | int64](f *Form[T], col model.TypedField[T, V], label string, initial V) V {
	return integer(f, col, label, initial)
}
func NewForm[T any](scope string, paths Paths, id int64, values url.Values) Form[T] {
	return newForm[T](scope, paths, id, values)
}
