package sqlcore

import (
	"fmt"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

// WhereAssociationKey keeps the child columns for creation when SQLite
// needs a parent join to apply the referenced key's collation and affinity.
func WhereAssociationKey[T any](q arel.Select[T], source string, columns []string, key []arel.Argument, foreign []string) arel.Select[T] {
	return ast.Wrap[arel.Select[T]](ast.WhereAssociationKey(ast.Read(q), source, columns, key, foreign))
}

// KeyPage reports the expected number of results and the first requested
// key to send. Explicit ordering pages the matching rows in SQL. Otherwise
// the caller slices the input keys and restores their order after the read.
func KeyPage[T any](q arel.Select[T], size int) (query arel.Select[T], start, count int, err error) {
	core, start, count, err := ast.Read(q).KeyPage(size)
	return ast.Wrap[arel.Select[T]](core), start, count, err
}

// MatchKeysFor projects each key's zero-based position before the record.
// PostgreSQL compares complete tuples in their declared types. SQLite names
// VALUES columns column1, column2, ... and disallows an alias column list.
func MatchKeysFor[T any](q arel.Select[T], d arel.Dialect, source string, columns []string, keys [][]arel.Argument, collations ...string) (string, []any, error) {
	return ast.MatchKeysFor(ast.Read(q), d, source, columns, keys, collations...)
}

// InTuples compares every key as a unit. Each position is a separate
// parameter so PostgreSQL can infer its type from the corresponding column.
func InTuples[T any](columns []arel.Expr[T, any], keys [][]any) arel.Predicate[T] {
	fields := make([]ast.Node, len(columns))
	for i, col := range columns {
		fields[i] = ast.Read(col).Write
	}
	p := ast.InTuplesPred(fields, keys)
	p.Local = true
	for _, col := range columns {
		p.Local = p.Local && ast.Read(col).Local
	}
	return ast.Wrap[arel.Predicate[T]](p)
}

// AssociationCount counts matching rows for the current outer row. The
// correlation belongs inside the scoped query so DISTINCT applies per owner.
func AssociationCount[T, R any](q arel.Select[R], source string, parent, foreign []string) arel.Expr[T, int64] {
	return ast.Wrap[arel.Expr[T, int64]](ast.Expression[int64]{Write: ast.AssocCountNode(ast.Read(q), source, parent, foreign, false)})
}

// ReferencedCount correlates a through query whose outer row holds the
// foreign key. SQLite must compare using the intermediate parent's rules.
func ReferencedCount[T, R any](q arel.Select[R], source string, foreign, parent []string) arel.Expr[T, int64] {
	return ast.Wrap[arel.Expr[T, int64]](ast.Expression[int64]{Write: ast.AssocCountNode(ast.Read(q), source, foreign, parent, true)})
}

// InvalidPredicate propagates a scope construction error to statement compilation.
func InvalidPredicate[T any](err error) arel.Predicate[T] {
	return ast.Wrap[arel.Predicate[T]](ast.InvalidPredCore(err))
}

// InKeyQuery compares a complete key against a result set. The derived table
// keeps the inner query's page and DISTINCT ON selection intact. Skip NULL
// identities so negating this predicate cannot poison every comparison.
func InKeyQuery[T any](fields []arel.Expr[T, any], src arel.Scope[T]) arel.Predicate[T] {
	if len(fields) == 0 || src == nil {
		return InvalidPredicate[T](fmt.Errorf("arel: missing key or source"))
	}
	cols := make([]ast.Node, len(fields))
	for i, field := range fields {
		cols[i] = ast.Read(field).Write
	}
	return ast.Wrap[arel.Predicate[T]](ast.InKeyQueryPred(cols, ast.Read(arel.Query(src))))
}

func HashArguments(args []arel.Argument) uint64 { return ast.HashArguments(args) }
