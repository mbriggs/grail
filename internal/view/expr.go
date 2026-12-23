package view

import (
	"fmt"
	"go/ast"
	"go/token"
	"html/template"
	"maps"
	"reflect"
	"slices"
	"strconv"
)

type value struct {
	typ  reflect.Type
	code string
}

// Names visible at one point of a template. Funcs belongs to the program that
// the enclosing block compiles into.
type scope struct {
	names map[string]value
	funcs template.FuncMap
	plain bool
}

func (s scope) clone() scope {
	s.names = maps.Clone(s.names)
	return s
}

func (s scope) empty() scope {
	s.names = map[string]value{}
	return s
}

func (s scope) expr(x ast.Expr) value {
	switch n := x.(type) {
	case *ast.Ident:
		if v, ok := s.names[n.Name]; ok {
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
		return s.call(n)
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
