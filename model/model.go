// Package model provides typed field names and validation errors for ordinary Go objects.
package model

import (
	"iter"
	"slices"
	"strings"
)

// Field identifies an attribute of T whose value has type V.
type Field[T, V any] string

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

func (i Issue) String() string {
	if i.Field == "" {
		return i.Message
	}
	return i.Field + ": " + i.Message
}

// Errors retains failures in validation order. The zero value is ready to use.
// Use Err when returning the result through an error interface.
type Errors[T any] struct{ issues []Issue }

func (e Errors[T]) All() iter.Seq[Issue] { return slices.Values(e.issues) }
func (e Errors[T]) Len() int             { return len(e.issues) }
func (e Errors[T]) Err() error {
	if e.Len() == 0 {
		return nil
	}
	return e
}

func (e Errors[T]) Error() string {
	var messages []string
	for _, issue := range e.issues {
		messages = append(messages, issue.String())
	}
	return strings.Join(messages, ", ")
}

// First returns the first message for a field name, or "" if it has none.
func (e Errors[T]) First(name string) string {
	for _, issue := range e.issues {
		if issue.Field == name {
			return issue.Message
		}
	}
	return ""
}

func (e Errors[T]) Message(field Attribute[T]) string { return e.First(field.FieldName(nil)) }

func (e *Errors[T]) Add(field Attribute[T], message string) {
	e.AddCode(field, "invalid", message)
}

func (e *Errors[T]) AddCode(field Attribute[T], code, message string) {
	e.issues = append(e.issues, Issue{Field: field.FieldName(nil), Code: code, Message: message})
}

func (e *Errors[T]) AddBase(code, message string) {
	e.issues = append(e.issues, Issue{Code: code, Message: message})
}

func (e *Errors[T]) Require(field TypedField[T, string], value, message string) {
	if strings.TrimSpace(value) == "" {
		e.AddCode(field, "blank", message)
	}
}
