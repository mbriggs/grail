package arel

import (
	"errors"
	"slices"
)

// CreateWith adds attributes used only when the select supplies creation
// values. Later values win. No arguments clears the explicit attributes.
func (q Select[T]) CreateWith(fields ...Assignment[T]) Select[T] {
	if len(fields) == 0 {
		q.core.createWith = nil
	} else {
		q.core.createWith = append(slices.Clip(q.core.createWith), unwrapAssigns(fields)...)
	}
	return q
}

// ScopeForCreate returns the base table's literal equality attributes and
// explicit creation values. It never executes the query or parses SQL.
func (q Select[T]) ScopeForCreate(schema, table string) ([]Assignment[T], error) {
	fields, err := q.core.creationFields(schema, table, false)
	if err != nil {
		return nil, err
	}
	// Scope literals name a single destination column across all input
	// rows. Give each one its own reusable slot and keep expressions intact
	// so the database still evaluates e.g. random() once per row.
	for i := range fields {
		if fields[i].expression == nil {
			fields[i].expression = value(fields[i].value)
		}
	}
	return wrapAssigns[T](fields), nil
}

// LookupFields requires every lookup condition to have an insertable value.
// CreateWith supplies defaults only for columns outside the lookup key.
func (q Select[T]) LookupFields(schema, table string) ([]Assignment[T], error) {
	fields, err := q.core.lookupFields(schema, table)
	if err != nil {
		return nil, err
	}
	return wrapAssigns[T](fields), nil
}

func (q selectCore) lookupFields(schema, table string) ([]assignCore, error) {
	if len(q.filters) == 0 || q.limit != nil || q.offset != nil || q.lock != "" || q.distinct || len(q.distinctOn) > 0 || q.grouped() {
		return nil, errors.New("arel: lookup requires an unpaginated equality scope")
	}
	return q.creationFields(schema, table, true)
}

//go:noinline
func (q selectCore) creationFields(schema, table string, lookup bool) ([]assignCore, error) {
	if err := q.validateCreationScope(schema, table); err != nil {
		return nil, err
	}
	var out []assignCore
	positions := map[string]int{}
	duplicate := false
	merge := func(a assignCore) {
		if i, ok := positions[a.name]; ok {
			duplicate = true
			out[i] = a
		} else {
			positions[a.name] = len(out)
			out = append(out, a)
		}
	}
	for _, p := range q.filters {
		if p.write == nil {
			return nil, errors.New("arel: missing creation predicate")
		}
		complete := p.eachEquality != nil && p.eachEquality(merge)
		if lookup && (!complete || duplicate) {
			return nil, errors.New("arel: lookup requires distinct columns with only literal equality or IS NULL conditions")
		}
	}
	keyCount := len(out)
	for _, a := range q.createWith {
		if i, ok := positions[a.name]; lookup && ok && i < keyCount {
			continue
		}
		merge(a)
	}
	return out, nil
}

func (q selectCore) validateCreationScope(schema, table string) error {
	if q.from.name == "" || q.from.name != table || q.from.schema != schema || q.derived != nil || q.from.function || len(q.ctes) > 0 {
		return errors.New("arel: creation scope must use the destination table")
	}
	if q.incompleteKey {
		return errors.New("arel: incomplete association key for creation")
	}
	for _, j := range q.joins {
		if !j.parent {
			return errors.New("arel: cannot create from a joined or through scope")
		}
	}
	return nil
}
