package sqlcore

import (
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

// Name returns the database identifier of a typed column.
func Name[T any](field arel.Target[T]) string { return field.Name() }

func assignmentTerm[T any](v arel.Term[T]) ast.Node {
	var write ast.Node
	if v != nil {
		write = nodes([]arel.Term[T]{v})[0]
	}
	if write == nil {
		write = ast.MissingAssignNode
	}
	return write
}

func ColumnSetWhen[T any](name string, unchanged arel.Predicate[T], fallback arel.Term[T]) arel.Assignment[T] {
	return ast.Wrap[arel.Assignment[T]](ast.AssignCore{Name: name, Expression: ast.CaseFinishNode([]ast.Node{ast.CaseWhen(ast.Read(unchanged).Write, ast.ColumnNode(name))}, assignmentTerm(fallback))})
}

func ColumnSetKey[T any](name string, arg arel.Argument) arel.Assignment[T] {
	return ast.Wrap[arel.Assignment[T]](ast.AssignCore{Name: name, Expression: ast.KeyValueNode(ast.Read(arg))})
}

func ColumnEqualKey[T any](name string, arg arel.Argument) arel.Predicate[T] {
	return ast.Wrap[arel.Predicate[T]](ast.PredCore{Local: true, Write: ast.Comparison(ast.ColumnNode(name), " = ", ast.KeyValueNode(ast.Read(arg)))})
}

func ForeignKeyJoinEqual[T any](parentSource, parentCol, childSource, childCol string) arel.Predicate[T] {
	return ast.Wrap[arel.Predicate[T]](ast.FkEqualPred(ast.KeyNode(parentSource, parentCol), ast.KeyNode(childSource, childCol)))
}
