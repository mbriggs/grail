package view

import (
	"errors"
	"fmt"
	"go/ast"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// Lint checks the part of the view language that does not depend on Go types.
func Lint(name, src string) error {
	return LintFile(name, src, "", nil)
}

// LintFile also checks partial names against a conventional web/views tree.
// Keep the caller's diagnostic name separate from the editor buffer's path.
func LintFile(name, src, filename string, check func(ast.Node, func(token.Pos, string))) error {
	c := compiler{name: name, src: src, plain: strings.HasSuffix(name, ".text.grail")}
	names := lintScope{"data": true, "view": true}
	var frames [][]string
	var tags []formatTag
	var problems []error
	yielded := false
	report := func(message string) { problems = append(problems, fmt.Errorf("%s: %s", c.location(), message)) }
	err := c.walkTags(func(t syntaxTag) {
		tags = append(tags, formatTag{start: t.start, end: t.end})
		if t.close {
			i := len(frames) - 1
			for _, name := range frames[i] {
				delete(names, name)
			}
			frames = frames[:i]
		}
		if t.kind == "render" && filename != "" {
			if problem := partialLayout(filename, t.path, c.plain); problem != "" {
				report(problem)
			}
		}
		if t.kind == "yield" {
			if yielded {
				report("duplicate yield")
			}
			yielded = true
		}
		if check != nil && t.expr != nil {
			check(t.expr, func(_ token.Pos, message string) { report(message) })
		}
		if err := names.check(&c, t); err != nil {
			problems = append(problems, err)
		}
		if t.open {
			var locals []string
			for _, name := range t.names {
				if reservedBinding(name) {
					report(fmt.Sprintf("invalid binding %q", name))
					continue
				}
				if names[name] {
					report(fmt.Sprintf("the name %q is already in use here. Choose another", name))
					continue
				}
				names[name] = true
				locals = append(locals, name)
			}
			frames = append(frames, locals)
		}
	})
	if err == nil && !c.plain && strings.Contains(src, ">{{") {
		problems = append(problems, c.lintTextAreas(tags)...)
	}
	return errors.Join(append(problems, err)...)
}

// Only diagnose a misplaced page when it exists and no corresponding
// partial is present. Startup resolves custom handlers and missing files.
func partialLayout(filename, literal string, plain bool) string {
	abs, err := filepath.Abs(filename)
	if err != nil {
		return ""
	}
	const marker = "/web/views/"
	i := strings.LastIndex(abs, marker)
	if i < 0 {
		return ""
	}
	root, caller := abs[:i+len(marker)], abs[i+len(marker):]
	name, _ := strconv.Unquote(literal) // validated by partialArgs
	want := partialPath(caller, name, plain)
	dir, file := path.Split(want)
	bare := dir + strings.TrimPrefix(file, "_")
	if info, statErr := os.Stat(root + bare); statErr != nil || !info.Mode().IsRegular() {
		return ""
	}
	entries, err := os.ReadDir(root + dir)
	if err != nil {
		return ""
	}
	stem := strings.TrimSuffix(file, suffix(plain))
	format := strings.TrimSuffix(suffix(plain), "grail")
	for _, entry := range entries {
		ext, ok := strings.CutPrefix(entry.Name(), stem)
		if ok && !entry.IsDir() && strings.HasPrefix(ext, format) && handlerSuffix.MatchString(ext) {
			return ""
		}
	}
	return fmt.Sprintf("[partial-name] render %s expects %s, found %s", literal, want, bare)
}

// Browsers discard the first newline in a textarea. Leave a literal
// newline before a dynamic value so its own first line survives a save.
func (c *compiler) lintTextAreas(tags []formatTag) []error {
	var problems []error
	z := htmlTokenizer(c.src, tags)
	end := 0
	for kind := z.Next(); kind != html.ErrorToken; kind = z.Next() {
		end += len(z.Raw())
		if kind != html.StartTagToken || !strings.HasPrefix(c.src[end:], "{{") {
			continue
		}
		if name, _ := z.TagName(); string(name) == "textarea" {
			problems = append(problems, fmt.Errorf("%s: put a newline after the opening textarea tag to preserve a leading blank line", c.locationAt(end)))
		}
	}
	return problems
}

type lintScope map[string]bool

// A bad expression doesn't invalidate the scope of subsequent tags.
func (s lintScope) check(c *compiler, t syntaxTag) (err error) {
	defer c.catchDiagnostic(&err)
	switch t.kind {
	case "if", "else if":
		s.condition(t.expr)
	case "helper":
		if c.plain {
			reject("HTML block helpers cannot render plain text")
		}
		call, ok := t.expr.(*ast.CallExpr)
		if !ok {
			reject("expected block method")
		}
		s.method(call)
	case "render":
		if t.expr != nil {
			s.value(t.expr)
		}
	case "output", "for":
		s.value(t.expr)
	}
	return nil
}

func (s lintScope) value(x ast.Expr) {
	if literal(x) != nil {
		return
	}
	if s.literal(x) {
		return
	}
	x = ast.Unparen(x)
	if isCondition(x) {
		s.condition(x)
		return
	}
	switch n := x.(type) {
	case *ast.Ident:
		if !s[n.Name] {
			reject("unknown name %s", n.Name)
		}
	case *ast.SelectorExpr:
		s.value(n.X)
		if !n.Sel.IsExported() {
			reject("unexported member %s", n.Sel.Name)
		}
	case *ast.BinaryExpr:
		if n.Op != token.ADD {
			reject("unsupported expression")
		}
		s.value(n.X)
		s.value(n.Y)
	case *ast.CallExpr:
		s.call(n)
	default:
		reject("unsupported expression")
	}
}

func (s lintScope) call(n *ast.CallExpr) {
	if id, ok := n.Fun.(*ast.Ident); !ok || id.Name != "len" {
		s.method(n)
		return
	}
	if len(n.Args) != 1 || n.Ellipsis.IsValid() {
		reject("len expects one argument")
	}
	s.value(n.Args[0])
}

func (s lintScope) literal(x ast.Expr) bool {
	kind, lit := literalNode(x)
	switch kind {
	case optionsNode:
		s.options(lit)
	case dictNode:
		s.group(lit)
	case listNode:
		for _, item := range lit.Elts {
			s.value(item)
		}
	default:
		return false
	}
	return true
}

func (s lintScope) method(call *ast.CallExpr) {
	if call.Ellipsis.IsValid() {
		reject("expected method call")
	}
	switch fun := call.Fun.(type) {
	case *ast.Ident: // A helper. Only the compiler knows which ones exist.
		if !fun.IsExported() {
			reject("unknown function %s", fun.Name)
		}
	case *ast.SelectorExpr:
		s.value(fun)
	default:
		reject("expected method call")
	}
	for _, arg := range call.Args {
		s.value(arg)
	}
}

func (s lintScope) options(lit *ast.CompositeLit) {
	pairs(lit, func(key string, x ast.Expr) {
		checkNames(key, x)
		checkNested(key, x)
		s.value(x)
	})
}

// checkNested finds the attributes inside an option's own group, as in
// panel: {attrs: {...}}. Only the compiler knows whether the option takes one.
func checkNested(key string, x ast.Expr) {
	kind, group := literalNode(x)
	if kind != dictNode || slices.Contains([]string{"class", "data", "aria", "attrs"}, key) {
		return
	}
	pairs(group, func(key string, x ast.Expr) {
		switch key {
		case "attrs", "data", "aria":
			checkNames(key, x)
		default: // This may be a map, where any name is fine.
			checkNested(key, x)
		}
	})
}

func (s lintScope) group(lit *ast.CompositeLit) {
	pairs(lit, func(_ string, x ast.Expr) { s.value(x) })
}

func (s lintScope) comparison(n *ast.BinaryExpr) {
	s.value(ast.Unparen(n.X))
	right := ast.Unparen(n.Y)
	equality := isEquality(n.Op)
	if lit, ok := right.(*ast.BasicLit); ok {
		if _, whole := decimal(lit); !whole && (lit.Kind != token.STRING || !equality) {
			reject("unsupported comparison or condition operator %s", n.Op)
		}
		return
	}
	if !isNil(right) {
		s.value(right)
	} else if !equality {
		reject("unsupported comparison or condition operator %s", n.Op)
	}
}

func (s lintScope) condition(x ast.Expr) {
	x = ast.Unparen(x)
	switch n := x.(type) {
	case *ast.UnaryExpr:
		if n.Op == token.NOT {
			s.condition(n.X)
			return
		}
	case *ast.BinaryExpr:
		switch {
		case n.Op == token.LAND || n.Op == token.LOR:
			s.condition(n.X)
			s.condition(n.Y)
			return
		case isComparison(n.Op):
			s.comparison(n)
			return
		}
		reject("unsupported comparison or condition operator %s", n.Op)
	}
	s.value(x)
}

// Tag is one tag of a view, for checks that know the types of its data.
type Tag struct {
	Expr          ast.Expr
	Kind, Partial string
	Names         []string
	Line, Column  int
	Open, Close   bool
}

// Tags visits a view's tags in order. Close comes before Open in an else.
func Tags(name, src string, visit func(Tag)) error {
	c := compiler{name: name, src: src}
	return c.walkTags(func(t syntaxTag) {
		line, column := c.positionAt(c.start)
		visit(Tag{Expr: t.expr, Kind: t.kind, Partial: t.partial, Names: t.names, Line: line, Column: column, Open: t.open, Close: t.close})
	})
}

// PartialName is the file that a render in caller names.
func PartialName(caller, name string) string {
	return partialPath(caller, name, strings.HasSuffix(caller, textSuffix))
}
