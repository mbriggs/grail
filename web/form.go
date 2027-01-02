package web

import (
	"cmp"
	"fmt"
	"html/template"
	"maps"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/helper"
	"github.com/mbriggs/grail/internal/formvalue"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
)

type Field struct {
	options                             []Option
	ID, Name, Label, Value, Error, Kind string
	column, parseCode, parseError       string
	Hint                                template.HTML // From the row being written.
	row                                 string        // The ID that the row gave its control.
	Checked                             bool
	unset, addedBlank                   bool
}

// Choices returns the options given to Form.Select, or nothing for other fields.
func (f Field) Choices() []Option { return slices.Clone(f.options) }

// Unset reports a field of a new record that has no value yet. An integer starts
// at zero, so a control that offers choices should show none instead of "0", unless
// Form.Select offered a "0".
func (f Field) Unset() bool { return f.Value == "" || f.unset }

// Attrs adds the attributes that a control needs to those its caller gave: the ID
// that the label points at, and the hint and error that describe it. Write name
// and value yourself.
func (f Field) Attrs(a helper.Attrs) helper.Attrs {
	if a.ID == "" {
		a.ID = cmp.Or(f.row, f.ID)
	}
	if f.Hint == "" && f.Error == "" {
		return a
	}
	aria := maps.Clone(a.Aria)
	if aria == nil {
		aria = map[string]any{}
	}
	described := []any{a.Aria["describedby"]}
	if f.Hint != "" {
		described = append(described, f.part("hint"))
	}
	if f.Error != "" {
		aria["invalid"] = true
		described = append(described, f.part("error"))
	}
	aria["describedby"] = described
	a.Aria = aria
	return a
}

// part is the ID of the field's hint or error. A row with an ID of its own passes it
// on, so that a page can repeat a form.
func (f Field) part(name string) string { return cmp.Or(f.row, f.ID) + "-" + name }

func (f *Field) reject(code, message string) {
	f.parseCode, f.parseError, f.Error = code, message, message
}

// FormTarget pairs a resource's identity with its local write URL.
// Embed it in custom editors to use FormFor without binding fields.
type FormTarget struct {
	zone   *time.Location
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
	localize   func(model.Issue) string
	submitted  url.Values
	files      map[string][]*multipart.FileHeader
	validation model.Errors[T]
	scope      string
	Fields     []Field
	Summary    []string
	Issues     []model.Issue
	FormTarget
	Version int64 // Optimistic lock value for versioned edit forms.
	Stale   bool  // AfterSave rejected this edit because the record changed.
	partial bool
}

// Field finds one control by its unscoped form tag for a custom layout.
// Returning an error prevents a misspelled column from silently dropping input.
func (f Form[T]) Field(name string) (Field, error) {
	for _, field := range f.Fields {
		if field.column == name {
			return field, nil
		}
	}
	return Field{}, fmt.Errorf("web: unknown field %q on form %q", name, f.scope)
}

// Option pairs the submitted value of a select option with its visible label.
type Option struct{ Value, Label string }

// Options makes a choice from each row, as in
//
//	web.Options(categories, func(c domain.Category) (any, string) { return c.ID, c.Name })
func Options[T any](rows []T, choice func(T) (value any, label string)) []Option {
	list := make([]Option, len(rows))
	for i, row := range rows {
		value, label := choice(row)
		list[i] = Option{Value: helper.Text(value), Label: label}
	}
	return list
}

// Select renders a bound field as a single-choice list. It copies the choices.
// Rebuild them on each display. A missing value stays visible on rejection.
// This changes presentation only. Validate the choice in the write transaction.
func (f *Form[T]) Select(column model.Attribute[T], choices []Option) error {
	name := column.FieldName(nil)
	for i := range f.Fields {
		field := &f.Fields[i]
		if field.column != name {
			continue
		}
		if field.Kind == "checkbox" || field.Kind == "file" {
			return fmt.Errorf("web: %s %q cannot be a select", field.Kind, name)
		}
		seen := make(map[string]bool, len(choices))
		for _, option := range choices {
			if seen[option.Value] {
				return fmt.Errorf("web: duplicate option for %q", name)
			}
			seen[option.Value] = true
		}
		selected := field.Value
		if f.submitted == nil && f.ID == 0 && selected == "0" && field.Kind == "integer" && !seen["0"] {
			selected = ""
		}
		if seen[selected] {
			choices = slices.Clone(choices)
		} else {
			choices = append([]Option{{Value: selected, Label: selected}}, choices...)
		}
		field.Value = selected
		field.addedBlank = selected == "" && !seen[""]
		field.options, field.unset = choices, false // Now blank, or one of the choices.
		return nil
	}
	return fmt.Errorf("web: unknown field %q on form %q", name, f.scope)
}

// Method is the intended submission method before HTML method override.
func (f FormTarget) Method() string {
	if f.ID != 0 {
		return "PATCH"
	}
	return "POST"
}

func (f FormTarget) formTarget() FormTarget { return f }

