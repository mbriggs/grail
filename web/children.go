package web

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
)

// ChildForms matches indexed form rows against a collection loaded for
// this parent. Load the complete authorized collection in the write
// transaction. The caller still owns validation and persistence.
type ChildForms[T any] struct {
	ID func(T) int64
	// Checkboxes names controls whose unchecked fallback is blank on a new row.
	Checkboxes []string
	Rows       params.Indexed
}

// Child keeps the submitted position for error paths even when HTML
// redisplay follows the original collection's order.
type Child[T any] struct {
	Original  T
	Submitted *params.IndexedRow
	Scope     string
	Form      Form[T]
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
	matches, err := c.match(old, rows, parentRemoved)
	if err != nil {
		return nil, err
	}
	out := make([]Child[T], len(matches))
	for i, match := range matches {
		out[i].prepare(prefix, i, old, match, parentRemoved)
	}
	return out, nil
}

// Match before allocating forms so the low-level and typed binders can
// each build their own result slice directly in display order.
type childMatch struct {
	submitted *params.IndexedRow
	id        int64
	remove    bool
}

func (c ChildForms[T]) match(old []T, rows []params.IndexedRow, parentRemoved bool) ([]childMatch, error) {
	if len(rows) > c.Rows.Limit {
		return nil, params.ErrIndexed
	}
	owned, out, loadErr := c.existing(old, len(rows))
	if loadErr != nil {
		return nil, loadErr
	}
	for i := range rows {
		row := &rows[i]
		id, remove, blank, err := childControls(row, c.Checkboxes)
		if err != nil {
			return nil, err
		}
		if id == 0 {
			if parentRemoved || blank || remove {
				if err := discardedChildren(row); err != nil {
					return nil, err
				}
				continue
			}
			if len(out) >= c.Rows.Limit {
				return nil, params.ErrIndexed
			}
			out = append(out, childMatch{submitted: row})
			continue
		}
		j, ok := owned[id]
		if !ok {
			return nil, params.ErrRowConflict
		}
		if out[j].submitted != nil {
			return nil, params.ErrIndexed
		}
		out[j].submitted = row
		out[j].remove = remove
	}
	return out, nil
}

// A discarded addition has no owner under which an existing descendant
// could be authorized. It never reaches the caller's descendant binder.
func discardedChildren(row *params.IndexedRow) error {
	for _, rows := range row.Children {
		for i := range rows {
			id, _, _, err := childControls(&rows[i], nil)
			if err != nil {
				return err
			}
			if id != 0 {
				return params.ErrRowConflict
			}
			if err := discardedChildren(&rows[i]); err != nil {
				return err
			}
		}
	}
	return nil
}

func childControls(row *params.IndexedRow, checkboxes []string) (int64, bool, bool, error) {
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
	blank, err := blankChild(row, checkboxes)
	return id, remove, blank, err
}

func blankChild(row *params.IndexedRow, checkboxes []string) (bool, error) {
	blank := len(row.Children) == 0
	for name, raw := range row.Values {
		if name == "id" || name == "_destroy" {
			continue
		}
		if len(raw) != 1 {
			// Preserve the hidden fallback and checked value together.
			// Scalar controls still reject this pair during binding.
			if _, err := params.Checkbox(raw); err != nil {
				return false, params.ErrIndexed
			}
		}
		if len(raw) == 1 && raw[0] == "0" && slices.Contains(checkboxes, name) {
			continue
		}
		if strings.TrimSpace(raw[0]) != "" {
			blank = false
		}
	}
	return blank, nil
}

func (r *Child[T]) prepare(prefix string, i int, old []T, m childMatch, parentRemoved bool) {
	r.Submitted, r.ID, r.Remove = m.submitted, m.id, m.remove
	if i < len(old) {
		r.Original = old[i]
	}
	scope := fmt.Sprintf("%s[%d]", prefix, i)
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

// Existing returns the loaded record, or nil for an addition.
func (r *Child[T]) Existing() *T {
	if r.ID == 0 {
		return nil
	}
	return &r.Original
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

func (c ChildForms[T]) existing(old []T, submitted int) (map[int64]int, []childMatch, error) {
	owned := make(map[int64]int, len(old))
	out := make([]childMatch, len(old), max(len(old), submitted))
	for i, v := range old {
		id := c.ID(v)
		if _, dup := owned[id]; id <= 0 || dup {
			return nil, nil, params.ErrIndexed
		}
		owned[id] = i
		out[i].id = id
	}
	return owned, out, nil
}
