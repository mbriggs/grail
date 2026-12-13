package arel

import (
	"errors"
	"slices"
)

func (p Predicate[T]) withEquality(a Assignment[T]) Predicate[T] {
	match := p.write
	p.eachEquality = func(yield func(Assignment[T], node)) bool { yield(a, match); return true }
	return p
}

// CreateWith adds attributes used only when the select supplies creation
// values. Later values win. No arguments clears the explicit attributes.
func (q Select[T]) CreateWith(fields ...Assignment[T]) Select[T] {
	if len(fields) == 0 {
		q.createWith = nil
	} else {
		q.createWith = append(slices.Clip(q.createWith), fields...)
	}
	return q
}

// ScopeForCreate returns the base table's literal equality attributes and
// explicit creation values. It never executes the query or parses SQL.
func (q Select[T]) ScopeForCreate(schema, table string) ([]Assignment[T], error) {
	return q.creationFields(schema, table, false)
}

// LookupFields requires every lookup condition to have an insertable value.
// CreateWith supplies defaults only for columns outside the lookup key.
func (q Select[T]) LookupFields(schema, table string) ([]Assignment[T], error) {
	if len(q.filters) == 0 || q.limit != nil || q.offset != nil || q.lock != "" || q.distinct || len(q.distinctOn) > 0 || len(q.group) > 0 || len(q.having) > 0 {
		return nil, errors.New("arel: lookup requires an unpaginated equality scope")
	}
	return q.creationFields(schema, table, true)
}

func (q Select[T]) creationFields(schema, table string, lookup bool) ([]Assignment[T], error) {
	if q.from.name == "" || q.from.name != table || q.from.schema != schema || q.derived != nil || q.from.function || len(q.ctes) > 0 {
		return nil, errors.New("arel: creation scope must use the destination table")
	}
	if q.incompleteKey {
		return nil, errors.New("arel: incomplete association key for creation")
	}
	for _, j := range q.joins {
		if !j.parent {
			return nil, errors.New("arel: cannot create from a joined or through scope")
		}
	}
	var out []Assignment[T]
	positions := map[string]int{}
	duplicate := false
	merge := func(a Assignment[T], _ node) {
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
		merge(a, nil)
	}
	return out, nil
}
