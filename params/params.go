// Package params applies an operation's permitted fields to a Go value.
package params

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"math"
	"mime/multipart"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/internal/formkey"
	"github.com/mbriggs/grail/internal/formvalue"
	"github.com/mbriggs/grail/internal/naming"
	"github.com/mbriggs/grail/model"
)

// Selection is an ordered allowlist shared by input handlers and renderers.
type Selection[T any] struct {
	policy     model.Errors[T]
	root       string
	fields     []field[T]
	checkboxes bool
}

type field[T any] struct {
	column    model.Attribute[T]
	assign    setter
	name, key string
	index     []int
}

// Permit resolves only explicitly selected, exported fields with matching db
// tags and scalar or *multipart.FileHeader types. Call Must at setup for
// fixed selections or check Err before handling input for a dynamic definition.
func Permit[T any](columns ...model.Attribute[T]) Selection[T] {
	t := reflect.TypeFor[T]()
	root := naming.Snake(t.Name())
	// Anonymous and instantiated generic names need an explicit form root.
	if strings.Contains(root, "[") {
		root = ""
	}
	selection := Selection[T]{root: root}
	if t.Kind() != reflect.Struct || len(columns) == 0 {
		selection.policy.AddBase("unsupported", "Invalid input definition.")
		return selection
	}
	fields := reflect.VisibleFields(t)
	seen := map[string]bool{}
	for _, column := range columns {
		if column == nil || reflect.TypeOf(column).Kind() == reflect.Pointer || !reflect.ValueOf(column).Comparable() {
			selection.policy.AddBase("unsupported", "Invalid column.")
			continue
		}
		name := column.FieldName(nil)
		if name == "" || strings.ContainsAny(name, "[]") {
			selection.policy.AddBase("unsupported", "Invalid column name.")
			continue
		}
		if seen[name] {
			selection.policy.AddCode(column, "duplicate", "Field permitted twice.")
			continue
		}
		seen[name] = true
		index, assign := resolve(t, fields, column, name)
		if assign == nil {
			selection.policy.AddCode(column, "unsupported", "Field cannot be submitted.")
			continue
		}
		selection.fields = append(selection.fields, field[T]{column: column, name: name, key: root + "[" + name + "]", index: index, assign: assign})
	}
	return selection
}

type setter func(any, value) error

// Only traverse exported value embeddings. A pointer would let a failed
// edit mutate the caller's original through the shallow copy in cast.
func valuePath(t reflect.Type, path []int) bool {
	for _, i := range path {
		f := t.Field(i)
		if !f.IsExported() || f.Type.Kind() != reflect.Struct {
			return false
		}
		t = f.Type
	}
	return true
}

func resolve[T any](t reflect.Type, fields []reflect.StructField, column model.Attribute[T], name string) ([]int, setter) {
	var index []int
	var typ reflect.Type
	for _, f := range fields {
		if !f.IsExported() || f.Tag.Get("db") != name {
			continue
		}
		if name == "-" || index != nil || !valuePath(t, f.Index[:len(f.Index)-1]) {
			return nil, nil
		}
		index, typ = f.Index, f.Type
	}
	if index == nil {
		return nil, nil
	}
	_, assign := binding(column, name, typ)
	return index, assign
}

