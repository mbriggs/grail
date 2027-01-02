package web

import (
	"net/http"
	"reflect"
	"regexp"
	"strconv"
	"time"

	"github.com/mbriggs/grail/internal/formvalue"
	"github.com/mbriggs/grail/model"
)

// RecordForm binds complete forms for a record T and its separate input I.
// Scope can be a simple name or a matched slot such as shop[items][3].
// Only directly declared input fields with form and label tags participate.
// Each must match a db tag and type on T. A struct of your own can be both T and I. It
// needs no db tags. Invalid declarations panic at setup.
// A generated LockVersion supplies Form.Version for initial display.
// Pointer fields clear on a single blank value. Nullable booleans use text
// (true, false or blank). Omitted nullable controls are invalid on submission.
// Use control:"email" for email, control:"textarea" for long text and control:"timestamp" for a
// date and time, in UTC unless FormTarget.WithZone names another zone. Use control:"decimal" or control:"uuid" with a string
// or a SQL value such as pgtype.Numeric or pgtype.UUID. Partial edits can
// use Edit with a params.Selection.
func RecordForm[T, I any](scope string) func(FormTarget, T, *http.Request) (Form[T], I) {
	if !formvalue.ValidName(scope) && !indexedScope.MatchString(scope) {
		panic("web: invalid record form")
	}
	fields := recordControls(reflect.TypeFor[T](), reflect.TypeFor[I]())
	lock, versioned := reflect.TypeFor[T]().FieldByName("LockVersion")
	versioned = versioned && len(lock.Index) == 1 && lock.Tag.Get("db") == "lock_version" && (lock.Type.Kind() == reflect.Int32 || lock.Type.Kind() == reflect.Int64)
	return func(target FormTarget, record T, r *http.Request) (Form[T], I) {
		f := Form[T]{FormTarget: target, scope: scope, submitted: formValues(r)}
		if r != nil && r.MultipartForm != nil {
			f.files = r.MultipartForm.File
		}
		var in I
		src := reflect.ValueOf(record)
		if versioned {
			f.Version = src.Field(lock.Index[0]).Int()
		}
		bindRecord(fields, &f, src, reflect.ValueOf(&in).Elem())
		return f, in
	}
}

type recordFields []recordField

type recordField struct {
	bind      func(*Form[any], reflect.Value, reflect.Value)
	name      string
	src, dst  int
	formatted bool
}

