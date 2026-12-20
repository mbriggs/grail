package web

import (
	"net/http"
	"reflect"
	"strconv"
	"time"

	"github.com/mbriggs/grail/internal/formvalue"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
)

// RecordForm binds complete forms for a record T and its separate input I.
// Only directly declared input fields with form and label tags participate.
// Each must match a db tag and type on T. Invalid declarations panic at setup.
// A generated LockVersion supplies Form.Version for initial display.
// Pointer fields clear on a single blank value. Nullable booleans use text
// (true, false or blank). Omitted nullable controls are invalid on submission.
// Use control:"textarea" for long text and control:"timestamp" for a UTC
// date and time. Use control:"decimal" or control:"uuid" with a string
// or a SQL value such as pgtype.Numeric or pgtype.UUID. For partial edits
// use TaggedForm.
func RecordForm[T, I any](scope string) func(FormTarget, T, *http.Request) (Form[T], I) {
	fields := recordControls[T, I](scope)
	columns := make([]model.Attribute[T], len(fields))
	for i, field := range fields {
		columns[i] = field.column
	}
	selection := params.Permit(columns...).WithRoot(scope).Must()
	lock, versioned := reflect.TypeFor[T]().FieldByName("LockVersion")
	versioned = versioned && len(lock.Index) == 1 && lock.Tag.Get("db") == "lock_version" && (lock.Type.Kind() == reflect.Int32 || lock.Type.Kind() == reflect.Int64)
	return func(target FormTarget, record T, r *http.Request) (Form[T], I) {
		f := bindTarget(selection, target, r)
		var in I
		src := reflect.ValueOf(record)
		if versioned {
			f.Version = src.Field(lock.Index[0]).Int()
		}
		fields.bind(&f, src, reflect.ValueOf(&in).Elem())
		return f, in
	}
}

type recordFields[T any] []recordField[T]

type recordField[T any] struct {
	column   model.Attribute[T]
	bind     func(*Form[T], reflect.Value, reflect.Value)
	name     string
	src, dst int
}

func recordControls[T, I any](scope string) recordFields[T] {
	params.Tagged[I](scope).Must()
	row, input := reflect.TypeFor[T](), reflect.TypeFor[I]()
	fields := make(recordFields[T], 0, input.NumField())
	for i := range input.NumField() {
		field := input.Field(i)
		name, label := field.Tag.Get("form"), field.Tag.Get("label")
		if name == "" || name == "-" {
			continue
		}
		source, kind := recordSource(row, field, name, label)
		column, bind := recordBinding[T](source, field, name, label, kind, i)
		fields = append(fields, recordField[T]{column, bind, name, source.Index[0], i})
	}
	return fields
}

func (fields recordFields[T]) bind(form *Form[T], src, dst reflect.Value) {
	for _, field := range fields {
		field.bind(form, src, dst)
	}
}

type recordScalar interface {
	int | int16 | int32 | int64 | float64 | string | time.Time | bool
}

func recordControl[T any, V recordScalar](name, label, kind string, src, dst int, nullable bool, bind func(*Form[T], model.TypedField[T, V], string, V) V) (model.Attribute[T], func(*Form[T], reflect.Value, reflect.Value)) {
	if nullable {
		return optionalControl[T, V](name, label, kind, src, dst)
	}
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
	if kind != "" && kind != "timestamp" && kind != "decimal" && kind != "uuid" && (kind != "textarea" || field.Type != reflect.TypeFor[string]() && field.Type != reflect.TypeFor[*string]()) {
		panic("web: invalid control for " + name)
	}
	return source, kind
}

