package lint

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strings"
)

func (c *checker) security() {
	pkg := c.pkgPath()
	c.checkPublicCache()
	c.checkSecurityCalls(pkg)
}

func (c *checker) pkgPath() string {
	for _, decl := range c.file.Decls {
		if path := declPkgPath(c.info, decl); path != "" {
			return path
		}
	}
	return ""
}

func declPkgPath(info *types.Info, decl ast.Decl) string {
	switch d := decl.(type) {
	case *ast.FuncDecl:
		return identPkgPath(info, d.Name)
	case *ast.GenDecl:
		for _, spec := range d.Specs {
			switch s := spec.(type) {
			case *ast.TypeSpec:
				if p := identPkgPath(info, s.Name); p != "" {
					return p
				}
			case *ast.ValueSpec:
				for _, name := range s.Names {
					if p := identPkgPath(info, name); p != "" {
						return p
					}
				}
			}
		}
	}
	return ""
}

func identPkgPath(info *types.Info, id *ast.Ident) string {
	if obj := info.Defs[id]; obj != nil && obj.Pkg() != nil {
		return obj.Pkg().Path()
	}
	return ""
}

func frameworkHTMLPackage(path string) bool {
	switch path {
	case "github.com/mbriggs/grail/richtext", "github.com/mbriggs/grail/web", "github.com/mbriggs/grail/internal/view":
		return true
	}
	return false
}

func frameworkSQLPackage(path string) bool {
	name, ok := strings.CutPrefix(path, "github.com/mbriggs/grail/")
	if !ok {
		return false
	}
	switch name {
	case "cmd/grail", "internal/testdb", "testdb", "testdb/pg", "job",
		"record", "record/pg", "record/sqlite", "migrate", "schema", "cache", "cable":
		return true
	}
	return false
}

func (c *checker) setsPublicCacheHeader(sel *ast.SelectorExpr, args []ast.Expr) bool {
	if (sel.Sel.Name != "Set" && sel.Sel.Name != "Add") || owner(c.info, sel.Sel) != "net/http" || len(args) < 2 {
		return false
	}
	return strings.EqualFold(c.constString(args[0]), "cache-control") &&
		strings.Contains(strings.ToLower(c.constString(args[1])), "public")
}

func (c *checker) checkSecurityCalls(pkg string) {
	skipHTML := frameworkHTMLPackage(pkg)
	skipSQL := frameworkSQLPackage(pkg)
	ast.PreorderStack(c.file, nil, func(n ast.Node, stack []ast.Node) bool {
		switch x := n.(type) {
		case *ast.CallExpr:
			c.checkOutboundCall(x)
			if !skipHTML {
				c.checkRawHTML(x)
			}
			if !skipSQL {
				c.checkDynamicSQL(x)
			}
			c.checkRedirect(x, stack)
			c.checkReadAllBody(x, stack)
		case *ast.SelectorExpr:
			c.checkDefaultClient(x, stack)
		case *ast.CompositeLit:
			c.checkUnboundedClient(x)
			c.checkUnboundedLimit(x)
		}
		return true
	})
}

func (c *checker) checkDefaultClient(sel *ast.SelectorExpr, stack []ast.Node) {
	if sel.Sel.Name != "DefaultClient" || owner(c.info, sel.Sel) != "net/http" || c.ignored(sel.Pos(), "unbounded-outbound-http") {
		return
	}
	if len(stack) > 0 {
		if parent, ok := stack[len(stack)-1].(*ast.SelectorExpr); ok && parent.Sel.Name == "CloseIdleConnections" {
			return
		}
	}
	c.report(sel.Pos(), "[unbounded-outbound-http] use publichttp.Options or a configured http.Client with a timeout")
}

