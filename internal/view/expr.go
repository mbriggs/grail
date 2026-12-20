package view

import (
	"fmt"
	"go/ast"
	"go/token"
	"reflect"
	"slices"
	"strconv"
)

type value struct {
	typ  reflect.Type
	code string
}

type scope map[string]value

func (s scope) expr(x ast.Expr) value {
	switch n := x.(type) {
	case *ast.Ident:
		if v, ok := s[n.Name]; ok {
			return v
		}
		reject("unknown name %s", n.Name)
	case *ast.BasicLit:
		if n.Kind == token.STRING {
			text, err := strconv.Unquote(n.Value)
			if err == nil {
				return value{code: strconv.Quote(text), typ: reflect.TypeFor[string]()}
			}
		}
	case *ast.SelectorExpr:
		return s.field(n)
	case *ast.CallExpr:
		if arg, ok := s.lengthArg(n); ok {
			return value{code: "(len " + arg + ")", typ: reflect.TypeFor[int]()}
		}
		m, r, args := s.method(n, false)
		if m.Type.NumOut() != 1 && !(m.Type.NumOut() == 2 && m.Type.Out(1) == errorType) {
			reject("invalid result from %s", m.Name)
		}
		return value{code: "(" + r.code + "." + m.Name + args + ")", typ: m.Type.Out(0)}
	}
	reject("unsupported expression")
	return value{}
}

func (s scope) lengthArg(x ast.Expr) (string, bool) {
	call, ok := x.(*ast.CallExpr)
	if !ok {
		return "", false
	}
	if id, ok := call.Fun.(*ast.Ident); !ok || id.Name != "len" {
		return "", false
	}
	if len(call.Args) != 1 || call.Ellipsis.IsValid() {
		reject("len expects one argument")
	}
	v := s.expr(call.Args[0])
	if slices.Contains([]reflect.Kind{reflect.String, reflect.Slice, reflect.Array, reflect.Map}, v.typ.Kind()) {
		return v.code, true
	}
	reject("unsupported len argument %v", v.typ)
	return "", false
}

func (s scope) method(call *ast.CallExpr, block bool) (reflect.Method, value, string) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || call.Ellipsis.IsValid() {
		reject("expected method call")
	}
	r := s.expr(sel.X)
	m, ok := r.typ.MethodByName(sel.Sel.Name)
	if !ok || r.typ.Kind() == reflect.Interface || m.Type.IsVariadic() {
		reject("unsupported method %v.%s", r.typ, sel.Sel.Name)
	}
	count := m.Type.NumIn() - 1
	if block {
		count--
	}
	if len(call.Args) != count {
		reject("wrong argument count for %s", m.Name)
	}
	var args string
	for i, x := range call.Args {
		v := s.expr(x)
		want := m.Type.In(i + 1)
		if !v.typ.AssignableTo(want) {
			reject("%s argument %d expects %v, got %v", m.Name, i+1, want, v.typ)
		}
		args += " " + v.code
	}
	return m, r, args
}

type diagnostic string

func reject(format string, args ...any) { panic(diagnostic(fmt.Sprintf(format, args...))) }

func (s scope) field(n *ast.SelectorExpr) value {
	v := s.expr(n.X)
	t := v.typ
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() == reflect.Struct {
		if f, ok := t.FieldByName(n.Sel.Name); ok && f.IsExported() {
			// FieldByName ignores methods. Templates try methods first,
			// including pointer methods on addressable slice elements.
			if len(f.Index) > 1 {
				if _, hidden := reflect.PointerTo(t).MethodByName(f.Name); hidden {
					reject("method %s hides a promoted field on %v", f.Name, v.typ)
				}
			}
			return value{code: v.code + "." + f.Name, typ: f.Type}
		}
	}
	reject("unknown field %s on %v", n.Sel.Name, v.typ)
	return value{}
}
