package web

import (
	"errors"
	"net/http"
	"reflect"
	"strconv"
	"time"

	"github.com/mbriggs/grail/internal/formvalue"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
)

// ChildOptions names a collection in validation errors and bounds the number
// of submitted rows per parent. A nonempty Remove label permits _destroy.
// Nested maps each wire key to the corresponding child collection's Rows.
// EditOnly refuses a row without an ID, which would otherwise add a record.
type ChildOptions struct {
	Nested map[string]params.Indexed
	Name   string
	Remove string
	Limit  int

	EditOnly bool
}

// ChildRecord keeps the authorized original separate from editable input.
// If T and I are the same type, Input starts as a copy of Original, with its ID.
// Check the parent's errors before saving any rows.
type ChildRecord[T, I any] struct {
	Input     I
	Original  T
	Submitted *params.IndexedRow
	Scope     string
	Form      Form[T]
	ID        int64
	Remove    bool
	Changed   bool
}

// ChildRecords is the reusable binding plan built by ChildRecordForm.
type ChildRecords[T, I any] struct {
	validate func(*I) model.Errors[T]
	zone     *time.Location
	remove   string
	same     bool
	fields   recordFields
	forms    childForms[T]
}

// WithZone returns a copy of the plan for timestamps on the clocks of a zone, as
// [FormTarget.WithZone] does for a whole form. Each level of children has its own.
func (c ChildRecords[T, I]) WithZone(zone *time.Location) ChildRecords[T, I] {
	c.zone = zone
	return c
}

// ChildRecordForm derives the permitted controls and labels from the same
// input tags as RecordForm. T must have an integer ID tagged db:"id". The tag is
// optional if I is also T.
// If I has a method Validate() model.Errors[T], it may normalize the input. It runs only
// for submitted, retained rows. Missing controls on existing rows preserve their
// original values.
func ChildRecordForm[T, I any](options ChildOptions) ChildRecords[T, I] {
	if options.Limit < 1 {
		panic("web: child forms require a positive row limit")
	}
	same := reflect.TypeFor[T]() == reflect.TypeFor[I]()
	id := childID[T](same)
	validate := childValidation[T, I]()
	if !formvalue.ValidName(options.Name) {
		panic("web: invalid record form")
	}
	fields := recordControls(reflect.TypeFor[T](), reflect.TypeFor[I]())
	rows := params.Indexed{IssueName: options.Name, Limit: options.Limit, Nested: options.Nested, Fields: []string{"id"}}
	if options.Remove != "" {
		rows.Fields = append(rows.Fields, "_destroy")
	}
	var checkboxes []string
	for _, field := range fields {
		if reflect.TypeFor[I]().Field(field.dst).Type.Kind() == reflect.Bool {
			checkboxes = append(checkboxes, field.name)
		}
		if field.name == "id" || field.name == "_destroy" {
			panic("web: reserved child field " + field.name)
		}
		rows.Fields = append(rows.Fields, field.name)
	}
	for _, name := range rows.Fields {
		if _, ok := rows.Nested[name]; ok {
			panic("web: ambiguous nested field " + name)
		}
	}
	return ChildRecords[T, I]{
		forms:    childForms[T]{ID: id, Rows: rows, Checkboxes: checkboxes, EditOnly: options.EditOnly},
		fields:   fields,
		validate: validate,
		remove:   options.Remove,
		same:     same,
	}
}

type childValidator[T any] interface{ Validate() model.Errors[T] }

// childValidation refuses a Validate that would never run, such as one that returns an error.
func childValidation[T, I any]() func(*I) model.Errors[T] {
	if _, ok := any(new(I)).(childValidator[T]); ok {
		return func(in *I) model.Errors[T] { return any(in).(childValidator[T]).Validate() }
	}
	if _, ok := reflect.TypeFor[*I]().MethodByName("Validate"); ok {
		panic("web: Validate on " + reflect.TypeFor[I]().String() + " must return " + reflect.TypeFor[model.Errors[T]]().String())
	}
	return func(*I) model.Errors[T] { return model.Errors[T]{} }
}

func childID[T any](same bool) func(T) int64 {
	id, ok := reflect.TypeFor[T]().FieldByName("ID")
	tag := id.Tag.Get("db")
	if !ok || len(id.Index) != 1 || tag != "id" && !(same && tag == "") || id.Type.Kind() < reflect.Int || id.Type.Kind() > reflect.Int64 {
		panic("web: child forms require an integer ID column")
	}
	index := id.Index[0]
	return func(row T) int64 { return reflect.ValueOf(row).Field(index).Int() }
}