func (c *checker) checkOutboundCall(call *ast.CallExpr) {
	sel := selector(call.Fun)
	if sel == nil || c.info.Selections[sel] != nil || owner(c.info, sel.Sel) != "net/http" || c.ignored(sel.Pos(), "unbounded-outbound-http") {
		return
	}
	switch sel.Sel.Name {
	case "Get", "Post", "Head", "PostForm":
		c.report(sel.Pos(), "[unbounded-outbound-http] use publichttp.Options or a configured http.Client with a timeout")
	}
}

func (c *checker) checkUnboundedClient(lit *ast.CompositeLit) {
	typ, ok := types.Unalias(c.info.TypeOf(lit)).(*types.Named)
	if !ok || !isNamedType(typ, "net/http", "Client") || c.ignored(lit.Pos(), "unbounded-outbound-http") {
		return
	}
	if !hasAnyField(lit, "Timeout", "Transport") {
		c.report(lit.Pos(), "[unbounded-outbound-http] set Timeout or a bounded Transport on http.Client")
	}
}

func hasAnyField(lit *ast.CompositeLit, names ...string) bool {
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			return true
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			continue
		}
		for _, name := range names {
			if key.Name == name {
				return true
			}
		}
	}
	return false
}

func (c *checker) checkUnboundedLimit(lit *ast.CompositeLit) {
	typ, ok := types.Unalias(c.info.TypeOf(lit)).(*types.Named)
	if !ok || !isNamedType(typ, "github.com/mbriggs/grail/web", "FormProtection") {
		return
	}
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			continue
		}
		if (key.Name == "MaxBytes" || key.Name == "MaxMultipartBytes") && c.unboundedLimitValue(kv.Value) && !c.ignored(kv.Pos(), "unbounded-request-body") {
			c.report(kv.Pos(), "[unbounded-request-body] use a finite positive byte limit for "+key.Name)
		}
	}
}

func (c *checker) unboundedLimitValue(expr ast.Expr) bool {
	v := c.info.Types[expr].Value
	if v == nil || v.Kind() != constant.Int {
		return false
	}
	n, ok := constant.Int64Val(v)
	return ok && (n < 0 || n == 1<<63-1)
}

func (c *checker) checkReadAllBody(call *ast.CallExpr, stack []ast.Node) {
	sel := selector(call.Fun)
	if sel == nil || c.info.Selections[sel] != nil || sel.Sel.Name != "ReadAll" || owner(c.info, sel.Sel) != "io" || len(call.Args) != 1 || c.ignored(sel.Pos(), "unbounded-request-body") {
		return
	}
	arg := selector(call.Args[0])
	if arg == nil || arg.Sel.Name != "Body" || !isHTTPRequest(c.info.TypeOf(arg.X)) {
		return
	}
	if !c.hasBodyBound(stack, call.Args[0], call.Pos()) {
		c.report(sel.Pos(), "[unbounded-request-body] bound r.Body with http.MaxBytesReader before io.ReadAll")
	}
}

func isHTTPRequest(t types.Type) bool {
	if t == nil {
		return false
	}
	named, ok := types.Unalias(deref(t)).(*types.Named)
	return ok && isNamedType(named, "net/http", "Request")
}

// hasBodyBound finds a bound that the function puts on this body before it reads it. A
// limited reader bounds nothing until it replaces the body.
func (c *checker) hasBodyBound(stack []ast.Node, target ast.Expr, read token.Pos) bool {
	body := enclosingFuncBody(stack)
	if body == nil {
		return false
	}
	for node := range ast.Preorder(body) {
		if node.Pos() >= read {
			continue
		}
		switch x := node.(type) {
		case *ast.CallExpr:
			if c.readsForm(x) {
				return true
			}
		case *ast.AssignStmt:
			for i, left := range x.Lhs {
				if len(x.Rhs) == len(x.Lhs) && c.sameHandle(left, target) && c.limitsReader(x.Rhs[i]) {
					return true
				}
			}
		}
	}
	return false
}

