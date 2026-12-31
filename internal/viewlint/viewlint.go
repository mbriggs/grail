// Package viewlint checks views against the types that Go passes to them.
package viewlint

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mbriggs/grail/internal/lint"
	"github.com/mbriggs/grail/internal/view"
)

const (
	webPath  = "github.com/mbriggs/grail/web"
	viewPath = "github.com/mbriggs/grail/internal/view"
)

// Check reports comparisons that stop an application from loading its views, such as
// a *string with "". Startup has the last word: a value whose type can't be told here,
// like what a form builder yields, is left to it. The position is the view's
// declaration in Go, and the message starts with the place in the view.
func Check(src lint.Source, emit func(lint.Diagnostic)) {
	if src.File == nil || src.Info == nil || strings.HasSuffix(src.Filename, "_test.go") {
		return
	}
	seen := map[string]bool{}
	for n := range ast.Preorder(src.File) {
		x, ok := n.(ast.Expr)
		if !ok {
			continue
		}
		for _, d := range declared(src.Info, x) {
			root, shown := viewRoot(src, d.name)
			if root == "" {
				continue
			}
			v := viewTypes{root: root, shown: shown, seen: map[string]bool{}, report: func(message string) {
				if !seen[message] {
					seen[message] = true
					emit(lint.Diagnostic{Pos: x.Pos(), Message: "[view-comparison] " + message})
				}
			}}
			v.check(d.name, map[string]types.Type{"view": d.receiver, "data": d.data})
		}
	}
}

type declaration struct {
	name           string
	receiver, data types.Type
}

// declared reads the views that an expression declares, if any.
func declared(info *types.Info, x ast.Expr) []declaration {
	if call, ok := x.(*ast.CallExpr); ok {
		return pages(info, call)
	}
	// const index web.View[*C, D] = "products/index.html.grail"
	tv := info.Types[x]
	named := generic(tv.Type, viewPath)
	if named == nil || tv.Value == nil || tv.Value.Kind() != constant.String || named.TypeArgs().Len() != 2 {
		return nil
	}
	name := constant.StringVal(tv.Value)
	if path.Ext(name) == "" {
		name = view.HTMLName(name)
	}
	return []declaration{{name, named.TypeArgs().At(0), named.TypeArgs().At(1)}}
}

// pages reads web.Page("products/index", action) and web.FormPages("products", ...).
func pages(info *types.Info, call *ast.CallExpr) []declaration {
	named := generic(info.TypeOf(call), webPath)
	if named == nil || len(call.Args) < 2 {
		return nil
	}
	name := info.Types[call.Args[0]].Value
	if name == nil || name.Kind() != constant.String {
		return nil
	}
	first, args := constant.StringVal(name), named.TypeArgs()
	switch named.Obj().Name() {
	case "PageAction":
		return []declaration{{view.HTMLName(first), args.At(0), args.At(1)}}
	case "ResourceForms":
		return []declaration{{view.HTMLName(first + "/new"), args.At(0), args.At(2)}, {view.HTMLName(first + "/edit"), args.At(0), args.At(2)}}
	}
	return nil
}

func generic(t types.Type, pkg string) *types.Named {
	if t == nil {
		return nil
	}
	named, ok := types.Unalias(t).(*types.Named)
	if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != pkg || named.TypeArgs().Len() < 2 {
		return nil
	}
	return named
}

// viewRoot finds the nearest views directory that has the file, within the module.
// It returns the directory, and how to show it next to the path that was linted.
func viewRoot(src lint.Source, name string) (root, shown string) {
	if !filepath.IsLocal(name) {
		return "", ""
	}
	dir, up := filepath.Dir(src.Filename), filepath.Dir(src.Path)
	for {
		if info, err := os.Stat(filepath.Join(dir, "views", name)); err == nil && info.Mode().IsRegular() {
			return filepath.Join(dir, "views"), filepath.Join(up, "views")
		}
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil || dir == filepath.Dir(dir) {
			return "", ""
		}
		dir, up = filepath.Dir(dir), filepath.Join(up, "..")
	}
}

type viewTypes struct {
	root, shown string
	seen        map[string]bool // Files with their data, so that partials can't recurse.
	report      func(string)
}

func (v viewTypes) check(name string, names map[string]types.Type) {
	key := fmt.Sprint(name, names["view"], names["data"])
	src, err := os.ReadFile(filepath.Join(v.root, name)) //nolint:gosec // Lint reads the views of the application it checks.
	if v.seen[key] || err != nil {
		return
	}
	v.seen[key] = true
	s := typeScope{names: names}
	var hidden [][]string
	// The untyped lint reports a view that doesn't parse.
	_ = view.Tags(name, string(src), func(t view.Tag) {
		if t.Close {
			for _, name := range hidden[len(hidden)-1] {
				delete(s.names, name)
			}
			hidden = hidden[:len(hidden)-1]
		}
		if t.Expr != nil {
			s.comparisons(t.Expr, func(problem string) {
				v.report(fmt.Sprintf("%s:%d:%d: %s", filepath.Join(v.shown, name), t.Line, t.Column, problem))
			})
		}
		if t.Kind == "render" {
			inner := map[string]types.Type{"view": s.names["view"]}
			if t.Expr != nil {
				inner["data"] = s.typeOf(t.Expr)
			}
			v.check(view.PartialName(name, t.Partial), inner)
		}
		if t.Open {
			if t.Kind == "for" {
				row := len(t.Names) - 1
				s.names[t.Names[0]] = types.Typ[types.Int] // The index, if there are two names.
				s.names[t.Names[row]] = element(s.typeOf(t.Expr))
			}
			hidden = append(hidden, t.Names)
		}
	})
}

