package web

import (
	"net/http"
	"reflect"

	"github.com/mbriggs/grail/internal/formvalue"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
)

// ChildOptions names a collection in validation errors and bounds the number
// of submitted rows per parent. A nonempty Remove label permits _destroy.
// Nested maps each wire key to the corresponding child collection's Rows.
type ChildOptions struct {
	Nested map[string]params.Indexed
	Name   string
	Remove string
	Limit  int
}

// ChildRecord keeps the authorized original separate from editable input.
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
	remove   string
	fields   recordFields
	forms    childForms[T]
}

// ChildRecordForm derives the permitted controls and labels from the same
// input tags as RecordForm. T must have an integer ID tagged db:"id".
// Validate may normalize the input. It runs only for submitted, retained
// rows. Missing controls on existing rows preserve their original values.
func ChildRecordForm[T, I any, P interface {
	*I
	Validate() model.Errors[T]
}](options ChildOptions) ChildRecords[T, I] {
	if options.Limit < 1 {
		panic("web: child forms require a positive row limit")
	}
	id := childID[T]()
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
		forms:    childForms[T]{ID: id, Rows: rows, Checkboxes: checkboxes},
		fields:   fields,
		validate: func(in *I) model.Errors[T] { return P(in).Validate() },
		remove:   options.Remove,
	}
}

func childID[T any]() func(T) int64 {
	id, ok := reflect.TypeFor[T]().FieldByName("ID")
	if !ok || len(id.Index) != 1 || id.Tag.Get("db") != "id" || id.Type.Kind() < reflect.Int || id.Type.Kind() > reflect.Int64 {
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
// issues by submitted position. Return structural errors to Failure.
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
	children, err := c.forms.match(old, rows, parentRemoved)
	if err != nil {
		return nil, err
	}
	out := make([]ChildRecord[T, I], len(children))
	for i := range children {
		row := &out[i]
		row.prepare(prefix, i, old, children[i], parentRemoved)
		src, dst := reflect.ValueOf(&row.Original).Elem(), reflect.ValueOf(&row.Input).Elem()
		controls := len(c.fields)
		if c.remove != "" && row.ID != 0 {
			controls++
		}
		row.Form.Fields = make([]Field, 0, controls)
		bindRecord(c.fields, &row.Form, src, dst, nil)
		if c.remove != "" {
			row.Removal(c.remove)
		}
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
	return out, nil
}

func (fields recordFields) changed(src, dst reflect.Value) bool {
	for _, field := range fields {
		a, b := src.Field(field.src), dst.Field(field.dst)
		if _, ok := field.column.(formvalue.Column[any]); ok {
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
