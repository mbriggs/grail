package lint

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"slices"
)

const assertionPath = "github.com/mbriggs/grail/internal/assert"

// Keep the runtime template compiler independent of x/tools.
func (c *checker) engineCallee(call *ast.CallExpr) types.Object {
	if sel := selector(call.Fun); sel != nil {
		return c.info.ObjectOf(sel.Sel)
	}
	if id, ok := ast.Unparen(call.Fun).(*ast.Ident); ok {
		return c.info.ObjectOf(id)
	}
	return nil
}

func (c *checker) engineCall(call *ast.CallExpr, stack []ast.Node) {
	obj := c.engineCallee(call)
	if obj == nil {
		return
	}
	if obj == types.Universe.Lookup("recover") {
		if !c.directive(call.Pos(), "//grail:recover ", true) && !c.propagates(call, stack) {
			c.report(call.Pos(), "[swallowed-violation] call assert.Rethrow on the recovered value before handling other panics")
		}
		return
	}
	if obj == types.Universe.Lookup("panic") {
		if !c.repanic(call, stack) {
			c.checkPanic(call)
		}
		return
	}
	if obj.Pkg() != nil && obj.Pkg().Path() == assertionPath {
		c.assertion(call, obj.Name(), stack)
	}
}

func (c *checker) assertion(call *ast.CallExpr, name string, stack []ast.Node) {
	if len(call.Args) < 2 {
		return
	}
	args := call.Args[:len(call.Args)-1]
	msg := call.Args[len(args)]
	if v := c.info.Types[msg].Value; v == nil || v.Kind() != constant.String {
		c.report(msg.Pos(), "[engine-assert-message] use a constant string")
	}
	if name == "NotNil" {
		if insideLoop(stack) {
			c.report(call.Pos(), "[engine-assert-purity] keep reflective NotNil outside loops")
		}
		return
	}
	for _, arg := range args {
		for n := range ast.Preorder(arg) {
			if fn, ok := n.(*ast.CallExpr); ok && !c.pureCall(fn) {
				c.report(fn.Pos(), "[engine-assert-purity] evaluate calls before checking the invariant")
				return
			}
		}
	}
}
func insideLoop(stack []ast.Node) bool {
	for _, n := range slices.Backward(stack) {
		switch n.(type) {
		case *ast.FuncLit, *ast.FuncDecl:
			return false
		case *ast.ForStmt, *ast.RangeStmt:
			return true
		}
	}
	return false
}
func (c *checker) pureCall(fn *ast.CallExpr) bool {
	if c.info.Types[fn.Fun].IsType() {
		return true
	}
	if b, ok := c.engineCallee(fn).(*types.Builtin); ok {
		switch b.Name() {
		case "len", "cap", "min", "max", "real", "imag", "complex":
			return true
		}
	}
	return false
}

// Only accept the first statement on the recovered path. An unrelated
// Rethrow elsewhere in the same function cannot protect this recovery.
func (c *checker) propagates(call *ast.CallExpr, stack []ast.Node) bool {
	if len(stack) < 2 {
		return false
	}
	parent := stack[len(stack)-1]
	if direct, ok := parent.(*ast.CallExpr); ok {
		return c.rethrow(direct, call)
	}
	assign, ok := parent.(*ast.AssignStmt)
	if !ok || len(assign.Lhs) != 1 {
		return false
	}
	stmt := nextRecoveryStmt(assign, stack[len(stack)-2])
	switch next := stmt.(type) {
	case *ast.ExprStmt:
		fn, ok := next.X.(*ast.CallExpr)
		return ok && c.rethrow(fn, assign.Lhs[0])
	case *ast.IfStmt:
		return c.guardedPanic(next, assign.Lhs[0])
	}
	return false
}

func nextRecoveryStmt(assign *ast.AssignStmt, parent ast.Node) ast.Stmt {
	switch block := parent.(type) {
	case *ast.IfStmt:
		if len(block.Body.List) > 0 && nonNilBranch(block.Cond, assign.Lhs[0]) {
			return block.Body.List[0]
		}
	case *ast.BlockStmt:
		i := slices.Index(block.List, ast.Stmt(assign))
		if i >= 0 && i+1 < len(block.List) {
			return block.List[i+1]
		}
	}
	return nil
}

func nonNilBranch(cond, x ast.Expr) bool {
	cmp, ok := cond.(*ast.BinaryExpr)
	id, ident := x.(*ast.Ident)
	if !ok || !ident || cmp.Op != token.NEQ || !isNilID(cmp.Y) {
		return false
	}
	lhs, ok := cmp.X.(*ast.Ident)
	return ok && lhs.Name == id.Name
}

func (c *checker) rethrow(fn *ast.CallExpr, value ast.Expr) bool {
	obj := c.engineCallee(fn)
	return obj != nil && obj.Pkg() != nil && obj.Pkg().Path() == assertionPath && obj.Name() == "Rethrow" && len(fn.Args) == 1 && c.sameValue(fn.Args[0], value)
}
func (c *checker) sameValue(a, b ast.Expr) bool {
	if a == b {
		return true
	}
	x, ok := a.(*ast.Ident)
	y, valid := b.(*ast.Ident)
	return ok && valid && c.info.ObjectOf(x) == c.info.ObjectOf(y)
}

func (c *checker) guardedPanic(stmt *ast.IfStmt, value ast.Expr) bool {
	a, ok := stmt.Init.(*ast.AssignStmt)
	if !ok || len(a.Lhs) != 2 || len(a.Rhs) != 1 || !c.sameValue(stmt.Cond, a.Lhs[1]) {
		return false
	}
	test, ok := a.Rhs[0].(*ast.TypeAssertExpr)
	if !ok || !c.sameValue(value, test.X) || !isViolation(c.info.TypeOf(test.Type)) {
		return false
	}
	return c.panicsWith(stmt.Body, value, a.Lhs[0])
}
func isViolation(typ types.Type) bool {
	n, ok := typ.(*types.Named)
	return ok && isNamedType(n, assertionPath, "Violation")
}
func (c *checker) panicsWith(body *ast.BlockStmt, a, b ast.Expr) bool {
	if len(body.List) == 0 {
		return false
	}
	stmt, ok := body.List[0].(*ast.ExprStmt)
	if !ok {
		return false
	}
	fn, ok := stmt.X.(*ast.CallExpr)
	return ok && c.engineCallee(fn) == types.Universe.Lookup("panic") && len(fn.Args) == 1 && (c.sameValue(fn.Args[0], a) || c.sameValue(fn.Args[0], b))
}
func (c *checker) repanic(fn *ast.CallExpr, stack []ast.Node) bool {
	if len(stack) < 3 || len(fn.Args) != 1 {
		return false
	}
	stmt, ok := stack[len(stack)-3].(*ast.IfStmt)
	if !ok {
		return false
	}
	a, ok := stmt.Init.(*ast.AssignStmt)
	if !ok || len(a.Rhs) != 1 {
		return false
	}
	check, ok := a.Rhs[0].(*ast.TypeAssertExpr)
	return ok && c.guardedPanic(stmt, check.X)
}
