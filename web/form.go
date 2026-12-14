package web

import (
	"html/template"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"grail/model"
)

type Field struct {
	ID, Name, Label, Value, Error, Kind string
	column, parseError                  string
}

// Form retains raw values independently of the model's parsed input.
// A nil submission displays defaults. Only explicitly bound fields are read.
// Valid rejects repeated scalars, invalid UTF-8 and NUL in those fields.
type Form[T any] struct {
	ID        int64
	Action    string
	Fields    []Field
	Summary   []string
	scope     string
	submitted url.Values
}

func NewForm[T any](scope string, paths Paths, id int64, values url.Values) Form[T] {
	action := string(paths)
	if id != 0 {
		action = paths.Show(id)
	}
	return Form[T]{ID: id, Action: action, scope: scope, submitted: values}
}

func (f *Form[T]) add(col model.Attribute[T], label, kind, initial string) *Field {
	name := col.FieldName(nil)
	field := Field{column: name, Name: f.scope + "[" + name + "]", ID: f.scope + "-" + name, Label: label, Kind: kind, Value: initial}
	if f.submitted != nil {
		field.Value = f.submitted.Get(field.Name)
		switch {
		case len(f.submitted[field.Name]) > 1:
			field.parseError = "Submit only one value."
		case !utf8.ValidString(field.Value) || strings.ContainsRune(field.Value, 0):
			field.parseError = "Enter a valid value."
		}
		field.Error = field.parseError
	}
	f.Fields = append(f.Fields, field)
	return &f.Fields[len(f.Fields)-1]
}

func Text[T any](f *Form[T], col model.TypedField[T, string], label, initial string) string {
	return f.add(col, label, "text", initial).Value
}

func Email[T any](f *Form[T], col model.TypedField[T, string], label, initial string) string {
	return f.add(col, label, "email", initial).Value
}

func Integer[T any](f *Form[T], col model.TypedField[T, int32], label string, initial int32) int32 {
	return int32(bindInteger(f, col, label, int64(initial), 32))
}

// Int64 binds a signed 64-bit field, including SQLite INTEGER and PostgreSQL bigint.
func Int64[T any](f *Form[T], col model.TypedField[T, int64], label string, initial int64) int64 {
	return bindInteger(f, col, label, initial, 64)
}

func bindInteger[T any](f *Form[T], col model.Attribute[T], label string, initial int64, bits int) int64 {
	field := f.add(col, label, "integer", strconv.FormatInt(initial, 10))
	if field.parseError != "" {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(field.Value), 10, bits)
	if err != nil {
		field.parseError = "Enter a whole number."
		field.Error = field.parseError
		return 0
	}
	return n
}

// Valid merges model errors while preserving more specific parsing failures.
func (f *Form[T]) Valid(errs model.Errors[T]) bool {
	valid := errs.Len() == 0
	f.Summary = nil
	for i := range f.Fields {
		field := &f.Fields[i]
		field.Error = field.parseError
		if field.Error != "" {
			valid = false
		}
	}
	for issue := range errs.All() {
		attached := false
		for i := range f.Fields {
			field := &f.Fields[i]
			if issue.Field == "" || field.column != issue.Field {
				continue
			}
			attached = true
			// A parsed zero may itself violate validation. Report the parse error first.
			if field.parseError != "" {
				continue
			}
			if field.Error != "" {
				field.Error += " "
			}
			field.Error += issue.Message
		}
		if !attached {
			f.Summary = append(f.Summary, issue.String())
		}
	}
	return valid
}

// Templates supplies shared escaped field, CSRF and method partials.
func Templates() *template.Template {
	return template.Must(template.New("views").Parse(`
{{define "csrf"}}<input type="hidden" name="authenticity_token" value="{{.Token}}">{{end}}
{{define "fields"}}
{{if .Summary}}<ul class="error" role="alert">{{range .Summary}}<li>{{.}}</li>{{end}}</ul>{{end}}
{{if .ID}}<input type="hidden" name="_method" value="PATCH">{{end}}
{{range .Fields}}
<div class="field">
<label for="{{.ID}}">{{.Label}}</label>
<input id="{{.ID}}" name="{{.Name}}" value="{{.Value}}" {{if eq .Kind "integer"}}inputmode="numeric"{{else if eq .Kind "email"}}type="email"{{end}} {{if .Error}}aria-invalid="true" aria-describedby="{{.ID}}-error"{{end}}>
{{if .Error}}<p class="error" id="{{.ID}}-error" role="alert">{{.Error}}</p>{{end}}
</div>
{{end}}{{end}}`))
}
