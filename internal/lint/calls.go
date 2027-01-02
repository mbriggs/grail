package lint

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"
)

const recordPath = "github.com/mbriggs/grail/record"

func recordPackage(p string) bool {
	return p == recordPath || p == recordPath+"/pg" || p == recordPath+"/sqlite"
}

func owner(info *types.Info, id *ast.Ident) string {
	if info != nil {
		if obj := info.ObjectOf(id); obj != nil && obj.Pkg() != nil {
			return obj.Pkg().Path()
		}
	}
	return ""
}

func driverCall(info *types.Info, sel *ast.SelectorExpr) bool {
	p := owner(info, sel.Sel)
	return recordPackage(p) || p == "database/sql" || strings.HasPrefix(p, "github.com/jackc/pgx/") ||
		strings.HasPrefix(p, "github.com/jackc/pgconn")
}

func selector(expr ast.Expr) *ast.SelectorExpr {
	switch f := ast.Unparen(expr).(type) {
	case *ast.IndexExpr:
		return selector(f.X)
	case *ast.IndexListExpr:
		return selector(f.X)
	case *ast.SelectorExpr:
		return f
	}
	return nil
}

func (c *checker) calls(view bool) {
	ast.PreorderStack(c.file, nil, func(node ast.Node, stack []ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel := selector(call.Fun)
		if sel == nil {
			return true
		}
		name := sel.Sel.Name
		if _, discarded := stack[len(stack)-1].(*ast.ExprStmt); discarded && c.relation(call, sel) {
			c.report(sel.Sel.Pos(), "[discarded-relation] "+name+" returns a new relation; assign or chain the result")
		}
		if c.info != nil {
			c.recordForm(sel)
			c.untrackedSave(call, sel)
		}
		if !c.operation(call, sel) {
			return true
		}
		inLoop, helper := callScope(stack)
		if view || helper {
			c.report(sel.Sel.Pos(), "[view-database] load data before rendering instead of calling "+name+" in a view helper")
		}
		if inLoop && readOperation(name) && !c.perKeyRead(sel) {
			advice := "preload or batch the lookup"
			if name == "Exists" || name == "Count" {
				advice = "for conditions on the same rows, use record.Matches or record.Counts, which ask once"
			}
			c.report(sel.Sel.Pos(), "[query-in-loop] "+name+" can issue a query per iteration; "+advice)
		}
		return true
	})
}

func callScope(stack []ast.Node) (inLoop, helper bool) {

	for i, parent := range slices.Backward(stack) {
		switch n := parent.(type) {
		case *ast.FuncDecl:
			helper = helper || helperReceiver(n)
		case *ast.RangeStmt:
			inLoop = inLoop || stack[i+1] == n.Body
		case *ast.ForStmt:
			// Open-ended retry and polling loops do not iterate a collection.
			inLoop = inLoop || n.Cond != nil && stack[i+1] == n.Body
		}
	}
	return inLoop, helper
}

func helperReceiver(n *ast.FuncDecl) bool {
	if n.Recv == nil || len(n.Recv.List) == 0 {
		return false
	}
	recv := n.Recv.List[0].Type
	if ptr, ok := recv.(*ast.StarExpr); ok {
		recv = ptr.X
	}
	id, ok := recv.(*ast.Ident)
	return ok && (strings.HasSuffix(id.Name, "Helper") || strings.HasSuffix(id.Name, "Helpers"))
}

// A deliberate per-key read needs a reason directly above the call.
func (c *checker) perKeyRead(sel *ast.SelectorExpr) bool {
	return c.ignored(sel.Sel.Pos(), "query-in-loop")
}

func (c *checker) ignored(pos token.Pos, rule string) bool {
	line := c.files.PositionFor(pos, false).Line
	for _, group := range c.file.Comments {
		if c.files.PositionFor(group.End(), false).Line != line-1 {
			continue
		}
		last := group.List[len(group.List)-1]
		reason, ok := strings.CutPrefix(last.Text, "//grail:ignore "+rule+" ")
		return ok && strings.TrimSpace(reason) != ""
	}
	return false
}

func (c *checker) relation(call *ast.CallExpr, sel *ast.SelectorExpr) bool {
	p := owner(c.info, sel.Sel)
	if !recordPackage(p) {
		return false
	}
	result, ok := types.Unalias(c.info.TypeOf(call)).(*types.Named)
	if !ok || result.Obj().Pkg() == nil {
		return false
	}
	name := result.Obj().Name()
	return result.Obj().Pkg().Path() == recordPath && (name == "Collection" || name == "Relation")
}

