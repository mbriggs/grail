package sqlcore

import (
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

// ScopeForCreate returns the base table's literal equality attributes and
// explicit creation values. It never executes the query or parses SQL.
func ScopeForCreate[T any](q arel.Select[T], schema, table string) ([]arel.Assignment[T], error) {
	fields, err := ast.Read(q).CreationFields(schema, table, false)
	if err != nil {
		return nil, err
	}
	// Scope literals name a single destination column across all input
	// rows. Give each one its own reusable slot and keep expressions intact
	// so the database still evaluates e.g. random() once per row.
	for i := range fields {
		if fields[i].Expression == nil {
			fields[i].Expression = ast.Value(fields[i].Value)
		}
	}
	return ast.WrapAll[arel.Assignment[T]](fields), nil
}

// LookupFields requires every lookup condition to have an insertable value.
// CreateWith supplies defaults only for columns outside the lookup key.
func LookupFields[T any](q arel.Select[T], schema, table string) ([]arel.Assignment[T], error) {
	fields, err := ast.Read(q).LookupFields(schema, table)
	if err != nil {
		return nil, err
	}
	return ast.WrapAll[arel.Assignment[T]](fields), nil
}
