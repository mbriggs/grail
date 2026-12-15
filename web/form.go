package web

import (
	"errors"
	"html/template"
	"net/url"
	"strconv"
	"time"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
)

type Field struct {
	ID, Name, Label, Value, Error, Kind string
	Checked                             bool
	column, parseError                  string
}

// Is reports whether the field uses the named control kind.
func (f Field) Is(kind string) bool { return f.Kind == kind }

// Form retains raw values independently of the model's parsed input.
// A nil submission displays defaults. Only explicitly bound fields are read.
// Valid rejects repeated scalars, invalid UTF-8 and NUL in those fields.
type Form[T any] struct {
	ID        int64
	Action    string
	Fields    []Field
	Summary   []string
	scope     string
	key       func(model.Attribute[T]) (string, bool)
	denied    bool
	submitted url.Values
}

// Method is the intended submission method before HTML method override.
func (f Form[T]) Method() string {
	if f.ID != 0 {
		return "PATCH"
	}
	return "POST"
}

func NewForm[T any](scope string, paths Paths, id int64, values url.Values) Form[T] {
	action := string(paths)
	if id != 0 {
		action = paths.Show(id)
	}
	return Form[T]{ID: id, Action: action, scope: scope, submitted: values}
}

// Bind restricts form controls to the controller's selection. Use NewForm
// for standalone inputs without a tagged record.
func Bind[T any](selection params.Selection[T], paths Paths, id int64, values url.Values) Form[T] {
	f := NewForm[T](selection.Root(), paths, id, values)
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
	return &f.Fields[len(f.Fields)-1]
}

// Checkbox requires a hidden 0 and accepts a following 1 when checked.
// Like other complete form fields, a missing control invalidates the form.
func Checkbox[T any](f *Form[T], col model.TypedField[T, bool], label string, initial bool) bool {
	field := f.field(col, label, "checkbox", "1")
	if field == nil {
		return false
	}
	field.Checked = initial
	if f.submitted != nil {
		var err error
		field.Checked, err = params.Checkbox(f.submitted[field.Name])
		if err != nil {
			field.parseError = "Enter a valid checkbox value."
			field.Error = field.parseError
		}
	}
	return field.Checked
}

func bindField[T any, V string | int32 | int64 | time.Time](f *Form[T], col model.TypedField[T, V], label, kind, display string, initial V) V {
	field := f.field(col, label, kind, display)
	if field == nil {
		var zero V
		return zero
	}
	value := initial
	if f.submitted != nil {
		raw := f.submitted[field.Name]
		if len(raw) == 0 {
			raw = []string{""}
		}
		field.Value = raw[0]
		var err error
		value, err = params.Scalar[V](raw)
		if err != nil {
			switch {
			case len(raw) > 1:
				field.parseError = "Submit only one value."
			case kind == "date":
				field.parseError = "Enter a valid date (YYYY-MM-DD)."
			case errors.Is(err, strconv.ErrRange) || errors.Is(err, strconv.ErrSyntax):
				field.parseError = "Enter a whole number."
			default:
				field.parseError = "Enter a valid value."
			}
			// Browsers erase malformed dates from native date inputs.
			if kind == "date" && field.Value != "" {
				field.Kind = "text"
			}
			field.Error = field.parseError
		}
	}
	return value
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

// Integer binds PostgreSQL integer, bigint and SQLite INTEGER fields.
func Integer[T any, V int32 | int64](f *Form[T], col model.TypedField[T, V], label string, initial V) V {
	return bindField(f, col, label, "integer", strconv.FormatInt(int64(initial), 10), initial)
}

// Valid merges model errors while preserving more specific parsing failures.
func (f *Form[T]) Valid(errs model.Errors[T]) bool {
	valid := errs.Len() == 0
	f.Summary = nil
	if f.denied {
		valid = false
		f.Summary = append(f.Summary, "Field is not permitted.")
	}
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
// "fields" includes the edit override for standalone callers. Use "controls"
// when the surrounding form already supplies its method and token.
// The HTML parser consumes one newline after a textarea start tag. Emit
// that newline separately so the first line of the value survives.
func Templates() *template.Template {
	// Typed arguments avoid the variadic template eq cost on every control.
	views := template.New("views").Funcs(template.FuncMap{
		"fieldIs": func(field *Field, kind string) bool { return field.Kind == kind },
	})
	return template.Must(views.Parse(`
{{define "csrf"}}<input type="hidden" name="authenticity_token" value="{{.Token}}">{{end}}
{{define "csrf_meta"}}{{if .}}<meta name="csrf-param" content="authenticity_token">
<meta name="csrf-token" content="{{.}}">{{end}}{{end}}
{{define "csp_meta"}}{{if .}}<meta name="csp-nonce" content="{{.}}">{{end}}{{end}}
{{define "fields"}}{{if .ID}}<input type="hidden" name="_method" value="PATCH">{{end}}{{template "controls" .}}{{end}}
{{define "controls"}}
{{if .Summary}}<ul class="error" role="alert">{{range .Summary}}<li>{{.}}</li>{{end}}</ul>{{end}}
{{range .Fields}}
<div class="field">
<label for="{{.ID}}">{{.Label}}</label>
{{if fieldIs . "textarea"}}<textarea id="{{.ID}}" name="{{.Name}}"{{if .Error}} aria-invalid="true" aria-describedby="{{.ID}}-error"{{end}}>
{{.Value}}</textarea>
{{else}}{{if fieldIs . "checkbox"}}<input type="hidden" name="{{.Name}}" value="0" autocomplete="off">{{end}}<input id="{{.ID}}" name="{{.Name}}" value="{{.Value}}" {{if fieldIs . "checkbox"}}type="checkbox"{{if .Checked}} checked{{end}}{{else if fieldIs . "integer"}}inputmode="numeric"{{else if fieldIs . "date"}}type="date"{{else if fieldIs . "email"}}type="email"{{end}} {{if .Error}}aria-invalid="true" aria-describedby="{{.ID}}-error"{{end}}>{{end}}
{{if .Error}}<p class="error" id="{{.ID}}-error" role="alert">{{.Error}}</p>{{end}}
</div>
{{end}}{{end}}`))
}