// typeScope has the types of the names in reach. A nil type is one it can't tell.
type typeScope struct{ names map[string]types.Type }

func (s typeScope) comparisons(x ast.Expr, report func(string)) {
	for n := range ast.Preorder(x) {
		if n, ok := n.(*ast.BinaryExpr); ok && comparisonOperator(n.Op) {
			if problem := s.comparison(n); problem != "" {
				report(problem)
			}
		}
	}
}

// comparison follows the rules of the view compiler.
func (s typeScope) comparison(n *ast.BinaryExpr) string {
	left := s.typeOf(n.X)
	if left == nil {
		return ""
	}
	right := ast.Unparen(n.Y)
	var fits bool
	switch y := right.(type) {
	case *ast.BasicLit:
		fits = y.Kind == token.INT && basic(left, types.IsInteger) || y.Kind == token.STRING && basic(left, types.IsString)
	case *ast.Ident:
		if y.Name != "nil" {
			return compareTypes(left, s.typeOf(right), n.Op)
		}
		fits = canBeNil(left)
	default:
		return compareTypes(left, s.typeOf(right), n.Op)
	}
	if fits {
		return ""
	}
	return fmt.Sprintf("can't compare %s with %s. The app won't start. Compare them in Go", shortType(left), types.ExprString(right))
}

func compareTypes(left, right types.Type, op token.Token) string {
	switch {
	case right == nil:
		return ""
	case !types.Identical(left, right):
		return fmt.Sprintf("can't compare %s with %s. The app won't start. Convert one in Go", shortType(left), shortType(right))
	case op != token.EQL && op != token.NEQ && !basic(left, types.IsInteger|types.IsFloat):
		return fmt.Sprintf("%s compares numbers, got %s. The app won't start", op, shortType(left))
	case !equalByValue(left):
		return fmt.Sprintf("%s can't compare the values of %s. The app won't start. Compare them in Go", op, shortType(left))
	}
	return ""
}

func (s typeScope) typeOf(x ast.Expr) types.Type {
	t := s.resolve(ast.Unparen(x))
	if t == nil {
		return nil
	}
	if _, generic := types.Unalias(t).(*types.TypeParam); generic {
		return nil
	}
	return t
}

func (s typeScope) resolve(x ast.Expr) types.Type {
	switch n := x.(type) {
	case *ast.Ident:
		return s.names[n.Name]
	case *ast.BasicLit:
		if n.Kind == token.STRING {
			return types.Typ[types.String]
		}
	case *ast.UnaryExpr:
		return types.Typ[types.Bool]
	case *ast.BinaryExpr:
		if n.Op == token.ADD {
			return types.Typ[types.String]
		}
		return types.Typ[types.Bool]
	case *ast.SelectorExpr:
		if field, ok := s.member(n).(*types.Var); ok {
			return field.Type()
		}
	case *ast.CallExpr:
		return s.result(n)
	}
	return nil
}

func (s typeScope) member(n *ast.SelectorExpr) types.Object {
	t := s.typeOf(n.X)
	if t == nil || !n.Sel.IsExported() {
		return nil
	}
	found, _, _ := types.LookupFieldOrMethod(t, true, nil, n.Sel.Name)
	return found
}

func (s typeScope) result(call *ast.CallExpr) types.Type {
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		if fun.Name == "len" {
			return types.Typ[types.Int]
		}
	case *ast.SelectorExpr:
		if method, ok := s.member(fun).(*types.Func); ok {
			if results := method.Signature().Results(); results.Len() > 0 {
				return results.At(0).Type()
			}
		}
	}
	return nil
}

func element(t types.Type) types.Type {
	if t == nil {
		return nil
	}
	switch t := t.Underlying().(type) {
	case *types.Slice:
		return t.Elem()
	case *types.Array:
		return t.Elem()
	}
	return nil
}

func comparisonOperator(op token.Token) bool {
	return slices.Contains([]token.Token{token.EQL, token.NEQ, token.LSS, token.GTR, token.LEQ, token.GEQ}, op)
}

func basic(t types.Type, info types.BasicInfo) bool {
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Info()&info != 0
}

func canBeNil(t types.Type) bool {
	switch t.Underlying().(type) {
	case *types.Pointer, *types.Slice, *types.Map:
		return true
	}
	return false
}

func equalByValue(t types.Type) bool {
	switch t := t.Underlying().(type) {
	case *types.Struct:
		for field := range t.Fields() {
			if !equalByValue(field.Type()) {
				return false
			}
		}
		return true
	case *types.Array:
		return equalByValue(t.Elem())
	}
	return basic(t, types.IsBoolean|types.IsString|types.IsInteger|types.IsFloat)
}

func shortType(t types.Type) string {
	return strings.TrimPrefix(types.TypeString(t, func(p *types.Package) string { return p.Name() }), "untyped ")
}