// A record selection supplies its typed column. A tagged request derives
// the equivalent model.Field from the Go field itself.
func binding[T any](column model.Attribute[T], name string, typ reflect.Type) (model.Attribute[T], setter) {
	if c, ok := column.(formvalue.Column[T]); ok {
		if !formvalue.Accepts(c.Kind, typ) {
			return nil, nil
		}
		return column, formatted(c.Kind)
	}
	switch typ {
	case reflect.TypeFor[*multipart.FileHeader]():
		return typed[T, *multipart.FileHeader](column, name, setFile)
	case reflect.TypeFor[string](), reflect.TypeFor[*string]():
		return typed[T, string](column, name, bind[string](typ))
	case reflect.TypeFor[bool](), reflect.TypeFor[*bool]():
		return typed[T, bool](column, name, bind[bool](typ))
	case reflect.TypeFor[int](), reflect.TypeFor[*int]():
		return typed[T, int](column, name, bind[int](typ))
	case reflect.TypeFor[float64](), reflect.TypeFor[*float64]():
		return typed[T, float64](column, name, bind[float64](typ))
	case reflect.TypeFor[int16](), reflect.TypeFor[*int16]():
		return typed[T, int16](column, name, bind[int16](typ))
	case reflect.TypeFor[int32](), reflect.TypeFor[*int32]():
		return typed[T, int32](column, name, bind[int32](typ))
	case reflect.TypeFor[int64](), reflect.TypeFor[*int64]():
		return typed[T, int64](column, name, bind[int64](typ))
	case reflect.TypeFor[time.Time](), reflect.TypeFor[*time.Time]():
		return typed[T, time.Time](column, name, bind[time.Time](typ))
	}
	return nil, nil
}

func typed[T, V any](column model.Attribute[T], name string, assign setter) (model.Attribute[T], setter) {
	if column == nil {
		return model.Field[T, V](name), assign
	}
	if _, ok := column.(model.TypedField[T, V]); !ok {
		return nil, nil
	}
	return column, assign
}

func formatted(kind string) setter {
	return func(dst any, v value) error {
		var raw string
		if v.json && bytes.Equal(bytes.TrimSpace(v.raw), []byte("null")) {
			if reflect.ValueOf(dst).Elem().Kind() != reflect.Pointer {
				return errInvalidScalar
			}
		} else if err := set(&raw, v); err != nil {
			return err
		}
		if !formvalue.Set(reflect.ValueOf(dst).Elem(), kind, raw) {
			return errInvalidScalar
		}
		return nil
	}
}

func setFile(dst any, v value) error {
	if len(v.files) != 1 || v.files[0] == nil || len(v.form) != 0 || v.json {
		return errInvalidScalar
	}
	*dst.(**multipart.FileHeader) = v.files[0]
	return nil
}

func bind[V scalar](typ reflect.Type) setter {
	switch typ {
	case reflect.TypeFor[V]():
		return func(dst any, v value) error { return set(dst.(*V), v) }
	case reflect.TypeFor[*V]():
		return func(dst any, v value) error { return setNullable(dst.(**V), v) }
	}
	return nil
}

// WithRoot returns an independent selection with a different form prefix.
func (s Selection[T]) WithRoot(root string) Selection[T] {
	s.root = root
	if root == "" || strings.ContainsAny(root, "[]") {
		s.policy.AddBase("unsupported", "Invalid input definition.")
		return s
	}
	s.fields = append([]field[T](nil), s.fields...)
	for i, f := range s.fields {
		s.fields[i].key = root + "[" + f.name + "]"
	}
	return s
}

// WithCheckboxes requires submitted boolean form fields to use Checkbox's
// hidden 0 and optional 1. Omitted fields and JSON edits are unchanged.
func (s Selection[T]) WithCheckboxes() Selection[T] {
	s.checkboxes = true
	return s
}

// Apply reads root[field] keys from parsed body values. Missing fields retain
// their values. Any error returns the original, including for a new draft.
func (s Selection[T]) Apply(old T, values url.Values) (T, error) {
	return s.ApplyMultipart(old, &multipart.Form{Value: values})
}

// ApplyMultipart reads a parsed multipart body. A file under any permitted
// scalar key invalidates the whole edit, even if the text part is missing.
// A *multipart.FileHeader accepts one file. An unselected browser control
// leaves the old value alone. Check the size before opening a file and
// finish reading within the request.
func (s Selection[T]) ApplyMultipart(old T, form *multipart.Form) (T, error) {
	if form == nil {
		form = &multipart.Form{}
	}
	names := make([]string, len(s.fields))
	for i, field := range s.fields {
		names[i] = field.name
	}
	bad := formkey.Alternates(s.root, form.Value, nil, names...)
	bad = formkey.Alternates(s.root, form.File, bad, names...)
	return s.cast(old, func(f field[T]) value {
		v := value{form: form.Value[f.key], files: form.File[f.key], malformed: bad[f.name]}
		if !s.validCheckbox(f.column, v.form) {
			v.malformed = true
		}
		if len(v.files) == 0 && unselected(f.column, v.form) {
			v.form = nil
		}
		return v
	})
}

