package lint

import (
	"go/ast"
	"go/types"
	"slices"
)

const webPackage = "github.com/mbriggs/grail/web"

// selected says which actions a filter covers. Unknown selectors could mean any of them.
type selected struct {
	only, except []string
	hasOnly      bool
	unknown      bool
}

func (s selected) has(action string) bool {
	return !s.unknown && (!s.hasOnly || slices.Contains(s.only, action)) && !slices.Contains(s.except, action)
}

type declaredFilter struct {
	before     ast.Expr
	name, skip string
	selected
	around bool
}

// checkPublicCache reports an action that sets public caching while a sign-in filter still
// runs before it. A shared cache would then hand one visitor's page to the next.
func (c *checker) checkPublicCache() {
	var declared map[string][]declaredFilter
	for _, decl := range c.file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || len(fn.Recv.List) == 0 || fn.Body == nil || !fn.Name.IsExported() {
			continue
		}
		recv := c.info.TypeOf(fn.Recv.List[0].Type)
		if recv == nil || !inheritedFilters(recv) {
			continue
		}
		if declared == nil {
			declared = c.declaredFilters()
		}
		if !c.skipsSignIn(declared, recv, fn.Name.Name) {
			c.scanPublicCache(fn.Body)
		}
	}
}

// sources are the package's files, or this one alone if the caller has no others.
func (c *checker) sources() []*ast.File {
	if len(c.pkg) > 0 {
		return c.pkg
	}
	return []*ast.File{c.file}
}

// declaredFilters has the filters of each controller in this package, by its type.
func (c *checker) declaredFilters() map[string][]declaredFilter {
	declared := map[string][]declaredFilter{}
	for _, file := range c.sources() {
		for node := range ast.Preorder(file) {
			list, ok := node.(*ast.CompositeLit)
			if !ok {
				continue
			}
			typ := c.filterList(list)
			if typ == nil {
				continue
			}
			key := deref(typ.TypeArgs().At(0)).String()
			for _, item := range list.Elts {
				f := declaredFilter{before: item} // Something else makes this one, so nobody can read it.
				if lit, ok := item.(*ast.CompositeLit); ok {
					f = c.declaredFilter(lit)
				}
				declared[key] = append(declared[key], f)
			}
		}
	}
	return declared
}

// filterList returns the type of a web.Filters literal, and nil for any other expression.
func (c *checker) filterList(expr ast.Expr) *types.Named {
	list, ok := ast.Unparen(expr).(*ast.CompositeLit)
	if !ok {
		return nil
	}
	typ, ok := types.Unalias(c.info.TypeOf(list)).(*types.Named)
	if !ok || !isNamedType(typ, webPackage, "Filters") || typ.TypeArgs().Len() != 1 {
		return nil
	}
	return typ
}

func (c *checker) declaredFilter(lit *ast.CompositeLit) declaredFilter {
	var f declaredFilter
	for _, elem := range lit.Elts {
		kv, ok := elem.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		id, ok := kv.Key.(*ast.Ident)
		if !ok {
			continue
		}
		readable := true
		switch id.Name {
		case "Name":
			f.name = c.constString(kv.Value)
		case "Skip":
			f.skip = c.constString(kv.Value)
		case "Before":
			f.before = kv.Value
		case "Around":
			f.around = true
		case "Only":
			f.hasOnly = true
			f.only, readable = c.stringSlice(kv.Value)
		case "Except":
			f.except, readable = c.stringSlice(kv.Value)
		}
		f.unknown = f.unknown || !readable
	}
	return f
}

