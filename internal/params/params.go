// Package params tests operation-owned scalar permissions against generated
// records. The generator contract stays internal while we compare entry points.
package params

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"

	"grail/model"
)

// Schema dispatches only supported fields, including when omitted. Bind
// assigns replacement values and must leave shared storage untouched.
type Schema[T any] struct {
	Root string
	New  func() T
	Bind func(*T, model.Attribute[T], Value) error
}

type Selection[T any] struct {
	schema Schema[T]
	fields []field[T]
	policy model.Errors[T]
}

type field[T any] struct {
	column    model.Attribute[T]
	name, key string
}

func Permit[T interface{ GrailParams() Schema[T] }](columns ...model.Attribute[T]) Selection[T] {
	var row T
	return row.GrailParams().Permit(columns...)
}

func (s Schema[T]) Permit(columns ...model.Attribute[T]) Selection[T] {
	selection := Selection[T]{schema: s}
	if s.Bind == nil || s.Root == "" || strings.ContainsAny(s.Root, "[]") {
		selection.policy.AddBase("unsupported", "Invalid input definition.")
		return selection
	}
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
		selection.fields = append(selection.fields, field[T]{column, name, s.Root + "[" + name + "]"})
	}
	return selection
}

// WithRoot reuses the same selection with a different form prefix.
func (s Selection[T]) WithRoot(root string) Selection[T] {
	schema := s.schema
	schema.Root = root
	next := schema.Permit(s.Columns()...)
	if s.policy.Len() != 0 {
		next.policy = s.policy
	}
	return next
}

func (s Selection[T]) Expect(values url.Values) (T, error) {
	var draft T
	if s.schema.New != nil {
		draft = s.schema.New()
	}
	row, err := s.Apply(draft, values)
	if err != nil {
		var zero T
		return zero, err
	}
	return row, nil
}

func (s Selection[T]) Apply(old T, values url.Values) (T, error) {
	return s.cast(old, func(f field[T]) Value { return Value{form: values[f.key]} })
}

func (s Selection[T]) Root() string { return s.schema.Root }

// Columns returns an independent list for a renderer.
func (s Selection[T]) Columns() []model.Attribute[T] {
	columns := make([]model.Attribute[T], len(s.fields))
	for i, f := range s.fields {
		columns[i] = f.column
	}
	return columns
}

// Supplied reports presence within a validated submission. Inspecting
// the raw map alone would also count fields outside the selection.
func (s Selection[T]) Supplied(values url.Values, column model.Attribute[T]) bool {
	for _, f := range s.fields {
		if f.column == column {
			return len(values[f.key]) == 1
		}
	}
	return false
}

// ApplyJSON accepts a previously decoded object at the operation's root.
// The caller owns request size limits and duplicate key handling.
func (s Selection[T]) ApplyJSON(old T, object map[string]json.RawMessage) (T, error) {
	return s.cast(old, func(f field[T]) Value {
		raw, ok := object[f.name]
		return Value{raw: raw, json: ok}
	})
}

func (s Selection[T]) cast(old T, read func(field[T]) Value) (T, error) {
	next := old
	issues := s.policy
	var submitted bool
	for _, f := range s.fields {
		value := read(f)
		submitted = submitted || value.Present()
		err := s.schema.Bind(&next, f.column, value)
		if err == nil {
			continue
		}
		if errors.Is(err, Unsupported) {
			issues.AddCode(f.column, "unsupported", "Field cannot be submitted.")
		} else {
			issues.AddCode(f.column, "cast", "Invalid value.")
		}
	}
	if !submitted && issues.Len() == 0 {
		issues.AddBase("missing", "Expected permitted fields.")
	}
	if issues.Len() != 0 {
		return old, issues
	}
	return next, nil
}

var Unsupported = errors.New("unsupported column")
var invalid = errors.New("invalid scalar")

type Value struct {
	form []string
	raw  json.RawMessage
	json bool
}

func (v Value) Present() bool { return v.json || len(v.form) > 0 }

type scalar interface {
	string | int16 | int32 | int64 | bool
}

func SetNullable[V scalar](dst **V, v Value) error {
	if !v.Present() {
		return nil
	}
	if v.json && bytes.Equal(bytes.TrimSpace(v.raw), []byte("null")) {
		*dst = nil
		return nil
	}
	var next V
	if err := Set(&next, v); err != nil {
		return err
	}
	*dst = &next
	return nil
}

func Set[V scalar](dst *V, v Value) error {
	if !v.Present() {
		return nil
	}
	var next V
	if v.json {
		if bytes.Equal(bytes.TrimSpace(v.raw), []byte("null")) || !utf8.Valid(v.raw) || json.Unmarshal(v.raw, &next) != nil {
			return invalid
		}
	} else {
		if len(v.form) != 1 || !utf8.ValidString(v.form[0]) {
			return invalid
		}
		if err := parse(&next, v.form[0]); err != nil {
			return err
		}
	}
	if text, ok := any(next).(string); ok && strings.ContainsRune(text, 0) {
		return invalid
	}
	*dst = next
	return nil
}

func parse[V scalar](dst *V, text string) error {
	switch x := any(dst).(type) {
	case *string:
		*x = text
	case *bool:
		switch text {
		case "true", "1":
			*x = true
		case "false", "0":
			*x = false
		default:
			return invalid
		}
	case *int16:
		return integer(x, text, 16)
	case *int32:
		return integer(x, text, 32)
	case *int64:
		return integer(x, text, 64)
	}
	return nil
}

func integer[V int16 | int32 | int64](dst *V, text string, bits int) error {
	n, err := strconv.ParseInt(strings.TrimSpace(text), 10, bits)
	if err == nil {
		*dst = V(n)
	}
	return err
}