func (s Selection[T]) validCheckbox(column model.Attribute[T], values []string) bool {
	if !s.checkboxes || len(values) == 0 {
		return true
	}
	if _, flag := column.(model.TypedField[T, bool]); !flag {
		return true
	}
	_, err := Checkbox(values)
	return err == nil
}

// net/http parses a part with filename="" as a text field.
func unselected[T any](column model.Attribute[T], values []string) bool {
	_, file := column.(model.TypedField[T, *multipart.FileHeader])
	return file && len(values) == 1 && values[0] == ""
}

// Must checks a static selection during application setup. It panics
// if the definition is invalid. For dynamic definitions use Err instead.
func (s Selection[T]) Must() Selection[T] {
	if err := s.Err(); err != nil {
		panic(err)
	}
	return s
}

// Err reports a definition error before a selection is used. Anonymous
// and generic structs require WithRoot to supply the form name.
func (s Selection[T]) Err() error {
	if s.policy.Len() != 0 {
		return s.policy
	}
	if s.root == "" || len(s.fields) == 0 {
		var issues model.Errors[T]
		issues.AddBase("unsupported", "Invalid input definition.")
		return issues
	}
	return nil
}

func (s Selection[T]) Root() string { return s.root }

// Key returns the form name for a selected column. An invalid selection
// grants access to no fields, even ones preceding the definition error.
func (s Selection[T]) Key(column model.Attribute[T]) (string, bool) {
	if s.Err() == nil {
		for _, f := range s.fields {
			if f.column == column {
				return f.key, true
			}
		}
	}
	return "", false
}

// Supplied reports presence within a validated submission.
func (s Selection[T]) Supplied(values url.Values, column model.Attribute[T]) bool {
	key, ok := s.Key(column)
	if !ok {
		return false
	}
	raw := values[key]
	if len(raw) == 1 {
		return !unselected(column, raw) && s.validCheckbox(column, raw)
	}
	_, boolean := column.(model.TypedField[T, bool])
	return boolean && checkedPair(raw)
}

// JSONObject decodes one bounded JSON object for ApplyJSON. It rejects
// duplicate names (including nested names), malformed UTF-8 and trailing
// values. For a nested form, decode the object at fields.Root() next.
func JSONObject(body []byte) (map[string]jsontext.Value, bool) {
	var object map[string]jsontext.Value
	if err := json.Unmarshal(body, &object); err != nil || object == nil {
		return nil, false
	}
	return object, true
}

// ApplyJSON accepts a previously decoded object at the operation's root.
// The caller owns request size limits and duplicate key handling.
func (s Selection[T]) ApplyJSON(old T, object map[string]jsontext.Value) (T, error) {
	return s.cast(old, func(f field[T]) value {
		raw, ok := object[f.name]
		return value{raw: raw, json: ok}
	})
}

func (s Selection[T]) cast(old T, read func(field[T]) value) (T, error) {
	if err := s.Err(); err != nil {
		return old, err
	}
	var issues model.Errors[T]
	next := old
	row := reflect.ValueOf(&next).Elem()
	var submitted bool
	for _, f := range s.fields {
		v := read(f)
		if !v.present() {
			continue
		}
		submitted = true
		if v.malformed || f.assign(row.FieldByIndex(f.index).Addr().Interface(), v) != nil {
			issues.AddCode(f.column, "cast", "Invalid value.")
		}
	}
	if !submitted {
		issues.AddBase("missing", "Expected permitted fields.")
	}
	if issues.Len() != 0 {
		return old, issues
	}
	return next, nil
}

