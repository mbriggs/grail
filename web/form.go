package web

import (
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/internal/formkey"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
)

type Field struct {
	ID, Name, Label, Value, Error, Kind string
	column, parseCode, parseError       string
	Checked                             bool
}

func (f *Field) reject(code, message string) {
	f.parseCode, f.parseError, f.Error = code, message, message
}

// FormTarget pairs a resource's identity with its local write URL.
// Embed it in custom editors to use FormFor without binding fields.
type FormTarget struct {
	Action string
	ID     int64
}

// Form targets the collection for a new record (id == 0) or a member for edits.
func (p Paths) Form(id int64) FormTarget {
	if id == 0 {
		return FormTarget{Action: string(p)}
	}
	return FormTarget{ID: id, Action: p.Show(id)}
}

// EditorPath returns the resource's new or edit URL, preserving the action's
// query and fragment. An invalid local action returns an empty string.
func (f FormTarget) EditorPath() string {
	if !LocalPath(f.Action) {
		return ""
	}
	path, tail := f.Action, ""
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path, tail = path[:i], path[i:]
	}
	path = strings.TrimSuffix(path, "/")
	if f.ID == 0 {
		return newPath(path) + tail
	}
	return editPath(path) + tail
}

// Form retains raw values independently of the model's parsed input.
// A nil submission displays defaults. Only explicitly bound fields are read.
// Valid rejects repeated scalars, nested or component keys, invalid UTF-8
// and NUL in those fields.
type Form[T any] struct {
	key        func(model.Attribute[T]) (string, bool)
	submitted  url.Values
	files      map[string][]*multipart.FileHeader
	input      model.Errors[T]
	validation model.Errors[T]
	scope      string
	Fields     []Field
	Summary    []string
	Issues     []model.Issue
	FormTarget
	Version int64 // Optimistic lock value for versioned edit forms.
	Stale   bool  // AfterSave rejected this edit because the record changed.
	partial bool
	denied  bool
}

// Method is the intended submission method before HTML method override.
func (f FormTarget) Method() string {
	if f.ID != 0 {
		return "PATCH"
	}
	return "POST"
}

func (f FormTarget) formTarget() FormTarget { return f }

// NewForm binds standalone controls to prepared text values. Use Bind for HTTP submissions.
func NewForm[T any](scope string, paths Paths, id int64, values url.Values) Form[T] {
	return Form[T]{FormTarget: paths.Form(id), scope: scope, submitted: values}
}

// Bind restricts controls to the selection. Pass nil for display or a
// request parsed by FormProtection for submission. Valid rejects files under
// bound scalar names, even when a text part has the same name.
func Bind[T any](selection params.Selection[T], paths Paths, id int64, r *http.Request) Form[T] {
	return bindTarget(selection, paths.Form(id), r)
}

// TextValues returns the parsed form body and rejects file parts at scope
// or below it. Use this before parsing indexed fields. Other form scopes can
// still contain uploads. Pass nil for initial display.
func TextValues(r *http.Request, scope string) (url.Values, error) {
	if r != nil && r.MultipartForm != nil {
		for name := range r.MultipartForm.File {
			if name == scope || strings.HasPrefix(name, scope+"[") {
				return nil, params.ErrIndexed
			}
		}
	}
	return formValues(r), nil
}

func formValues(r *http.Request) url.Values {
	var values url.Values
	if r != nil {
		values = r.PostForm
		if r.MultipartForm != nil && r.MultipartForm.Value != nil {
			values = r.MultipartForm.Value
		}
		if values == nil {
			values = url.Values{}
		}
	}
	return values
}

func bindTarget[T any](selection params.Selection[T], target FormTarget, r *http.Request) Form[T] {
	f := Form[T]{FormTarget: target, scope: selection.Root(), submitted: formValues(r)}
	if r != nil && r.MultipartForm != nil && len(r.MultipartForm.File) != 0 {
		f.files = r.MultipartForm.File
	}
	f.denied = selection.Err() != nil
	f.key = selection.Key
	return f
}

func (f *Form[T]) field(col model.Attribute[T], label, kind, display string) *Field {
	name := col.FieldName(nil)
	var key string
	if f.key != nil {
		var ok bool
		key, ok = f.key(col)
		if !ok {
			f.denied = true
			return nil
		}
	} else {
		key = f.scope + "[" + name + "]"
	}
	f.Fields = append(f.Fields, Field{column: name, Name: key, ID: f.scope + "-" + name, Label: label, Kind: kind, Value: display})
	field := &f.Fields[len(f.Fields)-1]
	if formkey.Alternates(f.scope, f.submitted, nil, name)[name] {
		field.reject("invalid", "Submit a single flat value.")
	}
	return field
}

// Checkbox requires a hidden 0 and accepts a following 1 when checked.
// Like other complete form fields, a missing control invalidates the form.
func Checkbox[T any](f *Form[T], col model.TypedField[T, bool], label string, initial bool) bool {
	field := f.field(col, label, "checkbox", "1")
	if field == nil {
		return false
	}
	field.Checked = initial
	if f.submitted != nil && (!f.partial || f.submitted.Has(field.Name)) {
		var err error
		field.Checked, err = params.Checkbox(f.submitted[field.Name])
		if err != nil {
			field.reject("invalid_checkbox", "Enter a valid checkbox value.")
		}
	}
	return field.Checked
}

func bindField[T any, V string | int | int16 | int32 | int64 | float64 | time.Time](f *Form[T], col model.TypedField[T, V], label, kind, display string, initial V) V {
	field := f.field(col, label, kind, display)
	if field == nil {
		var zero V
		return zero
	}
	value := initial
	if f.submitted != nil && (!f.partial || f.submitted.Has(field.Name)) {
		raw := f.submitted[field.Name]
		if len(raw) == 0 {
			raw = []string{""}
		}
		field.Value = raw[0]
		var err error
		value, err = parseScalar[V](kind, raw)
		if err != nil {
			field.rejectScalar(len(raw))
		}
	}
	return value
}

