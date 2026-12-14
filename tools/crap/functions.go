package main

import (
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/token"
	"path"
)

// Go reports nested literal blocks in the enclosing function's profile.
// Split at body boundaries, leaving construction of a callback in its caller.
func fileFunctions(fset *token.FileSet, file *ast.File, name string, src []byte) []funcScore {
	var out []funcScore
	pkg := path.Dir(name)
	var visit func(ast.Node, string, int)
	visit = func(root ast.Node, prefix string, parent int) {
		ordinal := 0
		ast.Inspect(root, func(node ast.Node) bool {
			var body *ast.BlockStmt
			var short, literalID string
			switch fn := node.(type) {
			case *ast.FuncDecl:
				if fn.Body == nil {
					return false
				}
				body, short = fn.Body, formatFuncName(fn)
			case *ast.ValueSpec:
				if parent >= 0 {
					return true
				}
				for i, v := range fn.Values {
					if i < len(fn.Names) {
						visit(v, fn.Names[i].Name, -1)
					}
				}
				return false
			case *ast.FuncLit:
				body = fn.Body
				// An unrelated closure can inherit a deleted sibling's ordinal.
				digest := sha256.Sum256(src[fset.Position(fn.Pos()).Offset:fset.Position(fn.End()).Offset])
				literalID = fmt.Sprintf("@%x", digest[:8])
				ordinal++
				short = fmt.Sprintf("%s.func%d", prefix, ordinal)
				if node == root && parent < 0 {
					short = prefix
				}
			default:
				return true
			}
			start, end := fset.Position(node.Pos()), fset.Position(body.End())
			if parent >= 0 {
				left := fset.Position(body.Lbrace)
				out[parent].children = append(out[parent].children, covBlockKey{startLine: left.Line, startCol: left.Column, endLine: end.Line, endCol: end.Column})
			}
			symbol := short
			if pkg != "." {
				symbol = pkg + "." + short
			}
			out = append(out, funcScore{file: name, symbol: symbol, shortName: short, literalID: literalID,
				startLine: start.Line, startCol: start.Column, endLine: end.Line, endCol: end.Column,
				cc: cyclomaticComplexity(body)})
			visit(body, short, len(out)-1)
			return false
		})
	}
	visit(file, "", -1)
	return out
}
