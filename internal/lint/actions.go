package lint

import (
	"go/ast"
	"go/types"
	"slices"
)

// unusedActions finds exported methods with the shape of an action, on a controller whose
// actions this package binds, that nothing in the package mentions. Such a method has no
// route, which only shows when somebody asks for its page.
func (c *checker) unusedActions() {
	var bound map[types.Object]bool
	for _, decl := range c.file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || !fn.Name.IsExported() {
			continue
		}
		method, ok := c.info.Defs[fn.Name].(*types.Func)
		if !ok || !actionShape(method.Signature()) {
			continue
		}
		if bound == nil {
			bound = c.boundControllers()
		}
		if method.Signature().Recv() == nil {
			continue // Half-written code, in an editor.
		}
		on := named(method.Signature().Recv().Type())
		if on == nil || !bound[on.Obj()] || c.mentioned(method) || c.ignored(fn.Pos(), "unused-action") {
			continue
		}
		c.report(fn.Name.Pos(), "[unused-action] no route uses "+on.Obj().Name()+"."+fn.Name.Name+". Name it where this controller binds its actions, or make it unexported if it isn't one")
	}
}

// actionShape allows the IDs and versions that web.WithID and its relatives pass.
func actionShape(sig *types.Signature) bool {
	if sig.Params().Len() == 0 || sig.Results().Len() != 2 {
		return false
	}
	for i := 1; i < sig.Params().Len(); i++ {
		if id, plain := sig.Params().At(i).Type().Underlying().(*types.Basic); !plain || id.Info()&types.IsInteger == 0 {
			return false
		}
	}
	return types.TypeString(sig.Params().At(0).Type(), nil) == "context.Context" &&
		types.Identical(sig.Results().At(1).Type(), types.Universe.Lookup("error").Type())
}

func (c *checker) boundControllers() map[types.Object]bool {
	bound := map[types.Object]bool{}
	for _, file := range c.pkg {
		for node := range ast.Preorder(file) {
			list, ok := node.(*ast.CompositeLit)
			if !ok {
				continue
			}
			typ, ok := types.Unalias(c.info.TypeOf(list)).(*types.Named)
			if !ok || typ.Obj().Pkg() == nil || typ.Obj().Pkg().Path() != "github.com/mbriggs/grail/web" || typ.Obj().Name() != "Methods" || typ.TypeArgs().Len() != 1 {
				continue
			}
			if controller := named(typ.TypeArgs().At(0)); controller != nil {
				bound[controller.Obj()] = true
			}
		}
	}
	return bound
}

// mentioned also counts an interface with the method, which may be how the controller is used.
func (c *checker) mentioned(method *types.Func) bool {
	for _, value := range c.info.Types {
		if value.Type == nil {
			continue
		}
		if sig, ok := value.Type.Underlying().(*types.Signature); ok {
			for param := range sig.Params().Variables() {
				if asks(param.Type(), method) {
					return true
				}
			}
		}
		if asks(value.Type, method) {
			return true
		}
	}
	for _, used := range c.info.Uses {
		if fn, ok := used.(*types.Func); ok && fn.Origin() == method {
			return true
		}
	}
	return false
}

func asks(typ types.Type, method *types.Func) bool {
	face, ok := typ.Underlying().(*types.Interface)
	if !ok {
		return false
	}
	return slices.ContainsFunc(slices.Collect(face.Methods()), func(m *types.Func) bool { return m.Name() == method.Name() }) &&
		types.Implements(method.Signature().Recv().Type(), face)
}
