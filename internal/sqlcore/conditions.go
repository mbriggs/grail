package sqlcore

import (
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

// ConditionCounts selects one count per name, in the order of names.
func ConditionCounts[T any](src arel.Scope[T], names []string, tests map[string]arel.Predicate[T]) (arel.Select[T], error) {
	q, err := ast.ConditionCounts(ast.Read(arel.Query(src)), conditions(names, tests))
	return ast.Wrap[arel.Select[T]](q), err
}

// ConditionRows selects the key of each row, then one flag per name.
func ConditionRows[T any](src arel.Scope[T], key arel.Term[T], names []string, tests map[string]arel.Predicate[T]) (arel.Select[T], error) {
	q, err := ast.ConditionRows(ast.Read(arel.Query(src)), nodes([]arel.Term[T]{key})[0], conditions(names, tests))
	return ast.Wrap[arel.Select[T]](q), err
}

func conditions[T any](names []string, tests map[string]arel.Predicate[T]) []ast.Condition {
	out := make([]ast.Condition, len(names))
	for i, name := range names {
		out[i] = ast.Condition{Name: name, Test: ast.Read(tests[name])}
	}
	return out
}
