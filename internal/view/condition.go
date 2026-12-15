package view

import (
	"go/ast"
	"go/token"
	"reflect"
)

// Conditions have a smaller grammar than Go. Keep the boolean operators
// in the template pipeline so and/or evaluate their operands lazily.
func (s scope) condition(x ast.Expr) string {
	switch n := ast.Unparen(x).(type) {
	case *ast.UnaryExpr:
		if n.Op == token.NOT {
			return "(not " + s.condition(n.X) + ")"
		}
	case *ast.BinaryExpr:
		switch n.Op {
		case token.LAND:
			return "(and " + s.condition(n.X) + " " + s.condition(n.Y) + ")"
		case token.LOR:
			return "(or " + s.condition(n.X) + " " + s.condition(n.Y) + ")"
		case token.EQL, token.NEQ, token.GTR:
			return s.comparison(n)
		}
	}
	v := s.expr(ast.Unparen(x))
	if v.typ.Kind() != reflect.Bool {
		reject("condition requires bool, got %v", v.typ)
	}
	return v.code
}

// Support presence checks used by the applications. General comparisons
// would also need Go's rules for constants, conversions and comparability.
func (s scope) comparison(n *ast.BinaryExpr) string {
	left, right := ast.Unparen(n.X), ast.Unparen(n.Y)
	lit, _ := right.(*ast.BasicLit)
	zero := lit != nil && lit.Kind == token.INT && lit.Value == "0"
	if zero {
		// Template truth for a collection is exactly len(collection) > 0.
		if arg, ok := s.lengthArg(left); ok {
			return nonempty(arg, n.Op)
		}
	}
	v := s.expr(left)
	kind := v.typ.Kind()
	if zero && kind >= reflect.Int && kind <= reflect.Uintptr {
		if n.Op == token.GTR {
			return "(gt " + v.code + " 0)"
		}
		return nonempty(v.code, n.Op)
	}
	if n.Op != token.GTR && lit != nil && lit.Kind == token.STRING && lit.Value == `""` && kind == reflect.String {
		return nonempty(v.code, n.Op)
	}
	if id, ok := right.(*ast.Ident); ok && id.Name == "nil" && n.Op != token.GTR {
		switch kind {
		case reflect.Pointer, reflect.Slice, reflect.Map:
			// A non-nil empty slice needs a real nil comparison.
			if n.Op == token.NEQ {
				return "(ne " + v.code + " nil)"
			}
			return "(eq " + v.code + " nil)"
		}
	}
	reject("unsupported comparison for %v", v.typ)
	return ""
}

func nonempty(code string, op token.Token) string {
	if op == token.EQL {
		return "(not " + code + ")"
	}
	return code
}