func readOperation(name string) bool {
	switch name {
	case "All", "Count", "Exists", "Take", "First", "FirstN", "Last", "LastN",
		"Find", "FindMany", "FindEach", "FindInBatches", "Sole", "InBatches", "One", "Many", "Pick", "Pluck", "Scan",
		"Query", "QueryContext", "QueryRow", "QueryRowContext", "Get", "Select":
		return true
	}
	return false
}

func (c *checker) operation(call *ast.CallExpr, sel *ast.SelectorExpr) bool {
	if c.info == nil {
		return false
	}
	name := sel.Sel.Name
	switch name {
	case "Transaction", "TransactionFunc", "TransactionTx":
		if recordPackage(owner(c.info, sel.Sel)) {
			c.transaction(call, sel)
		}
		return false
	case "Exec", "ExecContext", "Query", "QueryContext", "QueryRow", "QueryRowContext", "Prepare", "PrepareContext":
		return len(call.Args) > 0 && driverCall(c.info, sel)
	}
	// Generated table methods live in application packages. Their second
	// parameter identifies them even when the table has a custom name.
	sig, ok := c.info.TypeOf(call.Fun).(*types.Signature)
	if !ok || sig.Params().Len() < 2 {
		return false
	}
	db, ok := types.Unalias(sig.Params().At(1).Type()).(*types.Named)
	return ok && db.Obj().Pkg() != nil && recordPackage(db.Obj().Pkg().Path()) && (db.Obj().Name() == "DB" || db.Obj().Name() == "Execer")
}

// The outer handle is the receiver of db.Transaction(ctx, fn) and the
// second argument of record.Transaction(ctx, db, fn).
func (c *checker) transaction(call *ast.CallExpr, sel *ast.SelectorExpr) {
	if len(call.Args) < 2 {
		return
	}
	fn, ok := ast.Unparen(call.Args[len(call.Args)-1]).(*ast.FuncLit)
	if !ok {
		return
	}
	db := sel.X
	if c.info.Selections[sel] == nil {
		db = call.Args[1]
	}
	var tx *ast.Ident
	if len(fn.Type.Params.List) > 0 && len(fn.Type.Params.List[0].Names) > 0 {
		tx = fn.Type.Params.List[0].Names[0]
	}
	hooks := map[*ast.FuncLit]bool{}
	ast.Inspect(fn.Body, func(node ast.Node) bool {
		if lit, ok := node.(*ast.FuncLit); ok {
			return !hooks[lit]
		}
		use, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel := selector(use.Fun)
		if hook := c.transactionHook(sel, use); hook != nil {
			hooks[hook] = true
		}
		if sel != nil && outbound(owner(c.info, sel.Sel), sel.Sel.Name) {
			c.report(sel.Pos(), "[network-in-transaction] schedule external work after commit")
		}
		if sel != nil && c.sameHandle(sel.X, db) {
			c.report(sel.Sel.Pos(), "[transaction-escape] use the transaction instead of the outer database handle")
		}
		// A helper may take both handles for work scheduled after commit.
		for _, arg := range use.Args {
			if tx != nil && c.sameHandle(arg, tx) {
				return true
			}
		}
		for _, arg := range use.Args {
			if c.sameHandle(arg, db) {
				c.report(arg.Pos(), "[transaction-escape] pass the transaction instead of the outer database handle")
			}
		}
		return true
	})
}

func (c *checker) transactionHook(sel *ast.SelectorExpr, use *ast.CallExpr) *ast.FuncLit {
	if sel == nil || len(use.Args) == 0 {
		return nil
	}
	pkg := owner(c.info, sel.Sel)
	if !recordPackage(pkg) && pkg != recordPath+"/internal/txhooks" {
		return nil
	}
	index := len(use.Args) - 1
	switch sel.Sel.Name {
	case "AfterAllTransactionsCommit":
		index = 0
	case "AfterCommit", "AfterRollback":
	default:
		return nil
	}
	hook, _ := ast.Unparen(use.Args[index]).(*ast.FuncLit)
	return hook
}

func (c *checker) sameHandle(a, b ast.Expr) bool {
	switch x := ast.Unparen(a).(type) {
	case *ast.Ident:
		y, ok := ast.Unparen(b).(*ast.Ident)
		return ok && c.info.ObjectOf(x) != nil && c.info.ObjectOf(x) == c.info.ObjectOf(y)
	case *ast.SelectorExpr:
		y, ok := ast.Unparen(b).(*ast.SelectorExpr)
		return ok && x.Sel.Name == y.Sel.Name && c.sameHandle(x.X, y.X)
	}
	return false
}
