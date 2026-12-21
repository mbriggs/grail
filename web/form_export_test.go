package web

import (
	"net/http"
	"net/url"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
)

// Tests exercise scalar parsing and markup independently of record reflection.
type FormHelpers = formHelpers

// Bind restricts controls to the selection. Pass nil for display or a
// request parsed by FormProtection for submission. Valid rejects files under
// bound scalar names, even when a text part has the same name.
func Bind[T any](selection params.Selection[T], paths Paths, id int64, r *http.Request) Form[T] {
	target := paths.Form(id)
	f := Form[T]{FormTarget: target, scope: selection.Root(), submitted: formValues(r)}
	if r != nil && r.MultipartForm != nil && len(r.MultipartForm.File) != 0 {
		f.files = r.MultipartForm.File
	}
	f.denied = selection.Err() != nil
	f.key = selection.Key
	return f
}

func Text[T any](f *Form[T], col model.TypedField[T, string], label, initial string) string {
	return text(f, col, label, initial)
}
func Integer[T any, V int | int16 | int32 | int64](f *Form[T], col model.TypedField[T, V], label string, initial V) V {
	return integer(f, col, label, initial)
}
func NewForm[T any](scope string, paths Paths, id int64, values url.Values) Form[T] {
	return newForm[T](scope, paths, id, values)
}
func Checkbox[T any](f *Form[T], col model.TypedField[T, bool], label string, initial bool) bool {
	return checkbox(f, col, label, initial)
}
