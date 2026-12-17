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

// Restrict comparisons to presence checks and string literals. Both sides
// have known compatible types before the template runs.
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
	if n.Op != token.GTR && lit != nil && lit.Kind == token.STRING && kind == reflect.String {
		return equality(v.code, s.expr(lit).code, n.Op)
	}
	if id, ok := right.(*ast.Ident); ok && id.Name == "nil" && n.Op != token.GTR {
		switch kind {
		case reflect.Pointer, reflect.Slice, reflect.Map:
			// A non-nil empty slice needs a real nil comparison.
			return equality(v.code, "nil", n.Op)
		}
	}
	reject("unsupported comparison for %v", v.typ)
	return ""
}

func equality(left, right string, op token.Token) string {
	if op == token.NEQ {
		return "(ne " + left + " " + right + ")"
	}
	return "(eq " + left + " " + right + ")"
}

func nonempty(code string, op token.Token) string {
	if op == token.EQL {
		return "(not " + code + ")"
	}
	return code
}
