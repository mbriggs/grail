package view

import (
	"go/ast"
	"go/token"
	"reflect"
	"slices"
	"strconv"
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
		switch {
		case n.Op == token.LAND:
			return "(and " + s.condition(n.X) + " " + s.condition(n.Y) + ")"
		case n.Op == token.LOR:
			return "(or " + s.condition(n.X) + " " + s.condition(n.Y) + ")"
		case isComparison(n.Op):
			return s.comparison(n)
		}
	}
	v := s.expr(ast.Unparen(x))
	if v.typ.Kind() != reflect.Bool {
		reject("condition requires bool, got %v", v.typ)
	}
	return v.code
}

// A literal reaches text/template as an int. Keep its spelling and range
// unambiguous in both the Go expression and the generated pipeline.
func decimal(lit *ast.BasicLit) (int64, bool) {
	if lit.Kind != token.INT {
		return 0, false
	}
	n, err := strconv.ParseInt(lit.Value, 10, strconv.IntSize)
	return n, err == nil && strconv.FormatInt(n, 10) == lit.Value
}

func fitsInteger(t reflect.Type, n int64) bool {
	switch k := t.Kind(); {
	case k >= reflect.Int && k <= reflect.Int64:
		return !reflect.Zero(t).OverflowInt(n)
	case k >= reflect.Uint && k <= reflect.Uintptr:
		return n >= 0 && !reflect.Zero(t).OverflowUint(uint64(n))
	}
	return false
}

func (s scope) comparison(n *ast.BinaryExpr) string {
	left, right := ast.Unparen(n.X), ast.Unparen(n.Y)
	lit, _ := right.(*ast.BasicLit)
	if comparesLengthToZero(lit, n.Op) {
		// Template truth for a collection is exactly len(collection) > 0.
		if arg, ok := s.lengthArg(left); ok {
			return nonempty(arg, n.Op)
		}
	}
	v := s.expr(left)
	kind := v.typ.Kind()
	if lit != nil && lit.Kind == token.INT {
		return integerComparison(v, lit, n.Op)
	}
	if isEquality(n.Op) && lit != nil && lit.Kind == token.STRING && kind == reflect.String {
		return equality(v.code, s.expr(lit).code, n.Op)
	}
	if isNil(right) && isEquality(n.Op) {
		if slices.Contains([]reflect.Kind{reflect.Pointer, reflect.Slice, reflect.Map}, kind) {
			// A non-nil empty slice needs a real nil comparison.
			return equality(v.code, "nil", n.Op)
		}
	}
	if lit != nil || isNil(right) {
		reject("unsupported comparison for %v", v.typ)
	}
	return compareValues(v, s.expr(right), n.Op)
}

func isNil(x ast.Expr) bool {
	id, ok := x.(*ast.Ident)
	return ok && id.Name == "nil"
}

// Both sides must have one type, as in Go. The template engine would compare
// pointers by address or refuse them only when the page renders.
func compareValues(left, right value, op token.Token) string {
	if left.typ != right.typ {
		reject("can't compare %v with %v. Convert one in Go", left.typ, right.typ)
	}
	if !isEquality(op) {
		if !isOrdered(left.typ.Kind()) {
			reject("%s compares numbers, got %v", op, left.typ)
		}
		return "(" + orderFunctions[op] + " " + left.code + " " + right.code + ")"
	}
	if !equalByValue(left.typ) {
		reject("%s can't compare the values of %v. Compare them in Go", op, left.typ)
	}
	return equality(left.code, right.code, op)
}

func isOrdered(k reflect.Kind) bool {
	return k >= reflect.Int && k <= reflect.Float64 && k != reflect.Uintptr
}

// equalByValue leaves out anything that holds a pointer, such as time.Time,
// whose location can differ between two equal times.
func equalByValue(t reflect.Type) bool {
	k := t.Kind()
	if k == reflect.Struct {
		for field := range t.Fields() {
			if !equalByValue(field.Type) {
				return false
			}
		}
		return true
	}
	return k == reflect.Bool || k == reflect.String || isOrdered(k) || k == reflect.Array && equalByValue(t.Elem())
}

// The source validator and the compiler must accept the same operators.
var orderFunctions = map[token.Token]string{token.GTR: "gt", token.LSS: "lt", token.GEQ: "ge", token.LEQ: "le"}

func isComparison(op token.Token) bool { return isEquality(op) || orderFunctions[op] != "" }

func isEquality(op token.Token) bool {
	return op == token.EQL || op == token.NEQ
}

func integerComparison(v value, lit *ast.BasicLit, op token.Token) string {
	n, ok := decimal(lit)
	if !ok || !fitsInteger(v.typ, n) {
		reject("invalid integer comparison of %v with %s", v.typ, lit.Value)
	}
	if isEquality(op) {
		if n == 0 {
			return nonempty(v.code, op)
		}
		return equality(v.code, lit.Value, op)
	}
	return "(" + orderFunctions[op] + " " + v.code + " " + lit.Value + ")"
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

func comparesLengthToZero(lit *ast.BasicLit, op token.Token) bool {
	return lit != nil && lit.Kind == token.INT && lit.Value == "0" && (isEquality(op) || op == token.GTR)
}
