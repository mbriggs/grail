package arel

import (
	"slices"

	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

// CreateWith adds attributes used only when the select supplies creation
// values. Later values win. No arguments clears the explicit attributes.
func (q Select[T]) CreateWith(fields ...Assignment[T]) Select[T] {
	if len(fields) == 0 {
		q.edit().CreateWith = nil
	} else {
		q.edit().CreateWith = append(slices.Clip(ast.Read(q).CreateWith), ast.ReadAll(fields)...)
	}
	return q
}
