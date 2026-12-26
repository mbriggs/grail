package lint

import (
	"go/ast"
	"go/constant"
	"go/types"
	"strings"
)

func (c *checker) filters() {
	methods := map[string]map[string]bool{}
	var groups []*ast.CompositeLit
	for lit := range ast.Preorder(c.file) {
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
			c.collectActions(methods[key], list)
		case "Filters":
			groups = append(groups, list)
		}
	}
	for _, group := range groups {
		typ := c.info.TypeOf(group).(*types.Named).TypeArgs().At(0)
		c.filterGroup(group, typ, methods[typ.String()])
	}
}

// Grail finds filters by method name. Under any other name the method
// compiles and the controller runs without them.
func (c *checker) filterMethods() {
	for _, decl := range c.file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || !similarFilters(fn.Name.Name) || fn.Type.Results == nil || len(fn.Type.Results.List) != 1 {
			continue
		}
		typ, ok := types.Unalias(c.info.TypeOf(fn.Type.Results.List[0].Type)).(*types.Named)
		if ok && typ.Obj().Pkg() != nil && typ.Obj().Pkg().Path() == "github.com/mbriggs/grail/web" && typ.Obj().Name() == "Filters" {
			c.report(fn.Name.Pos(), "[filter-method] Grail only calls Filters; rename "+fn.Name.Name+" or its filters never run")
		}
	}
}

func similarFilters(name string) bool {
	switch strings.ToLower(name) {
	case "filter", "filters", "beforefilter", "beforefilters":
		return name != "Filters"
	}
	return false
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

func (c *checker) collectActions(actions map[string]bool, list *ast.CompositeLit) {
	for _, item := range list.Elts {
		if kv, ok := item.(*ast.KeyValueExpr); ok {
			name := kv.Key.(*ast.Ident).Name
			if name != "Custom" && name != "Member" && name != "Collection" {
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