func enclosingFuncBody(stack []ast.Node) *ast.BlockStmt {
	for i := len(stack) - 1; i >= 0; i-- {
		switch fn := stack[i].(type) {
		case *ast.FuncDecl:
			return fn.Body
		case *ast.FuncLit:
			return fn.Body
		}
	}
	return nil
}

// readsForm reports a call to web.Token, which reads the form within FormProtection's limit.
func (c *checker) readsForm(call *ast.CallExpr) bool {
	id, ok := ast.Unparen(call.Fun).(*ast.Ident)
	if sel := selector(call.Fun); sel != nil {
		id, ok = sel.Sel, true
	}
	return ok && id.Name == "Token" && owner(c.info, id) == "github.com/mbriggs/grail/web"
}

func (c *checker) limitsReader(expr ast.Expr) bool {
	for node := range ast.Preorder(expr) {
		sel, ok := node.(*ast.SelectorExpr)
		if !ok {
			continue
		}
		switch owner(c.info, sel.Sel) + "." + sel.Sel.Name {
		case "net/http.MaxBytesReader", "io.LimitReader":
			return true
		}
	}
	return false
}

func (c *checker) checkRawHTML(call *ast.CallExpr) {
	if len(call.Args) != 1 || c.ignored(call.Pos(), "raw-html-sink") {
		return
	}
	typ, ok := types.Unalias(c.info.TypeOf(call.Fun)).(*types.Named)
	if !ok || !isNamedType(typ, "html/template", "HTML") {
		return
	}
	arg := ast.Unparen(call.Args[0])
	if c.info.Types[arg].Value != nil || c.safeHTMLArg(arg) {
		return
	}
	c.report(call.Pos(), "[raw-html-sink] avoid converting dynamic strings to template.HTML; render with richtext or templates")
}

func (c *checker) safeHTMLArg(expr ast.Expr) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel := selector(call.Fun)
	if sel == nil {
		return false
	}
	switch owner(c.info, sel.Sel) {
	case "github.com/mbriggs/grail/richtext", "github.com/mbriggs/grail/web", "github.com/mbriggs/grail/internal/view":
		return true
	case "html":
		return sel.Sel.Name == "EscapeString"
	case "html/template":
		return sel.Sel.Name == "HTMLEscapeString"
	}
	return false
}

func (c *checker) checkDynamicSQL(call *ast.CallExpr) {
	sel := selector(call.Fun)
	if sel == nil || len(call.Args) == 0 || c.ignored(sel.Pos(), "dynamic-sql-string") {
		return
	}
	argIndex := sqlQueryArg(c.info, sel, len(call.Args))
	if argIndex < 0 {
		return
	}
	arg := ast.Unparen(call.Args[argIndex])
	if c.info.Types[arg].Value != nil {
		return
	}
	if c.isDynamicString(arg) {
		c.report(arg.Pos(), "[dynamic-sql-string] avoid concatenating or formatting SQL strings; use queries.sql or arel")
	}
}

func sqlQueryArg(info *types.Info, sel *ast.SelectorExpr, argc int) int {
	switch sel.Sel.Name {
	case "QueryContext", "QueryRowContext", "ExecContext", "PrepareContext":
		if argc >= 2 && driverCall(info, sel) {
			return 1
		}
	case "Query", "QueryRow", "Exec", "Prepare":
		if driverCall(info, sel) {
			if argc >= 2 && isContextType(info, sel) {
				return 1
			}
			return 0
		}
	}
	return -1
}

func isContextType(info *types.Info, sel *ast.SelectorExpr) bool {
	sig, ok := info.TypeOf(sel).(*types.Signature)
	if !ok || sig.Params().Len() < 2 {
		return false
	}
	named, ok := types.Unalias(sig.Params().At(0).Type()).(*types.Named)
	return ok && isNamedType(named, "context", "Context")
}

