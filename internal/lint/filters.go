package lint

import (
	"go/ast"
	"go/constant"
	"go/types"
)

func (c *checker) filters() {
	methods := map[string]map[string]bool{}
	var groups []*ast.CompositeLit
	pages := map[ast.Expr]bool{}
	for lit := range ast.Preorder(c.file) {
		if call, ok := lit.(*ast.CallExpr); ok {
			c.pageMethods(call, pages)
			continue
		}
		list, ok := lit.(*ast.CompositeLit)
		if !ok {
			continue
		}
		typ, ok := c.info.TypeOf(list).(*types.Named)
		if !ok || typ.Obj().Pkg() == nil || typ.Obj().Pkg().Path() != "github.com/mbriggs/grail/web" || typ.TypeArgs().Len() != 1 {
			continue
		}
		switch typ.Obj().Name() {
		case "Methods":
			key := typ.TypeArgs().At(0).String()
			if methods[key] == nil {
				methods[key] = map[string]bool{}
			}
			c.collectActions(methods[key], list, pages[list])
		case "Filters":
			groups = append(groups, list)
		}
	}
	for _, group := range groups {
		typ := c.info.TypeOf(group).(*types.Named).TypeArgs().At(0)
		c.filterGroup(group, typ, methods[typ.String()])
	}
}

func baseController(t types.Type) bool {
	n, ok := types.Unalias(deref(t)).(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == "github.com/mbriggs/grail/web" && n.Obj().Name() == "Controller"
}

func inheritedFilters(typ types.Type) bool {
	// An embedded controller can supply filters declared in another package.
	if ptr, ok := typ.(*types.Pointer); ok {
		typ = ptr.Elem()
	}
	row, ok := typ.Underlying().(*types.Struct)
	if !ok {
		return true
	}
	inherited := false
	for i := range row.NumFields() {
		field := row.Field(i)
		if field.Embedded() && isController(types.Unalias(deref(field.Type()))) && !baseController(field.Type()) {
			inherited = true
		}
	}
	return inherited
}

func (c *checker) filterGroup(group *ast.CompositeLit, typ types.Type, actions map[string]bool) {
	inherited := inheritedFilters(typ)
	names := map[string]bool{}
	for _, item := range group.Elts {
		lit, ok := item.(*ast.CompositeLit)
		if !ok {
			inherited = true
			continue
		}
		for _, elem := range lit.Elts {
			kv, ok := elem.(*ast.KeyValueExpr)
			if !ok {
				inherited = true
				continue
			}
			switch kv.Key.(*ast.Ident).Name {
			case "Name":
				name := c.constString(kv.Value)
				if name == "" {
					inherited = true
				}
				names[name] = true
			case "Skip":
				if name := c.constString(kv.Value); name != "" && !inherited && !names[name] {
					c.report(kv.Value.Pos(), "[filter-references] unknown filter "+name)
				}
			case "Only", "Except":
				c.selectorNames(kv.Value, actions)
			}
		}
	}
}
func (c *checker) constString(expr ast.Expr) string {
	v := c.info.Types[expr].Value
	if v == nil || v.Kind() != constant.String {
		return ""
	}
	return constant.StringVal(v)
}
func (c *checker) selectorNames(expr ast.Expr, actions map[string]bool) {
	list, ok := expr.(*ast.CompositeLit)
	if !ok || actions == nil || actions[""] {
		return
	}
	for _, item := range list.Elts {
		if name := c.constString(item); name != "" && !actions[name] {
			c.report(item.Pos(), "[filter-references] unknown action "+name)
		}
	}
}

func (c *checker) pageMethods(call *ast.CallExpr, pages map[ast.Expr]bool) {
	sel := selector(call.Fun)
	if sel != nil && sel.Sel.Name == "BindPages" && len(call.Args) >= 5 && owner(c.info, sel.Sel) == "github.com/mbriggs/grail/web" {
		pages[ast.Unparen(call.Args[4])] = true
	}
}

func (c *checker) collectActions(actions map[string]bool, list *ast.CompositeLit, pages bool) {
	if pages {
		for _, action := range []string{"Index", "Show", "New", "Edit"} {
			actions[action] = true
		}
	}
	for _, item := range list.Elts {
		if kv, ok := item.(*ast.KeyValueExpr); ok {
			name := kv.Key.(*ast.Ident).Name
			if name != "Custom" {
				actions[name] = true
				continue
			}
			custom, ok := ast.Unparen(kv.Value).(*ast.CompositeLit)
			if !ok {
				actions[""] = true
				continue
			}
			for _, entry := range custom.Elts {
				if pair, ok := entry.(*ast.KeyValueExpr); ok {
					actions[c.constString(pair.Key)] = true
				}
			}
		}
	}
}

func deref(t types.Type) types.Type {
	if ptr, ok := types.Unalias(t).(*types.Pointer); ok {
		return ptr.Elem()
	}
	return t
}