// Matched slots can have a server-assigned index, e.g. product[slots][3].
// Reject partial keys and arbitrary bracket suffixes.
var indexedScope = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z_0-9-]*\[[a-zA-Z_][a-zA-Z_0-9-]*\]\[(0|[1-9][0-9]*)\]$`)

func recordControls(row, input reflect.Type) recordFields {
	if row.Kind() != reflect.Struct || input.Kind() != reflect.Struct {
		panic("web: invalid record form")
	}
	columns := reflect.VisibleFields(row)
	metadata, err := formvalue.Fields(input)
	if err != nil {
		panic("web: " + err.Error())
	}
	fields := make(recordFields, 0, len(metadata))
	for _, meta := range metadata {
		field, name := meta.Source, meta.Name
		label := field.Tag.Get("label")
		if label == "" {
			panic("web: missing label for " + name)
		}
		source, ok := formvalue.DatabaseField(row, columns, name)
		if row == input && field.Tag.Get("db") == "" {
			source, ok = field, true
		}
		if !ok || len(source.Index) != 1 {
			panic("web: record field mismatch for " + name + ": the record needs exactly one exported field tagged db:\"" + name + "\"")
		}
		if source.Name != field.Name || source.Type != field.Type {
			panic("web: record field mismatch for " + name + ": the input has " + field.Name + " " + field.Type.String() +
				" but the record has " + source.Name + " " + source.Type.String())
		}
		i := field.Index[0]
		bind := recordBinding(meta, label, source.Index[0])
		fields = append(fields, recordField{formatted: meta.Formatted, bind: bind, name: name, src: source.Index[0], dst: i})
	}
	if len(fields) == 0 {
		panic("web: no record fields")
	}
	return fields
}

// The startup checks resolve every source, destination and conversion.
// Only the fields are shared across record types. Keep errors, version,
// and file parts on the typed form.
func bindRecord[T any](fields recordFields, form *Form[T], src, dst reflect.Value) {
	controls := Form[any]{FormTarget: form.FormTarget, Fields: form.Fields, scope: form.scope, partial: form.partial, submitted: form.submitted}
	if controls.Fields == nil {
		controls.Fields = make([]Field, 0, len(fields))
	}
	for _, field := range fields {
		field.bind(&controls, src, dst)
	}
	form.Fields = controls.Fields
}

type recordScalar interface {
	int | int16 | int32 | int64 | float64 | string | time.Time | bool
}

func recordControl[V recordScalar](name, label, kind string, src, dst int, nullable bool, bind func(*Form[any], model.TypedField[any, V], string, V) V) func(*Form[any], reflect.Value, reflect.Value) {
	if nullable {
		return optionalControl[V](name, label, kind, src, dst)
	}
	col := model.Field[any, V](name)
	return func(f *Form[any], row, in reflect.Value) {
		*in.Field(dst).Addr().Interface().(*V) = bind(f, col, label, row.Field(src).Interface().(V))
	}
}

func recordBinding(meta formvalue.Field, label string, src int) func(*Form[any], reflect.Value, reflect.Value) {
	name, kind, i := meta.Name, meta.Kind, meta.Source.Index[0]
	if meta.Formatted {
		return formattedControl(name, label, kind, src, i)
	}
	typ := meta.Source.Type
	nullable := typ.Kind() == reflect.Pointer
	if nullable {
		typ = typ.Elem()
	}
	switch typ {
	case reflect.TypeFor[int]():
		return recordControl(name, label, kind, src, i, nullable, integer[any, int])
	case reflect.TypeFor[int16]():
		return recordControl(name, label, kind, src, i, nullable, integer[any, int16])
	case reflect.TypeFor[float64]():
		return recordControl(name, label, kind, src, i, nullable, func(f *Form[any], col model.TypedField[any, float64], label string, v float64) float64 {
			return bindField(f, col, label, "decimal", strconv.FormatFloat(v, 'g', -1, 64), v)
		})
	case reflect.TypeFor[string]():
		return recordText(name, label, kind, src, i, nullable)
	case reflect.TypeFor[int32]():
		return recordControl(name, label, kind, src, i, nullable, integer[any, int32])
	case reflect.TypeFor[int64]():
		return recordControl(name, label, kind, src, i, nullable, integer[any, int64])
	case reflect.TypeFor[bool]():
		return recordControl(name, label, kind, src, i, nullable, checkbox[any])
	case reflect.TypeFor[time.Time]():
		if kind == "timestamp" {
			return recordControl(name, label, kind, src, i, nullable, timestamp[any])
		}
		return recordControl(name, label, kind, src, i, nullable, date[any])
	default:
		panic("web: unsupported record control for " + name)
	}
}

func formattedControl(name, label, kind string, src, dst int) func(*Form[any], reflect.Value, reflect.Value) {
	col := formvalue.Column[any]{Name: name, Kind: kind}
	return func(f *Form[any], row, in reflect.Value) {
		old := row.Field(src)
		field := f.field(col, label, kind, formvalue.Text(old))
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
func optionalControl[V recordScalar](name, label, kind string, src, dst int) func(*Form[any], reflect.Value, reflect.Value) {
	col := model.Field[any, V](name)
	return func(f *Form[any], row, in reflect.Value) {
		shown := label
		if kind == "timestamp" {
			shown = f.zoneLabel(label)
		}
		field := f.field(col, shown, kind, "")
		old := row.Field(src)
		field.setInitial(old, f.FormTarget)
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
		if formvalue.Blank(raw) {
			return
		}
		value, err := parseScalar[V](f.FormTarget, kind, raw)
		if err != nil {
			field.rejectParsed(err, len(raw))
			return
		}
		*target = &value
	}
}

func recordText(name, label, kind string, src, i int, nullable bool) func(*Form[any], reflect.Value, reflect.Value) {
	text := text[any]
	if kind == "textarea" {
		text = textArea[any]
	} else if kind == "email" {
		text = email[any]
	}
	return recordControl(name, label, kind, src, i, nullable, text)
}

func (f *Field) setInitial(value reflect.Value, target FormTarget) {
	if value.Kind() == reflect.Pointer {
		if value.IsNil() {
			f.setInitial(reflect.Zero(value.Type().Elem()), target)
			if f.Kind != "checkbox" {
				f.Value = ""
			}
			return
		}
		value = value.Elem()
	}
	if f.Kind == "timestamp" {
		if stamp := value.Interface().(time.Time); !stamp.IsZero() {
			f.Value = target.clockText(stamp)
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