func recordBinding[T any](source, field reflect.StructField, name, label, kind string, i int) (model.Attribute[T], func(*Form[T], reflect.Value, reflect.Value)) {
	if formvalue.Formatted(kind, field.Type) {
		return formattedControl[T](name, label, kind, source.Index[0], i)
	}
	typ := field.Type
	nullable := typ.Kind() == reflect.Pointer
	if nullable {
		typ = typ.Elem()
	}
	switch typ {
	case reflect.TypeFor[int]():
		return recordControl(name, label, kind, source.Index[0], i, nullable, Integer[T, int])
	case reflect.TypeFor[int16]():
		return recordControl(name, label, kind, source.Index[0], i, nullable, Integer[T, int16])
	case reflect.TypeFor[float64]():
		return recordControl(name, label, kind, source.Index[0], i, nullable, func(f *Form[T], col model.TypedField[T, float64], label string, v float64) float64 {
			return bindField(f, col, label, "decimal", strconv.FormatFloat(v, 'g', -1, 64), v)
		})
	case reflect.TypeFor[string]():
		text := Text[T]
		if kind == "textarea" {
			text = TextArea[T]
		}
		return recordControl(name, label, kind, source.Index[0], i, nullable, text)
	case reflect.TypeFor[int32]():
		return recordControl(name, label, kind, source.Index[0], i, nullable, Integer[T, int32])
	case reflect.TypeFor[int64]():
		return recordControl(name, label, kind, source.Index[0], i, nullable, Integer[T, int64])
	case reflect.TypeFor[bool]():
		return recordControl(name, label, kind, source.Index[0], i, nullable, Checkbox[T])
	case reflect.TypeFor[time.Time]():
		if kind == "timestamp" {
			return recordControl(name, label, kind, source.Index[0], i, nullable, Timestamp[T])
		}
		return recordControl(name, label, kind, source.Index[0], i, nullable, Date[T])
	default:
		panic("web: unsupported record control for " + name)
	}
}

func formattedControl[T any](name, label, kind string, src, dst int) (model.Attribute[T], func(*Form[T], reflect.Value, reflect.Value)) {
	col := formvalue.Column[T]{Name: name, Kind: kind}
	return col, func(f *Form[T], row, in reflect.Value) {
		old := row.Field(src)
		field := f.field(col, label, kind, formvalue.Text(old))
		if field == nil {
			return
		}
		target := in.Field(dst)
		if f.submitted == nil || f.partial && !f.submitted.Has(field.Name) {
			if !formvalue.Copy(target, old, field.Value) {
				field.rejectScalar(1)
			}
			return
		}
		raw := f.submitted[field.Name]
		if len(raw) > 0 {
			field.Value = raw[0]
		}
		if len(raw) > 1 {
			field.rejectScalar(len(raw))
			return
		}
		if len(raw) == 1 && formvalue.Set(target, kind, field.Value) {
			return
		}
		if kind == "uuid" {
			field.reject("invalid_uuid", "Enter a UUID with 8-4-4-4-12 hexadecimal digits.")
		} else {
			field.reject("invalid_decimal", "Enter a decimal number without an exponent.")
		}
	}
}

// A blank control clears a nullable value. Omitting it from a complete
// submission is an error. A checkbox cannot represent all three bool states.
func optionalControl[T any, V recordScalar](name, label, kind string, src, dst int) (model.Attribute[T], func(*Form[T], reflect.Value, reflect.Value)) {
	col := model.Field[T, V](name)
	return col, func(f *Form[T], row, in reflect.Value) {
		field := f.field(col, label, kind, "")
		if field == nil {
			return
		}
		old := row.Field(src)
		field.setInitial(old)
		if field.Kind == "checkbox" {
			field.Kind, field.Value, field.Checked = "text", "", false
			if !old.IsNil() {
				field.Value = strconv.FormatBool(old.Elem().Bool())
			}
		}
		if kind != "" {
			field.Kind = kind
		}
		target := in.Field(dst).Addr().Interface().(**V)
		if f.submitted == nil || f.partial && !f.submitted.Has(field.Name) {
			if !old.IsNil() {
				v := old.Elem().Interface().(V)
				*target = &v
			}
			return
		}
		raw := f.submitted[field.Name]
		if len(raw) > 0 {
			field.Value = raw[0]
		}
		if len(raw) == 1 && raw[0] == "" {
			return
		}
		value, err := parseScalar[V](kind, raw)
		if err != nil {
			field.rejectScalar(len(raw))
			return
		}
		*target = &value
	}
}
