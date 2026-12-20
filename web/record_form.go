package web

import (
	"net/http"
	"reflect"
	"time"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
)

// RecordForm binds complete forms for a record T and its separate input I.
// Only directly declared input fields with form and label tags participate.
// Each must match a db tag and type on T. Invalid declarations panic at setup.
// A generated LockVersion supplies Form.Version for initial display.
// Use control:"textarea" for long text. For partial edits use TaggedForm.
func RecordForm[T, I any](scope string) func(FormTarget, T, *http.Request) (Form[T], I) {
	params.Tagged[I](scope).Must()
	row, input := reflect.TypeFor[T](), reflect.TypeFor[I]()
	type control func(*Form[T], reflect.Value, reflect.Value)
	var controls []control
	var columns []model.Attribute[T]
	for i := range input.NumField() {
		field := input.Field(i)
		name, label := field.Tag.Get("form"), field.Tag.Get("label")
		if name == "" || name == "-" {
			continue
		}
		source, kind := recordSource(row, field, name, label)
		column, bind := recordBinding[T](source, field, name, label, kind, i)
		controls = append(controls, bind)
		columns = append(columns, column)
	}
	selection := params.Permit(columns...).WithRoot(scope).Must()
	lock, versioned := row.FieldByName("LockVersion")
	versioned = versioned && len(lock.Index) == 1 && lock.Tag.Get("db") == "lock_version" && (lock.Type.Kind() == reflect.Int32 || lock.Type.Kind() == reflect.Int64)
	return func(target FormTarget, record T, r *http.Request) (Form[T], I) {
		f := bindTarget(selection, target, r)
		var in I
		src, dst := reflect.ValueOf(record), reflect.ValueOf(&in).Elem()
		if versioned {
			f.Version = src.Field(lock.Index[0]).Int()
		}
		for _, bind := range controls {
			bind(&f, src, dst)
		}
		return f, in
	}
}

func recordControl[T, V any](name, label string, src, dst int, bind func(*Form[T], model.TypedField[T, V], string, V) V) (model.Attribute[T], func(*Form[T], reflect.Value, reflect.Value)) {
	col := model.Field[T, V](name)
	return col, func(f *Form[T], row, in reflect.Value) {
		*in.Field(dst).Addr().Interface().(*V) = bind(f, col, label, row.Field(src).Interface().(V))
	}
}

func recordSource(row reflect.Type, field reflect.StructField, name, label string) (reflect.StructField, string) {
	if label == "" {
		panic("web: missing label for " + name)
	}
	source, ok := row.FieldByName(field.Name)
	if !ok || len(source.Index) != 1 || source.Tag.Get("db") != name || source.Type != field.Type {
		panic("web: record field mismatch for " + name)
	}
	kind := field.Tag.Get("control")
	if kind != "" && (kind != "textarea" || field.Type != reflect.TypeFor[string]()) {
		panic("web: invalid control for " + name)
	}
	return source, kind
}
func recordBinding[T any](source, field reflect.StructField, name, label, kind string, i int) (model.Attribute[T], func(*Form[T], reflect.Value, reflect.Value)) {
	var column model.Attribute[T]
	var bind func(*Form[T], reflect.Value, reflect.Value)
	switch field.Type {
	case reflect.TypeFor[string]():
		text := Text[T]
		if kind == "textarea" {
			text = TextArea[T]
		}
		column, bind = recordControl(name, label, source.Index[0], i, text)
	case reflect.TypeFor[int32]():
		column, bind = recordControl(name, label, source.Index[0], i, Integer[T, int32])
	case reflect.TypeFor[int64]():
		column, bind = recordControl(name, label, source.Index[0], i, Integer[T, int64])
	case reflect.TypeFor[bool]():
		column, bind = recordControl(name, label, source.Index[0], i, Checkbox[T])
	case reflect.TypeFor[time.Time]():
		column, bind = recordControl(name, label, source.Index[0], i, Date[T])
	default:
		panic("web: unsupported record control for " + name)
	}
	return column, bind
}
