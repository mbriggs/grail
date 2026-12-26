package view

import (
	"fmt"
	"go/ast"
	"go/token"
	"html/template"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	helpers "github.com/mbriggs/grail/helper"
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
	x = ast.Unparen(x)
	if isCondition(x) {
		return s.truth(x)
	}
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
	case *ast.BinaryExpr:
		if n.Op == token.ADD {
			return s.join(n)
		}
	case *ast.CallExpr:
		if arg, ok := s.lengthArg(n); ok {
			return value{code: "(len " + arg + ")", typ: reflect.TypeFor[int]()}
		}
		return s.call(n)
	}
	reject("unsupported expression")
	return value{}
}

// isCondition recognizes an operator whose result is true or false.
func isCondition(x ast.Expr) bool {
	switch n := x.(type) {
	case *ast.UnaryExpr:
		return n.Op == token.NOT
	case *ast.BinaryExpr:
		return n.Op == token.LAND || n.Op == token.LOR || isComparison(n.Op)
	}
	return false
}

// truth makes a condition usable as a value, as in checked: data.Count > 0. The
// template engine's and, or and len return an operand instead of a boolean.
func (s scope) truth(x ast.Expr) value {
	return value{code: "(not (not " + s.condition(x) + "))", typ: reflect.TypeFor[bool]()}
}

// join adds text and numbers into one text, as in "Edit " + data.Name. The result
// is ordinary text, so it is escaped like any other.
func (s scope) join(n *ast.BinaryExpr) value {
	parts := s.joined(n)
	if !slices.ContainsFunc(parts, func(v value) bool { return joinsText(v.typ) }) {
		reject("+ joins text. Do arithmetic in Go")
	}
	codes := make([]string, len(parts))
	before := ""
	for i, part := range parts {
		codes[i] = part.code
		literal, err := strconv.Unquote(part.code)
		switch {
		case err == nil:
			before += literal
		case joinsText(part.typ) && queryValue.MatchString(before):
			reject("text after %q is not escaped for a URL. Build the query in Go with url.Values", before)
		default:
			before += "0"
		}
	}
	s.funcs["join"] = joinText
	return value{code: "(join " + strings.Join(codes, " ") + ")", typ: reflect.TypeFor[string]()}
}

// queryValue recognizes text such as "/search?q=". An & or # in what follows would
// change the rest of the URL. This catches a common mistake. It cannot tell that
// text without a query string will become a URL.
var queryValue = regexp.MustCompile(`[?&][^\s=&?]+=[^\s&]*$`)

func (s scope) joined(x ast.Expr) []value {
	x = ast.Unparen(x)
	if n, ok := x.(*ast.BinaryExpr); ok && n.Op == token.ADD {
		return append(s.joined(n.X), s.joined(n.Y)...)
	}
	v := s.expr(x)
	if v.typ == htmlType || v.typ.Kind() == reflect.Pointer && !joinsText(v.typ) || !isText(v.typ) {
		reject("+ joins text and numbers, got %v", v.typ)
	}
	return []value{v}
}

// joinsText includes nullable text, which joins as nothing when it is nil. A nil
// number is refused, since "/artists/" + data.ArtistID would name another page.
func joinsText(t reflect.Type) bool {
	return t.Kind() == reflect.String || t.Kind() == reflect.Pointer && t.Elem().Kind() == reflect.String
}

func joinText(parts ...any) string {
	var out strings.Builder
	for _, part := range parts {
		out.WriteString(helpers.Text(part))
	}
	return out.String()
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