var errInvalidScalar = errors.New("invalid scalar")

type value struct {
	files     []*multipart.FileHeader
	form      []string
	raw       jsontext.Value
	malformed bool
	json      bool
}

func (v value) present() bool { return v.malformed || len(v.files) > 0 || v.json || len(v.form) > 0 }

type scalar interface {
	string | int | float64 | int16 | int32 | int64 | bool | time.Time
}

func setNullable[V scalar](dst **V, v value) error {
	// An explicitly blank string differs from an omitted edit.
	var next V
	_, text := any(next).(string)
	if (v.json && bytes.Equal(bytes.TrimSpace(v.raw), []byte("null"))) ||
		(!text && !v.json && len(v.files) == 0 && len(v.form) == 1 && v.form[0] == "") {
		*dst = nil
		return nil
	}
	if err := set(&next, v); err != nil {
		return err
	}
	*dst = &next
	return nil
}

func set[V scalar](dst *V, v value) error {
	if len(v.files) > 0 {
		return errInvalidScalar
	}
	if !v.json {
		if flag, ok := any(dst).(*bool); ok && checkedPair(v.form) {
			*flag = true
			return nil
		}
		next, err := Scalar[V](v.form)
		if err == nil {
			*dst = next
		}
		return err
	}
	// Calendar fields accept the same day-only string in both transports.
	if day, ok := any(dst).(*time.Time); ok {
		var text string
		if json.Unmarshal(v.raw, &text) != nil {
			return errInvalidScalar
		}
		return parse(day, text)
	}
	var next V
	if bytes.Equal(bytes.TrimSpace(v.raw), []byte("null")) || json.Unmarshal(v.raw, &next) != nil {
		return errInvalidScalar
	}
	if text, ok := any(next).(string); ok && strings.ContainsRune(text, 0) {
		return errInvalidScalar
	}
	*dst = next
	return nil
}

func checkedPair(values []string) bool {
	return len(values) == 2 && values[0] == "0" && values[1] == "1"
}

// Checkbox parses the hidden fallback followed by an optional checked control.
// Callers handling partial edits must check for omission before calling it.
func Checkbox(values []string) (bool, error) {
	if len(values) == 1 && values[0] == "0" {
		return false, nil
	}
	if checkedPair(values) {
		return true, nil
	}
	return false, errInvalidScalar
}

// Scalar parses one explicitly selected form field for a typed operation
// input. A time.Time denotes a calendar date (YYYY-MM-DD) at midnight UTC.
// Callers decide how to handle omission before conversion.
func Scalar[V scalar](values []string) (V, error) {
	var next V
	if len(values) != 1 || !utf8.ValidString(values[0]) || strings.ContainsRune(values[0], 0) {
		return next, errInvalidScalar
	}
	err := parse(&next, values[0])
	return next, err
}

func parse[V scalar](dst *V, text string) error {
	switch x := any(dst).(type) {
	case *string:
		*x = text
	case *time.Time:
		day, err := time.Parse(time.DateOnly, text)
		if err != nil || day.Year() == 0 {
			return errInvalidScalar
		}
		*x = day
	case *bool:
		switch text {
		case "true", "1":
			*x = true
		case "false", "0":
			*x = false
		default:
			return errInvalidScalar
		}
	case *int:
		return integer(x, text, strconv.IntSize)
	case *float64:
		return finiteFloat(x, text)
	case *int16:
		return integer(x, text, 16)
	case *int32:
		return integer(x, text, 32)
	case *int64:
		return integer(x, text, 64)
	}
	return nil
}

func finiteFloat(x *float64, text string) error {
	n, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return errInvalidScalar
	}
	*x = n
	return nil
}

func integer[V int | int16 | int32 | int64](dst *V, text string, bits int) error {
	n, err := strconv.ParseInt(strings.TrimSpace(text), 10, bits)
	if err != nil {
		// Keep submitted text out of errors returned by Scalar.
		return errors.Unwrap(err)
	}
	*dst = V(n)
	return nil
}