// Rows supplies the indexed schema for a parent collection's Nested option.
func (c ChildRecords[T, I]) Rows() params.Indexed { return c.forms.Rows }

type childIssues interface{ Import(string, ...model.Issue) }

// Parse binds a collection from a request parsed by FormProtection, or displays old
// for a nil request. Pass the parent's *model.Errors to collect validation
// issues by submitted position. With nil, Parse returns those issues as an error. To show
// the page again, pass some and check each row's Form. Return structural errors to Failure.
//
// params.ErrRowConflict means that a submitted row is gone or belongs elsewhere. Parse then
// still returns the other rows as typed, to show the page again. Save them only if losing
// the rest is right.
func (c ChildRecords[T, I]) Parse(prefix string, old []T, r *http.Request, issues childIssues) ([]ChildRecord[T, I], error) {
	values, err := textValues(r, prefix)
	if err != nil {
		return nil, err
	}
	rows, err := c.forms.Rows.Parse(prefix, values)
	if err != nil {
		return nil, err
	}
	return c.Bind(prefix, old, rows, false, issues)
}

// Bind checks descendants returned by ChildRecord.Nested against the authorized
// rows of their own parent. Bind even when the parent is being removed.
func (c ChildRecords[T, I]) Bind(prefix string, old []T, rows []params.IndexedRow, parentRemoved bool, issues childIssues) ([]ChildRecord[T, I], error) {
	if c.remove == "" {
		for i := range rows {
			if rows[i].Values.Has("_destroy") {
				return nil, params.ErrIndexed
			}
		}
	}
	children, conflict := c.forms.match(old, rows, parentRemoved)
	if conflict != nil && !errors.Is(conflict, params.ErrRowConflict) {
		return nil, conflict
	}
	var unread model.Errors[T]
	if issues == nil {
		issues = &unread
	}
	out := make([]ChildRecord[T, I], len(children))
	for i := range children {
		row := &out[i]
		row.prepare(prefix, i, old, children[i], parentRemoved)
		src, dst := c.bindFields(row)
		if row.Submitted == nil || parentRemoved {
			continue
		}
		if row.Remove {
			row.Changed = true
			continue
		}
		row.Form.AddErrors(c.validate(&row.Input))
		issues.Import(row.Submitted.IssuePath(), row.Form.Issues...)
		row.Changed = row.ID == 0 || c.fields.changed(src, dst)
	}
	if err := unread.Err(); err != nil {
		return out, invalidRows{err}
	}
	return out, conflict
}

// invalidRows is for a caller that took no issues, so that it can't save a rejected field.
type invalidRows struct{ error }

func (e invalidRows) Unwrap() error { return e.error }

func (c ChildRecords[T, I]) bindFields(row *ChildRecord[T, I]) (src, dst reflect.Value) {
	src, dst = reflect.ValueOf(&row.Original).Elem(), reflect.ValueOf(&row.Input).Elem()
	if c.same {
		dst.Set(src)
	}
	controls := len(c.fields)
	if c.remove != "" && row.ID != 0 {
		controls++
	}
	row.Form.Fields = make([]Field, 0, controls)
	row.Form.FormTarget = row.Form.WithZone(c.zone)
	bindRecord(c.fields, &row.Form, src, dst)
	if c.remove != "" {
		row.Removal(c.remove)
	}
	return src, dst
}

func (fields recordFields) changed(src, dst reflect.Value) bool {
	for _, field := range fields {
		a, b := src.Field(field.src), dst.Field(field.dst)
		if field.formatted {
			if formvalue.Text(a) != formvalue.Text(b) {
				return true
			}
			continue
		}
		if a.Kind() == reflect.Pointer {
			a, b = a.Elem(), b.Elem()
		}
		if !a.Equal(b) {
			return true
		}
	}
	return false
}

// A ChildRecord can stand for its Form in FieldsFor.
func (r ChildRecord[T, I]) names() []string                  { return r.Form.names() }
func (r ChildRecord[T, I]) boundSummary() []string           { return r.Form.boundSummary() }
func (r ChildRecord[T, I]) Field(name string) (Field, error) { return r.Form.Field(name) }

func (r ChildRecord[T, I]) identity() (name, id string) {
	if r.ID == 0 {
		return "", ""
	}
	return r.Scope + "[id]", strconv.FormatInt(r.ID, 10)
}