func (c *checker) isDynamicString(expr ast.Expr) bool {
	switch x := ast.Unparen(expr).(type) {
	case *ast.BinaryExpr:
		return x.Op == token.ADD && c.info.Types[x].Value == nil
	case *ast.CallExpr:
		sel := selector(x.Fun)
		return sel != nil && sel.Sel.Name == "Sprintf" && owner(c.info, sel.Sel) == "fmt"
	}
	return false
}

func (c *checker) checkRedirect(call *ast.CallExpr, stack []ast.Node) {
	sel := selector(call.Fun)
	if sel == nil || c.info.Selections[sel] != nil || sel.Sel.Name != "Redirect" || owner(c.info, sel.Sel) != "net/http" || len(call.Args) < 3 {
		return
	}
	target := ast.Unparen(call.Args[2])
	if c.ignored(sel.Pos(), "unsafe-redirect") || c.info.Types[target].Value != nil || c.safeRedirectTarget(target, stack) {
		return
	}
	c.report(target.Pos(), "[unsafe-redirect] validate redirect destinations with web.LocalPath or use Controller.Redirect")
}

func (c *checker) safeRedirectTarget(expr ast.Expr, stack []ast.Node) bool {
	if c.guardedLocalPath(expr, stack) || c.hasSafeLocalPrefix(expr) {
		return true
	}
	return c.isSafeRedirectExpr(expr)
}

func (c *checker) isSafeRedirectExpr(expr ast.Expr) bool {
	switch x := ast.Unparen(expr).(type) {
	case *ast.CallExpr:
		sel := selector(x.Fun)
		if sel == nil || owner(c.info, sel.Sel) != "github.com/mbriggs/grail/web" {
			return false
		}
		return sel.Sel.Name == "ReturnTo" || sel.Sel.Name == "BackPath" || sel.Sel.Name == "Paths"
	case *ast.SelectorExpr:
		return x.Sel.Name == "Action" && owner(c.info, x.Sel) == "github.com/mbriggs/grail/web"
	}
	return false
}

func (c *checker) hasSafeLocalPrefix(expr ast.Expr) bool {
	bin, ok := ast.Unparen(expr).(*ast.BinaryExpr)
	if !ok || bin.Op != token.ADD {
		return false
	}
	left := leftmostAdd(bin.X)
	if prefix := c.constString(left); len(prefix) >= 2 && prefix[0] == '/' && prefix[1] != '/' && prefix[1] != '\\' {
		return true
	}
	return c.isSafeRedirectExpr(left)
}

func leftmostAdd(expr ast.Expr) ast.Expr {
	for {
		bin, ok := ast.Unparen(expr).(*ast.BinaryExpr)
		if !ok || bin.Op != token.ADD {
			return expr
		}
		expr = bin.X
	}
}

func (c *checker) guardedLocalPath(target ast.Expr, stack []ast.Node) bool {
	for i := len(stack) - 1; i >= 0; i-- {
		guard, ok := stack[i].(*ast.IfStmt)
		if !ok || i+1 >= len(stack) || stack[i+1] != guard.Body {
			continue
		}
		if c.checksLocalPath(guard.Cond, target) {
			return true
		}
	}
	return false
}

func (c *checker) checksLocalPath(cond, target ast.Expr) bool {
	switch x := ast.Unparen(cond).(type) {
	case *ast.BinaryExpr:
		return x.Op == token.LAND && (c.checksLocalPath(x.X, target) || c.checksLocalPath(x.Y, target))
	case *ast.CallExpr:
		sel := selector(x.Fun)
		return sel != nil && sel.Sel.Name == "LocalPath" && owner(c.info, sel.Sel) == "github.com/mbriggs/grail/web" &&
			len(x.Args) == 1 && c.sameHandle(x.Args[0], target)
	}
	return false
}

func isNamedType(typ *types.Named, pkg, name string) bool {
	return typ.Obj().Pkg() != nil && typ.Obj().Pkg().Path() == pkg && typ.Obj().Name() == name
}
