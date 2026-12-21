package ast

import "errors"

func (q SelectCore) LookupFields(schema, table string) ([]AssignCore, error) {
	if len(q.Filters) == 0 || q.Limit != nil || q.Offset != nil || q.Lock != "" || q.Distinct || len(q.DistinctOn) > 0 || q.Grouped() {
		return nil, errors.New("arel: lookup requires an unpaginated equality scope")
	}
	return q.CreationFields(schema, table, true)
}

//go:noinline
func (q SelectCore) CreationFields(schema, table string, lookup bool) ([]AssignCore, error) {
	if err := q.validateCreationScope(schema, table); err != nil {
		return nil, err
	}
	var out []AssignCore
	positions := map[string]int{}
	duplicate := false
	merge := func(a AssignCore) {
		if i, ok := positions[a.Name]; ok {
			duplicate = true
			out[i] = a
		} else {
			positions[a.Name] = len(out)
			out = append(out, a)
		}
	}
	for _, p := range q.Filters {
		if p.Write == nil {
			return nil, errors.New("arel: missing creation predicate")
		}
		complete := p.eachEquality != nil && p.eachEquality(merge)
		if lookup && (!complete || duplicate) {
			return nil, errors.New("arel: lookup requires distinct columns with only literal equality or IS NULL conditions")
		}
	}
	keyCount := len(out)
	for _, a := range q.CreateWith {
		if i, ok := positions[a.Name]; lookup && ok && i < keyCount {
			continue
		}
		merge(a)
	}
	return out, nil
}

func (q SelectCore) validateCreationScope(schema, table string) error {
	if q.From.Name == "" || q.From.Name != table || q.From.Schema != schema || q.Derived != nil || q.From.Function {
		return errors.New("arel: creation scope must use the destination table")
	}
	if q.incompleteKey {
		return errors.New("arel: incomplete association key for creation")
	}
	for _, j := range q.Joins {
		if !j.parent {
			return errors.New("arel: cannot create from a joined or through scope")
		}
	}
	return nil
}