// stringSlice reports whether it could read every string.
func (c *checker) stringSlice(expr ast.Expr) ([]string, bool) {
	list, ok := ast.Unparen(expr).(*ast.CompositeLit)
	if !ok {
		return nil, false
	}
	var out []string
	for _, item := range list.Elts {
		s := c.constString(item)
		if s == "" {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// skipsSignIn reports whether an action goes without every sign-in filter that its
// controller inherits. A controller can skip one for those that embed it. If none can be
// found because a parent or its filter is in another package, any skipped filter will do.
func (c *checker) skipsSignIn(declared map[string][]declaredFilter, recv types.Type, action string) bool {
	below := declared[deref(recv).String()]
	skipped := func(name string) bool {
		return slices.ContainsFunc(below, func(f declaredFilter) bool {
			return f.skip != "" && (name == "" || f.skip == name) && f.has(action)
		})
	}
	hidden := false
	for _, parent := range parentControllers(recv) {
		hidden = hidden || !c.listsFilters(parent)
		for _, f := range declared[parent.String()] {
			hidden = hidden || f.around // It can send people anywhere.
			if f.before == nil {
				continue
			}
			sends, readable := c.sendsToSignIn(f.before)
			hidden = hidden || !readable
			if !sends {
				continue
			}
			if applies := f.unknown || f.has(action); applies && (f.name == "" || !skipped(f.name)) {
				return false
			}
		}
		below = slices.Concat(below, declared[parent.String()])
	}
	return !hidden || skipped("")
}

// listsFilters reports whether the package under check declares a controller, and with all
// its filters in one list. An appended one would go unnoticed.
func (c *checker) listsFilters(controller types.Type) bool {
	named, ok := controller.(*types.Named)
	if !ok || !slices.ContainsFunc(c.sources(), func(file *ast.File) bool {
		return file.FileStart <= named.Obj().Pos() && named.Obj().Pos() < file.FileEnd
	}) {
		return false
	}
	for method := range named.Methods() {
		if method.Name() != "Filters" {
			continue
		}
		body, ok := c.functionBody(method).(*ast.BlockStmt)
		if !ok || len(body.List) != 1 {
			return false
		}
		result, ok := body.List[0].(*ast.ReturnStmt)
		if !ok || len(result.Results) != 1 {
			return false
		}
		return c.filterList(result.Results[0]) != nil
	}
	return true
}

func parentControllers(typ types.Type) []types.Type {
	row, ok := deref(typ).Underlying().(*types.Struct)
	if !ok {
		return nil
	}
	var parents []types.Type
	for i := range row.NumFields() {
		field := row.Field(i)
		if t := types.Unalias(deref(field.Type())); field.Embedded() && isController(t) && !baseController(t) {
			parents = append(append(parents, t), parentControllers(t)...)
		}
	}
	return parents
}

// sendsToSignIn recognizes a sign-in filter by what it does, since an application picks its
// name. It follows calls within the package, and can't read a filter from another one.
func (c *checker) sendsToSignIn(before ast.Expr) (sends, readable bool) {
	var body ast.Node
	switch x := ast.Unparen(before).(type) {
	case *ast.FuncLit:
		body = x.Body
	case *ast.Ident:
		body = c.functionBody(c.info.ObjectOf(x))
	case *ast.SelectorExpr:
		body = c.functionBody(c.info.ObjectOf(x.Sel))
	}
	if body == nil {
		return false, false
	}
	return c.redirectsToLogin(body, map[ast.Node]bool{}), true
}

func (c *checker) redirectsToLogin(body ast.Node, seen map[ast.Node]bool) bool {
	seen[body] = true
	for node := range ast.Preorder(body) {
		id, ok := node.(*ast.Ident)
		if !ok {
			continue
		}
		if id.Name == "RedirectToLogin" && owner(c.info, id) == webPackage {
			return true
		}
		if called := c.functionBody(c.info.ObjectOf(id)); called != nil && !seen[called] && c.redirectsToLogin(called, seen) {
			return true
		}
	}
	return false
}

func (c *checker) functionBody(fn types.Object) ast.Node {
	if _, ok := fn.(*types.Func); !ok {
		return nil
	}
	for _, file := range c.sources() {
		for _, decl := range file.Decls {
			if d, ok := decl.(*ast.FuncDecl); ok && d.Body != nil && c.info.Defs[d.Name] == fn {
				return d.Body
			}
		}
	}
	return nil
}

func (c *checker) scanPublicCache(body *ast.BlockStmt) {
	for node := range ast.Preorder(body) {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			continue
		}
		sel := selector(call.Fun)
		if sel == nil || c.ignored(sel.Pos(), "public-cache-on-auth") {
			continue
		}
		if c.cachesPublicly(sel) {
			c.report(sel.Pos(), "[public-cache-on-auth] skip the sign-in filter for this action before setting public caching")
			continue
		}
		if c.setsPublicCacheHeader(sel, call.Args) {
			c.report(sel.Pos(), "[public-cache-on-auth] skip the sign-in filter for this action before setting Cache-Control: public")
		}
	}
}

func (c *checker) cachesPublicly(sel *ast.SelectorExpr) bool {
	if owner(c.info, sel.Sel) != webPackage {
		return false
	}
	if sel.Sel.Name == "RevalidatePublic" {
		return true
	}
	method := c.info.Selections[sel]
	if method == nil {
		return false
	}
	typ, ok := types.Unalias(deref(method.Recv())).(*types.Named)
	return ok && isNamedType(typ, webPackage, "PublicCache")
}