// newForm binds standalone controls to prepared text values.
func newForm[T any](scope string, paths Paths, id int64, values url.Values) Form[T] {
	return Form[T]{FormTarget: paths.Form(id), scope: scope, submitted: values}
}

// textValues returns the parsed form body and rejects file parts at scope
// or below it. Use this before parsing indexed fields. Other form scopes can
// still contain uploads. Pass nil for initial display.
func textValues(r *http.Request, scope string) (url.Values, error) {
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

func (f *Form[T]) field(col model.Attribute[T], label, kind, display string) *Field {
	name := col.FieldName(nil)
	key := f.scope + "[" + name + "]"
	f.Fields = append(f.Fields, Field{column: name, Name: key, ID: f.scope + "-" + name, Label: label, Kind: kind, Value: display,
		unset: f.isNew() && kind == "integer" && display == "0"})
	field := &f.Fields[len(f.Fields)-1]
	if formvalue.Alternates(f.scope, f.submitted, nil, name)[name] {
		field.reject("invalid", "Submit a single flat value.")
	}
	return field
}

// checkbox requires a hidden 0 and accepts a following 1 when checked.
// Like other complete form fields, a missing control invalidates the form.
func checkbox[T any](f *Form[T], col model.TypedField[T, bool], label string, initial bool) bool {
	field := f.field(col, label, "checkbox", "1")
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

// Checkbox adds a choice that has no column, such as notifying subscribers
// about one save. Call it after RecordForm binds the columns. The choice keeps
// its value when the form is rejected. Leaving it out of a submission means no.
func (f *Form[T]) Checkbox(name, label string, initial bool) bool {
	if f.scope == "" || !formvalue.ValidName(name) || label == "" {
		panic("web: a checkbox needs a bound form, a name and a label")
	}
	if _, err := f.Field(name); err == nil {
		panic("web: duplicate form field " + name)
	}
	col := model.Field[T, bool](name)
	if f.submitted == nil || f.submitted.Has(f.scope+"["+name+"]") {
		return checkbox(f, col, label, initial)
	}
	f.field(col, label, "checkbox", "1")
	return false
}

// File adds an upload to the form, with no column. Call it after RecordForm binds the
// columns. It returns the file, or nil if none was chosen or it was refused, which
// the form shows beside the field. Require one in Validate or with AddError.
//
// maxBytes limits this file. The whole request is limited first, by
// FormProtection.MaxMultipartBytes, so allow more than maxBytes there. A browser
// never fills a file in again, so a rejected form asks for it once more. Store the
// file only once the form is OK, and read it during this request.
func (f *Form[T]) File(name, label string, maxBytes int64) *multipart.FileHeader {
	if f.scope == "" || !formvalue.ValidName(name) || label == "" || maxBytes < 1 {
		panic("web: a file needs a bound form, a name, a label and a size limit")
	}
	if _, err := f.Field(name); err == nil {
		panic("web: duplicate form field " + name)
	}
	field := f.field(model.Field[T, string](name), label, "file", "")
	if formvalue.Alternates(f.scope, f.files, nil, name)[name] || field.parseCode != "" {
		field.reject("invalid_file", "Choose one file.")
		return nil
	}
	return field.file(f.files[field.Name], f.submitted[field.Name], maxBytes)
}

func (f *Field) file(files []*multipart.FileHeader, values []string, maxBytes int64) *multipart.FileHeader {
	switch {
	case len(files) > 1:
		f.reject("multiple", "Choose only one file.")
	// An empty value is a file input with nothing chosen. Text is a form sent
	// without multipart, which carries only the file's name.
	case len(values) > 1 || len(values) == 1 && (values[0] != "" || len(files) != 0):
		f.reject("invalid_file", "The file didn't arrive. Choose it again.")
	case len(files) == 1 && files[0].Size > maxBytes:
		f.reject("too_large", "Choose a file of "+fileSize(maxBytes)+" or less.")
	case len(files) == 1:
		return files[0]
	}
	return nil
}

func fileSize(bytes int64) string {
	size, err := helper.Base{}.NumberToHumanSize(bytes)
	if err != nil {
		return strconv.FormatInt(bytes, 10) + " bytes"
	}
	return size
}

func (f Form[T]) hasFile() bool {
	return slices.ContainsFunc(f.Fields, func(field Field) bool { return field.Kind == "file" })
}

func bindField[T any, V string | int | int16 | int32 | int64 | float64 | time.Time](f *Form[T], col model.TypedField[T, V], label, kind, display string, initial V) V {
	field := f.field(col, label, kind, display)
	value := initial
	if f.submitted != nil && (!f.partial || f.submitted.Has(field.Name)) {
		raw := f.submitted[field.Name]
		if len(raw) == 0 {
			raw = []string{""}
		}
		field.Value = raw[0]
		var err error
		value, err = parseScalar[V](f.FormTarget, kind, raw)
		if err != nil {
			field.rejectParsed(err, len(raw))
		}
	}
	return value
}

func parseScalar[V recordScalar](target FormTarget, kind string, raw []string) (V, error) {
	if kind == "timestamp" {
		stamp, err := target.moment(raw)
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

func text[T any](f *Form[T], col model.TypedField[T, string], label, initial string) string {
	return bindField(f, col, label, "text", initial, initial)
}

// textArea binds multiline text, including the submitted line endings.
func textArea[T any](f *Form[T], col model.TypedField[T, string], label, initial string) string {
	return bindField(f, col, label, "textarea", initial, initial)
}

func email[T any](f *Form[T], col model.TypedField[T, string], label, initial string) string {
	return bindField(f, col, label, "email", initial, initial)
}

// date displays the initial calendar day in its own location and parses
// a required YYYY-MM-DD as midnight UTC. New forms start blank for zero.
func date[T any](f *Form[T], col model.TypedField[T, time.Time], label string, initial time.Time) time.Time {
	display := ""
	if f.ID != 0 || !initial.IsZero() {
		display = initial.Format(time.DateOnly)
	}
	return bindField(f, col, label, "date", display, initial)
}

const localTimestamp = "2006-01-02T15:04:05.999999999"

// timestamp binds a date and time in the form's zone, or in UTC.
func timestamp[T any](f *Form[T], col model.TypedField[T, time.Time], label string, initial time.Time) time.Time {
	display := ""
	if f.ID != 0 || !initial.IsZero() {
		display = f.clockText(initial)
	}
	return bindField(f, col, f.zoneLabel(label), "timestamp", display, initial)
}

// integer binds PostgreSQL integer, bigint and SQLite INTEGER fields.
func integer[T any, V int | int16 | int32 | int64](f *Form[T], col model.TypedField[T, V], label string, initial V) V {
	return bindField(f, col, label, "integer", strconv.FormatInt(int64(initial), 10), initial)
}

// OK checks submitted values and any errors added so far.
func (f *Form[T]) OK() bool {
	f.rebuild()
	return len(f.Issues) == 0
}

// AddErrors adds domain errors after binding and keeps those already added.
// Invalid submitted values retain their parsing messages and take precedence
// over domain errors. Then call OK to check the whole form.
func (f *Form[T]) AddErrors(errs model.Errors[T]) {
	if f.validation.Len() == 0 {
		f.validation = errs
	} else {
		for issue := range errs.All() {
			f.validation.Import("", issue)
		}
	}
	f.rebuild()
}

// AddError puts a message beside one field, such as a file that turns out not to be a
// photo. Use the name that File or the input's form tag has. It panics if the form has
// no such field. Like AddErrors, it keeps what was wrong with the submitted value.
func (f *Form[T]) AddError(name, message string) {
	if _, err := f.Field(name); err != nil || message == "" {
		panic("web: AddError needs a message and a field of the form, not " + strconv.Quote(name))
	}
	f.validation.Import("", model.Issue{Field: name, Code: "invalid", Message: message})
	f.rebuild()
}

// rebuild lists parsing failures in control order, then domain errors in the
// order they were added. A rejected raw value takes precedence over
// validation of the resulting zero value.
func (f *Form[T]) rebuild() {
	f.Issues = nil
	for i := range f.Fields {
		field := &f.Fields[i]
		if field.Kind != "file" && (len(f.files[field.Name]) > 0 || formvalue.Alternates(f.scope, f.files, nil, field.column)[field.column]) {
			field.reject("unexpected_file", "Expected a text value.")
		}
		if field.parseCode != "" {
			f.Issues = append(f.Issues, model.Issue{Field: field.column, Code: field.parseCode, Message: field.parseError})
		}
	}
	for issue := range f.validation.All() {
		if !f.parseFailed(issue.Field) {
			f.Issues = append(f.Issues, issue)
		}
	}
	f.Localize(f.localize)
}

func (f *Form[T]) parseFailed(name string) bool {
	for i := range f.Fields {
		field := &f.Fields[i]
		if name != "" && field.column == name && field.parseCode != "" {
			return true
		}
	}
	return false
}

// Localize rebuilds field errors and the summary from the errors found so far.
// Return an empty string to use the original message. A nil function restores
// all defaults. Later validations reuse this localizer.
//
// The summary also lists a field that the request left out, because the page that sent
// it may not draw that field either.
func (f *Form[T]) Localize(message func(model.Issue) string) {
	f.localize = message
	f.Summary = nil
	for i := range f.Fields {
		f.Fields[i].Error = ""
	}
	for _, issue := range f.Issues {
		var text string
		if message != nil {
			text = message(issue)
		}
		attached, unsent := false, ""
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
			if f.submitted != nil && field.Kind != "file" && !f.submitted.Has(field.Name) {
				unsent = cmp.Or(field.Label, field.column) + ": " + text
			}
		}
		if !attached {
			if text == "" {
				text = issue.String()
			}
			f.Summary = append(f.Summary, text)
		} else if unsent != "" {
			f.Summary = append(f.Summary, unsent)
		}
	}
}
