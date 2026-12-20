package web

import (
	"errors"
	"mime/multipart"
	"net/http"
	"reflect"
	"strconv"
	"time"

	"github.com/mbriggs/grail/internal/formvalue"
	"github.com/mbriggs/grail/params"
)

// TaggedForm prepares Bind with a tagged selection at startup. A form tag permits
// assignment. A label tag on that field also opts into redisplay. Leave
// secrets unlabelled and render upload controls separately.
//
// A submitted checkbox needs a hidden 0 before its optional 1.
// Pass nil for the initial page or a parsed request for submission. Check
// Form.Valid before saving. A malformed submission returns old unchanged.
func TaggedForm[T any](root string) func(*http.Request, Paths, int64, T) (Form[T], T) {
	selection := params.Tagged[T](root).WithCheckboxes().Must()
	var controls []taggedControl
	t := reflect.TypeFor[T]()
	for i := range t.NumField() {
		field := t.Field(i)
		label := field.Tag.Get("label")
		if label == "" {
			continue
		}
		name := field.Tag.Get("form")
		if name == "" || name == "-" || field.Type == reflect.TypeFor[*multipart.FileHeader]() {
			panic("web: label requires a permitted scalar field: " + field.Name)
		}
		controls = append(controls, taggedControl{index: i, field: Field{
			Label: label, column: name, Name: root + "[" + name + "]", ID: root + "-" + name, Kind: field.Tag.Get("control"),
		}})
	}
	return func(r *http.Request, paths Paths, id int64, old T) (Form[T], T) {
		form := Bind(selection, paths, id, r)
		form.Fields = make([]Field, 0, len(controls))
		next := old
		if r != nil {
			var err error
			next, err = Edit(r, selection)(old)
			if err != nil && !errors.As(err, &form.input) {
				panic(err)
			}
		}
		row := reflect.ValueOf(old)
		for _, control := range controls {
			field := control.field
			field.setInitial(row.Field(control.index))
			if raw := form.submitted[field.Name]; len(raw) > 0 {
				field.redisplay(raw)
				if field.Kind == "date" && form.input.First(field.column) != "" {
					field.Kind = "text"
				}
			}
			form.Fields = append(form.Fields, field)
		}
		return form, next
	}
}

type taggedControl struct {
	field Field
	index int
}

func (f *Field) setInitial(value reflect.Value) {
	if formvalue.Formatted(f.Kind, value.Type()) {
		f.Value = formvalue.Text(value)
		return
	}
	if value.Kind() == reflect.Pointer {
		if value.IsNil() {
			f.setInitial(reflect.Zero(value.Type().Elem()))
			if f.Kind != "checkbox" {
				f.Value = ""
			}
			return
		}
		value = value.Elem()
	}
	if f.Kind == "timestamp" {
		if stamp := value.Interface().(time.Time); !stamp.IsZero() {
			f.Value = stamp.UTC().Format(localTimestamp)
		}
		return
	}
	f.Kind = "text"
	switch {
	case value.Kind() == reflect.String:
		f.Value = value.String()
	case value.Kind() == reflect.Float64:
		f.Kind = "decimal"
		f.Value = strconv.FormatFloat(value.Float(), 'g', -1, 64)
	case value.CanInt():
		f.Kind, f.Value = "integer", strconv.FormatInt(value.Int(), 10)
	case value.Kind() == reflect.Bool:
		f.Kind, f.Value, f.Checked = "checkbox", "1", value.Bool()
	case value.Type() == reflect.TypeFor[time.Time]():
		f.Kind = "date"
		if day := value.Interface().(time.Time); !day.IsZero() {
			f.Value = day.Format(time.DateOnly)
		}
	}
}

func (f *Field) redisplay(raw []string) {
	if f.Kind == "checkbox" {
		// Edit already recorded any validation error on the form.
		f.Checked, _ = params.Checkbox(raw)
		return
	}
	f.Value = raw[0]
}
