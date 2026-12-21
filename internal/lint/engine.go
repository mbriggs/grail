package lint

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"
)

const nestedEngine = "record/internal/"

var engineNames = []string{"record", "record/pg", "record/sqlite", "job", "job/sqlite", "internal/jobrun", "cache", "cache/memory", "cable", "actioncable", "signed", "internal/keyring", "storage", "migrate", "arel", "internal/sqlcore", "internal/sqlcore/ast", "internal/errtree"}

func enginePackage(path string) bool {
	name, ok := strings.CutPrefix(path, "github.com/mbriggs/grail/")
	if !ok {
		return false
	}
	return slices.Contains(engineNames, name) || strings.HasPrefix(name, nestedEngine)
}

func (c *checker) engine() {
	if !enginePackage(c.pkgPath()) {
		return
	}
	ast.PreorderStack(c.file, nil, func(n ast.Node, stack []ast.Node) bool {
		switch v := n.(type) {
		case *ast.ForStmt:
			if !bounded(v.Cond) && !cancelExit(v.Body) {
				c.unbounded(v.For)
			}
		case *ast.RangeStmt:
			if typ := c.info.TypeOf(v.X); typ != nil {
				if _, channel := typ.Underlying().(*types.Chan); channel {
					c.unbounded(v.For)
				}
			}
		case *ast.CallExpr:
			c.engineCall(v, stack)
		}
		return true
	})
}

func (c *checker) unbounded(pos token.Pos) {
	if !c.directive(pos, "//grail:loop daemon", false) {
		c.report(pos, "[unbounded-loop] bound the work or exit on context cancellation")
	}
}

func (c *checker) checkPanic(call *ast.CallExpr) {
	id, ok := ast.Unparen(call.Fun).(*ast.Ident)
	if ok && id.Name == "panic" && c.info.Uses[id] == types.Universe.Lookup("panic") && !c.directive(id.Pos(), "//grail:panic ", true) {
		c.report(id.Pos(), "[engine-panic] use internal/assert for an impossible state or document the API contract")
	}
}

func (c *checker) directive(pos token.Pos, marker string, reason bool) bool {
	for _, group := range c.file.Comments {
		for _, comment := range group.List {
			if c.files.PositionFor(comment.Pos(), false).Line+1 != c.files.PositionFor(pos, false).Line {
				continue
			}
			if reason {
				return strings.HasPrefix(comment.Text, marker) && strings.TrimSpace(strings.TrimPrefix(comment.Text, marker)) != ""
			}
			return comment.Text == marker
		}
	}
	return false
}

func bounded(cond ast.Expr) bool {
	switch v := ast.Unparen(cond).(type) {
	case *ast.BinaryExpr:
		switch v.Op { //nolint:exhaustive // Only relational and logical operators can bound a loop.
		case token.LAND:
			return bounded(v.X) || bounded(v.Y)
		case token.LOR:
			return bounded(v.X) && bounded(v.Y)
		case token.LSS, token.GTR, token.LEQ, token.GEQ:
			return true
		case token.NEQ, token.EQL:
			if method(v.X, "Err") {
				return v.Op == token.EQL
			}
			lit, ok := v.Y.(*ast.BasicLit)
			return ok && v.Op == token.NEQ && (lit.Value == "0" || lit.Value == `""`)
		}
	case *ast.CallExpr:
		return method(v, "Next") || method(v, "Before")
	}
	return false
}

func method(expr ast.Expr, name string) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == name
}

// A cancellation check inside a nested loop or closure cannot bound its parent.
func cancelExit(body *ast.BlockStmt) bool {
	for _, stmt := range body.List {
		switch v := stmt.(type) {
		case *ast.SelectStmt:
			for _, n := range v.Body.List {
				clause := n.(*ast.CommClause)
				recv, ok := clause.Comm.(*ast.ExprStmt)
				if !ok {
					continue
				}
				op, ok := recv.X.(*ast.UnaryExpr)
				if ok && op.Op == token.ARROW && method(op.X, "Done") && returns(clause.Body) {
					return true
				}
			}
		case *ast.IfStmt:
			if checksErr(v) && returns(v.Body.List) {
				return true
			}
		}
	}
	return false
}

func checksErr(stmt *ast.IfStmt) bool {
	cmp, ok := stmt.Cond.(*ast.BinaryExpr)
	if !ok || cmp.Op != token.NEQ || !isNilID(cmp.Y) {
		return false
	}
	if method(cmp.X, "Err") {
		return true
	}
	assign, ok := stmt.Init.(*ast.AssignStmt)
	if !ok || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 || !method(assign.Rhs[0], "Err") {
		return false
	}
	left, ok := assign.Lhs[0].(*ast.Ident)
	id, ident := cmp.X.(*ast.Ident)
	return ok && ident && left.Name == id.Name
}

func isNilID(x ast.Expr) bool { id, ok := x.(*ast.Ident); return ok && id.Name == "nil" }

func returns(stmts []ast.Stmt) bool {
	for _, s := range stmts {
		if _, ok := s.(*ast.ReturnStmt); ok {
			return true
		}
	}
	return false
}