func parseScalar[V recordScalar](kind string, raw []string) (V, error) {
	if kind == "timestamp" {
		stamp, err := params.Timestamp(raw)
		return any(stamp).(V), err // The control requires time.Time at registration.
	}
	return params.Scalar[V](raw)
}

func (f *Field) rejectScalar(count int) {
	switch {
	case count > 1:
		f.reject("multiple", "Submit only one value.")
	case f.Kind == "date":
		f.reject("invalid_date", "Enter a valid date (YYYY-MM-DD).")
	case f.Kind == "timestamp":
		f.reject("invalid_timestamp", "Enter a UTC date and time (YYYY-MM-DDTHH:MM) or a timestamp with an offset.")
	case f.Kind == "integer":
		f.reject("not_an_integer", "Enter a whole number.")
	default:
		f.reject("invalid", "Enter a valid value.")
	}
	// Browsers erase malformed dates from native date inputs.
	if f.Kind == "date" && f.Value != "" {
		f.Kind = "text"
	}
}

func Text[T any](f *Form[T], col model.TypedField[T, string], label, initial string) string {
	return bindField(f, col, label, "text", initial, initial)
}

// TextArea binds multiline text, including the submitted line endings.
func TextArea[T any](f *Form[T], col model.TypedField[T, string], label, initial string) string {
	return bindField(f, col, label, "textarea", initial, initial)
}

func Email[T any](f *Form[T], col model.TypedField[T, string], label, initial string) string {
	return bindField(f, col, label, "email", initial, initial)
}

// Date displays the initial calendar day in its own location and parses
// a required YYYY-MM-DD as midnight UTC. New forms start blank for zero.
func Date[T any](f *Form[T], col model.TypedField[T, time.Time], label string, initial time.Time) time.Time {
	display := ""
	if f.ID != 0 || !initial.IsZero() {
		display = initial.Format(time.DateOnly)
	}
	return bindField(f, col, label, "date", display, initial)
}

const localTimestamp = "2006-01-02T15:04:05.999999999"

// Timestamp binds a date and time in UTC. Include the zone in the label.
func Timestamp[T any](f *Form[T], col model.TypedField[T, time.Time], label string, initial time.Time) time.Time {
	display := ""
	if f.ID != 0 || !initial.IsZero() {
		display = initial.UTC().Format(localTimestamp)
	}
	return bindField(f, col, label, "timestamp", display, initial)
}

// Integer binds PostgreSQL integer, bigint and SQLite INTEGER fields.
func Integer[T any, V int | int16 | int32 | int64](f *Form[T], col model.TypedField[T, V], label string, initial V) V {
	return bindField(f, col, label, "integer", strconv.FormatInt(int64(initial), 10), initial)
}

// OK checks submitted values and any errors added so far.
func (f *Form[T]) OK() bool { return f.Valid(f.validation) }

// AddErrors adds domain errors after binding. Invalid submitted values
// retain their parsing messages and take precedence over domain errors.
func (f *Form[T]) AddErrors(errs model.Errors[T]) {
	if f.validation.Len() == 0 {
		f.validation = errs
	} else {
		for issue := range errs.All() {
			f.validation.Import("", issue)
		}
	}
	f.OK()
}

// Valid replaces Issues with the permission error, parsing failures in
// control order and model issues in validation order. A rejected raw value
// takes precedence over validation of the resulting zero value.
func (f *Form[T]) Valid(errs model.Errors[T]) bool {
	f.validation = errs
	f.Issues = nil
	if f.denied {
		f.Issues = append(f.Issues, model.Issue{Code: "unpermitted", Message: "Field is not permitted."})
	}
	for i := range f.Fields {
		field := &f.Fields[i]
		if (len(f.files[field.Name]) > 0 || formkey.Alternates(f.scope, f.files, nil, field.column)[field.column]) && f.input.First(field.column) == "" {
			field.reject("unexpected_file", "Expected a text value.")
		}
		if field.parseCode != "" {
			f.Issues = append(f.Issues, model.Issue{Field: field.column, Code: field.parseCode, Message: field.parseError})
		}
	}
	for issue := range f.input.All() {
		f.Issues = append(f.Issues, issue)
	}
	for issue := range errs.All() {
		if !f.parseFailed(issue.Field) {
			f.Issues = append(f.Issues, issue)
		}
	}
	f.Localize(nil)
	return len(f.Issues) == 0
}

func (f *Form[T]) parseFailed(name string) bool {
	if name != "" && f.input.First(name) != "" {
		return true
	}
	for i := range f.Fields {
		field := &f.Fields[i]
		if name != "" && field.column == name && field.parseCode != "" {
			return true
		}
	}
	return false
}

// Localize rebuilds field errors and the summary from the last Valid call.
// Return an empty string to use the original message. A nil function restores
// all defaults. Issues and submitted values are unchanged.
func (f *Form[T]) Localize(message func(model.Issue) string) {
	f.Summary = nil
	for i := range f.Fields {
		f.Fields[i].Error = ""
	}
	for _, issue := range f.Issues {
		var text string
		if message != nil {
			text = message(issue)
		}
		attached := false
		for i := range f.Fields {
			field := &f.Fields[i]
			if issue.Field == "" || field.column != issue.Field {
				continue
			}
			attached = true
			if field.Error != "" {
				field.Error += " "
			}
			if text == "" {
				text = issue.Message
			}
			field.Error += text
		}
		if !attached {
			if text == "" {
				text = issue.String()
			}
			f.Summary = append(f.Summary, text)
		}
	}
}
