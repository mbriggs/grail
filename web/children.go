package web

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
)

// ChildForms matches indexed form rows against a collection loaded for
// this parent. Load the complete authorized collection in the write
// transaction. The caller still owns validation and persistence.
type ChildForms[T any] struct {
	ID   func(T) int64
	Rows params.Indexed
}

// Child keeps the submitted position for error paths even when HTML
// redisplay follows the original collection's order.
type Child[T any] struct {
	Submitted *params.IndexedRow
	Original  T
	Form      Form[T]
	Scope     string
	ID        int64
	Remove    bool
}

// Parse binds a top-level child collection directly from the submitted
// controls. Use Bind with Nested for descendants.
func (c ChildForms[T]) Parse(prefix string, old []T, values url.Values) ([]Child[T], error) {
	rows, err := c.Rows.Parse(prefix, values)
	if err != nil {
		return nil, err
	}
	return c.Bind(prefix, old, rows, false)
}

// Bind accepts rows parsed with Rows. Include id and _destroy in the
// allowlist for editable existing rows. A missing ID denotes an addition.
// Reject duplicates and foreign IDs even when deleting the parent.
func (c ChildForms[T]) Bind(prefix string, old []T, rows []params.IndexedRow, parentRemoved bool) ([]Child[T], error) {
	if len(rows) > c.Rows.Limit {
		return nil, params.ErrIndexed
	}
	owned, out, loadErr := c.existing(old)
	if loadErr != nil {
		return nil, loadErr
	}
	for i := range rows {
		row := &rows[i]
		id, remove, blank, err := childControls(row)
		if err != nil {
			return nil, err
		}
		if id == 0 {
			if parentRemoved || blank || remove {
				continue
			}
			if len(out) >= c.Rows.Limit {
				return nil, params.ErrIndexed
			}
			out = append(out, Child[T]{Submitted: row})
			continue
		}
		j, ok := owned[id]
		if !ok {
			return nil, params.ErrRowConflict
		}
		if out[j].Submitted != nil {
			return nil, params.ErrIndexed
		}
		out[j].Submitted = row
		out[j].Remove = remove
	}
	for i := range out {
		out[i].prepare(fmt.Sprintf("%s[%d]", prefix, i), parentRemoved)
	}
	return out, nil
}

func childControls(row *params.IndexedRow) (int64, bool, bool, error) {
	var id int64
	var remove bool
	var err error
	if raw := row.Values["id"]; len(raw) > 0 && (len(raw) != 1 || raw[0] != "") {
		id, err = params.Scalar[int64](raw)
		if err != nil || id < 1 {
			return 0, false, false, params.ErrIndexed
		}
	}
	if raw := row.Values["_destroy"]; len(raw) > 0 {
		if len(raw) == 1 {
			remove, err = params.Scalar[bool](raw)
		} else {
			remove, err = params.Checkbox(raw)
		}
		if err != nil {
			return 0, false, false, params.ErrIndexed
		}
	}
	blank := len(row.Children) == 0
	for name, raw := range row.Values {
		if name == "id" || name == "_destroy" {
			continue
		}
		if len(raw) != 1 {
			// Preserve the hidden fallback and checked value together.
			// Scalar controls still reject this pair during binding.
			if _, err := params.Checkbox(raw); err != nil {
				return 0, false, false, params.ErrIndexed
			}
		}
		if strings.TrimSpace(raw[0]) != "" {
			blank = false
		}
	}
	return id, remove, blank, nil
}

func (r *Child[T]) prepare(scope string, parentRemoved bool) {
	r.Scope = scope
	var v url.Values
	if r.Submitted != nil && !parentRemoved && !r.Remove {
		v = url.Values{}
		for name, raw := range r.Submitted.Values {
			if name != "id" && name != "_destroy" {
				v[scope+"["+name+"]"] = raw
			}
		}
	}
	r.Form = NewForm[T](scope, "", 0, v)
	r.Form.partial = r.ID != 0
}

// Removal appends the checkbox after the editable controls.
func (r *Child[T]) Removal(label string) {
	if r.ID != 0 {
		Checkbox(&r.Form, model.Field[T, bool]("_destroy"), label, r.Remove)
	}
}

// Nested returns submitted descendants and their redisplay prefix.
func (r *Child[T]) Nested(name string) (string, []params.IndexedRow) {
	var rows []params.IndexedRow
	if r.Submitted != nil {
		rows = r.Submitted.Children[name]
	}
	return r.Scope + "[" + name + "]", rows
}

func (c ChildForms[T]) existing(old []T) (map[int64]int, []Child[T], error) {
	owned := make(map[int64]int, len(old))
	out := make([]Child[T], len(old))
	for i, v := range old {
		id := c.ID(v)
		if _, dup := owned[id]; id <= 0 || dup {
			return nil, nil, params.ErrIndexed
		}
		owned[id] = i
		out[i] = Child[T]{ID: id, Original: v}
	}
	return owned, out, nil
}
