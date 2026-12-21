package sqlcore

import (
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

// LimitedCount counts at most maxRows results from the existing page.
// Counting outside the select keeps DISTINCT and grouped results intact.
func LimitedCount[T any](src arel.Scope[T], maxRows int) arel.Projection[int64] {
	pq := ast.LimitedCountCore(ast.Read(arel.Query(src)), maxRows)
	data := ast.Projection[int64]{Query: pq}
	if pq.EmptyInput {
		data.Constant = func() (int64, error) { return 0, nil }
	}
	return ast.Wrap[arel.Projection[int64]](data)
}
