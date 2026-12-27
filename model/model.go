// Package model provides typed field names and validation errors for ordinary Go objects.
package model

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"iter"
	"strings"
)

// Field identifies an attribute of T whose value has type V.
type Field[T, V any] string

func (f Field[T, V]) Name() string        { return string(f) }
func (f Field[T, V]) FieldName(*T) string { return string(f) }
func (Field[T, V]) FieldType(V)           {}

// Attribute allows errors to refer to fields of different types on the same object.
type Attribute[T any] interface{ FieldName(*T) string }

// TypedField also checks the value type at compile time. FieldType is a marker.
type TypedField[T, V any] interface {
	Attribute[T]
	FieldType(V)
}

// Issue is a single validation failure. An empty Field denotes the whole object.
type Issue struct {
	Field, Code, Message string
}

// Matches compares the field and code independently of the displayed message.
// A nil field identifies an issue on the whole object.
func (i Issue) Matches(field interface{ Name() string }, code string) bool {
	if field == nil {
		return i.Field == "" && i.Code == code
	}
	return i.Field == field.Name() && i.Code == code
}

func (i Issue) String() string {
	if i.Field == "" {
		return i.Message
	}
	return i.Field + ": " + i.Message
}

// Errors retains failures in validation order. The zero value is ready to use.
// Copies can accumulate further issues independently. Use Err when returning
// the result through an error interface.
type Errors[T any] struct{ last *failure }

// Each addition owns its tail. Earlier results and sibling operations can
// share the immutable prefix without copying it on every validation.
type failure struct {
	previous *failure
	issue    Issue
	count    int
}

func (e Errors[T]) All() iter.Seq[Issue] {
	return func(yield func(Issue) bool) {
		ordered := make([]*failure, e.Len())
		for f := e.last; f != nil; f = f.previous {
			ordered[f.count-1] = f
		}
		for _, f := range ordered {
			if !yield(f.issue) {
				return
			}
		}
	}
}

func (e Errors[T]) Len() int {
	if e.last == nil {
		return 0
	}
	return e.last.count
}

func (e *Errors[T]) add(issue Issue) {
	e.last = &failure{previous: e.last, issue: issue, count: e.Len() + 1}
}

func (e Errors[T]) Err() error {
	if e.Len() == 0 {
		return nil
	}
	return e
}

func (e Errors[T]) Error() string {
	messages := make([]string, 0, e.Len())
	for issue := range e.All() {
		messages = append(messages, issue.String())
	}
	return strings.Join(messages, ", ")
}

// Has reports whether field has any issue, including an empty message.
// Pass nil for issues added with AddBase.
func (e Errors[T]) Has(field Attribute[T]) bool {
	return e.has(field, nil)
}

// HasCode reports whether field has an issue with the exact code.
// Pass nil for issues added with AddBase.
func (e Errors[T]) HasCode(field Attribute[T], code string) bool {
	return e.has(field, &code)
}

func (e Errors[T]) has(field Attribute[T], code *string) bool {
	name := attributeName(field)
	for f := e.last; f != nil; f = f.previous {
		if f.issue.Field == name && (code == nil || f.issue.Code == *code) {
			return true
		}
	}
	return false
}

// MarshalJSON groups messages by field in validation order. As in Active
// Model, object errors share the "base" key with any field named "base".
// Use All to retain issue codes and distinguish those two cases.
func (e Errors[T]) MarshalJSON() ([]byte, error) {
	messages := make(map[string][]string)
	for issue := range e.All() {
		name := issue.Field
		if name == "" {
			name = "base"
		}
		messages[name] = append(messages[name], issue.Message)
	}
	return json.Marshal(messages, json.Deterministic(true), jsontext.EscapeForHTML(true))
}

// First returns the first message for a field name, or "" if it has none.
func (e Errors[T]) First(name string) string {
	var first string
	for f := e.last; f != nil; f = f.previous {
		if f.issue.Field == name {
			first = f.issue.Message
		}
	}
	return first
}

// Message returns the first message for field. Pass nil for a base issue.
func (e Errors[T]) Message(field Attribute[T]) string { return e.First(attributeName(field)) }

func attributeName[T any](field Attribute[T]) string {
	if field == nil {
		return ""
	}
	return field.FieldName(nil)
}

// Add records an invalid field. Pass nil for an issue with the whole object.
func (e *Errors[T]) Add(field Attribute[T], message string) {
	e.AddCode(field, "invalid", message)
}

// AddCode records a field issue or, for a nil field, a base issue.
func (e *Errors[T]) AddCode(field Attribute[T], code, message string) {
	e.add(Issue{Field: attributeName(field), Code: code, Message: message})
}

// Import copies issues under an application-supplied path such as
// "packs[2]". A child object error becomes "packs[2].base".
// An empty path preserves each original field, including object errors.
func (e *Errors[T]) Import(path string, issues ...Issue) {
	for _, issue := range issues {
		if path != "" {
			if issue.Field == "" {
				issue.Field = "base"
			}
			issue.Field = path + "." + issue.Field
		}
		e.add(issue)
	}
}

func (e *Errors[T]) AddBase(code, message string) {
	e.AddCode(nil, code, message)
}

func (e *Errors[T]) Require(field TypedField[T, string], value, message string) {
	if strings.TrimSpace(value) == "" {
		e.AddCode(field, "blank", message)
	}
}

// RequireValue adds "blank" for nil, such as a choice that nobody made. Zero is a value.
// Use Require for text, since a field that was sent empty isn't nil.
func (e *Errors[T]) RequireValue[V any](field TypedField[T, V], value *V, message string) {
	if value == nil {
		e.AddCode(field, "blank", message)
	}
}
