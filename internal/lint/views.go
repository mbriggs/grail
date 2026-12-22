package lint

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"
)

const (
	webPath  = "github.com/mbriggs/grail/web"
	viewPath = "github.com/mbriggs/grail/internal/view"
)

// A resource form declares its New and Edit pages as separate entries.
type entryRef struct {
	object types.Object
	page   string
}

func (r entryRef) String() string {
	if r.page == "" {
		return r.object.Name()
	}
	return r.object.Name() + "." + r.page
}

// viewUses records how one package uses the entries it declares. A use other
// than a render could register the entry, so it ends the check for that entry.
type viewUses struct {
	info     *types.Info
	declared map[types.Object]*ast.Ident
	copies   map[entryRef]entryRef
	rendered map[entryRef]bool
	escaped  map[entryRef]bool
}

// views reports entries that this package renders but never passes on. Startup
// checks only registered views, so a missing one fails on its first request.
func (c *checker) views() {
	u := viewUses{
		info: c.info, declared: map[types.Object]*ast.Ident{},
		copies: map[entryRef]entryRef{}, rendered: map[entryRef]bool{}, escaped: map[entryRef]bool{},
	}
	if u.declarations(c.file); len(u.declared) == 0 {
		return
	}
	var files []*ast.File
	for _, file := range c.pkg {
		if !strings.HasSuffix(c.files.PositionFor(file.Pos(), false).Filename, "_test.go") {
			files = append(files, file)
			u.declarations(file)
		}
	}
	for _, file := range files {
		u.uses(file)
	}
	u.rendered, u.escaped = u.resolve(u.rendered), u.resolve(u.escaped)
	var missing []entryRef
	for ref := range u.rendered {
		if !u.escaped[ref] {
			missing = append(missing, ref)
		}
	}
	slices.SortFunc(missing, func(a, b entryRef) int { return strings.Compare(a.String(), b.String()) })
	for _, ref := range missing {
		pos := u.declared[ref.object].Pos()
		if c.file.FileStart <= pos && pos < c.file.FileEnd && !c.ignored(pos, "unloaded-view") {
			c.report(pos, "[unloaded-view] "+ref.String()+" is rendered but no LoadViews call for it was found in this package")
		}
	}
}

func (u *viewUses) declarations(file *ast.File) {
	for n := range ast.Preorder(file) {
		switch n := n.(type) {
		case *ast.ValueSpec:
			for i, id := range n.Names {
				var value ast.Expr
				if len(n.Values) == len(n.Names) {
					value = n.Values[i]
				}
				u.declare(id, value)
			}
		case *ast.AssignStmt:
			if n.Tok != token.DEFINE || len(n.Lhs) != len(n.Rhs) {
				continue
			}
			for i, left := range n.Lhs {
				if id, ok := left.(*ast.Ident); ok {
					u.declare(id, n.Rhs[i])
				}
			}
		}
	}
}

// declare records entries created here and their local copies. A value from a
// function, field or excluded entry may already be loaded by its owner.
func (u *viewUses) declare(id *ast.Ident, value ast.Expr) {
	obj := u.info.Defs[id]
	if obj == nil || value == nil || entryKind(obj.Type()) == "" || shared(obj) || !u.local(value) {
		return
	}
	u.declared[obj] = id
}

// Another package can load an exported entry. Leave those alone.
func shared(obj types.Object) bool {
	return obj.Exported() && obj.Parent() == obj.Pkg().Scope()
}

func (u *viewUses) local(value ast.Expr) bool {
	value = undecorated(value)
	if sel, ok := value.(*ast.SelectorExpr); ok && entryKind(u.info.TypeOf(sel.X)) == "ResourceForms" {
		value = undecorated(sel.X)
	}
	switch value := value.(type) {
	case *ast.Ident:
		obj := u.info.Uses[value]
		return u.declared[obj] != nil || obj != nil && entryKind(obj.Type()) == ""
	case *ast.CallExpr:
		return u.info.Types[value.Fun].IsType() || u.webFunc(value) != ""
	case *ast.BasicLit, *ast.BinaryExpr, *ast.CompositeLit:
		return true
	}
	return false
}

func undecorated(value ast.Expr) ast.Expr {
	for {
		value = ast.Unparen(value)
		call, ok := value.(*ast.CallExpr)
		if !ok {
			return value
		}
		sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
		if !ok || !decorators[sel.Sel.Name] {
			return value
		}
		value = sel.X
	}
}

func (u *viewUses) uses(file *ast.File) {
	var stack []ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		if id, ok := n.(*ast.Ident); ok {
			if obj := u.info.Uses[id]; u.declared[obj] != nil {
				u.use(entryRef{object: obj}, id, stack)
			}
		}
		stack = append(stack, n)
		return true
	})
}

var decorators = map[string]bool{"WithLayout": true, "WithoutLayout": true, "InFrame": true, "WithConflict": true}

// use follows an entry outward through selectors and decorators until the
// surrounding syntax shows whether it is rendered, copied or passed on.
func (u *viewUses) use(ref entryRef, expr ast.Expr, stack []ast.Node) {
	forms := entryKind(ref.object.Type()) == "ResourceForms"
	i := len(stack) - 1
	for ; i > 0; i-- {
		sel, ok := stack[i].(*ast.SelectorExpr)
		if !ok {
			break
		}
		name := sel.Sel.Name
		if call := calledBy(stack, i); decorators[name] && call != nil {
			expr = call
			i--
		} else if forms && ref.page == "" && (name == "New" || name == "Edit") {
			ref.page, expr = name, sel
		} else {
			u.selected(ref, name, forms)
			return
		}
	}
	if call, ok := stack[i].(*ast.CallExpr); ok && u.renders(call, expr) {
		u.mark(u.rendered, ref, forms)
	} else if !u.assigned(ref, expr, stack[i]) {
		u.mark(u.escaped, ref, forms)
	}
}

// assigned reports whether a statement only copies the entry to a local name
// or replaces it with a decorated version of itself.
func (u *viewUses) assigned(ref entryRef, expr ast.Expr, parent ast.Node) bool {
	if spec, ok := parent.(*ast.ValueSpec); ok && len(spec.Names) == len(spec.Values) {
		return u.copied(ref, spec.Names[slices.Index(spec.Values, expr)])
	}
	stmt, ok := parent.(*ast.AssignStmt)
	if !ok || len(stmt.Lhs) != len(stmt.Rhs) {
		return false
	}
	if i := slices.Index(stmt.Rhs, expr); i >= 0 {
		return u.refersTo(stmt.Lhs[i], ref) || u.copied(ref, stmt.Lhs[i])
	}
	i := slices.Index(stmt.Lhs, expr)
	return i >= 0 && u.refersTo(undecorated(stmt.Rhs[i]), ref)
}

func (u *viewUses) refersTo(expr ast.Expr, ref entryRef) bool {
	id, ok := expr.(*ast.Ident)
	return ok && ref.page == "" && u.info.Uses[id] == ref.object
}

func calledBy(stack []ast.Node, i int) *ast.CallExpr {
	if i == 0 {
		return nil
	}
	if call, ok := stack[i-1].(*ast.CallExpr); ok && call.Fun == stack[i] {
		return call
	}
	return nil
}

func (u *viewUses) selected(ref entryRef, name string, forms bool) {
	switch name {
	case "Run", "Render", "Execute", "Cached", "Collection", "Digest":
		u.mark(u.rendered, ref, forms)
	case "Invalid", "AfterSave", "AfterWrite":
		// These choose a page per request. An edit-only resource never needs New.
	default:
		u.mark(u.escaped, ref, forms)
	}
}

// copied joins a local copy to its source, so loading either covers both.
func (u *viewUses) copied(ref entryRef, left ast.Expr) bool {
	id, ok := left.(*ast.Ident)
	if !ok {
		return false
	}
	obj := u.info.Defs[id]
	if u.declared[obj] == nil {
		return false
	}
	pages := []string{""}
	if entryKind(obj.Type()) == "ResourceForms" {
		pages = []string{"New", "Edit"}
	}
	for _, page := range pages {
		from, to := entryRef{object: obj, page: page}, ref
		if page != "" {
			to.page = page
		}
		u.copies[from] = to
	}
	return true
}

func (u *viewUses) mark(set map[entryRef]bool, ref entryRef, forms bool) {
	if forms && ref.page == "" {
		for _, page := range []string{"New", "Edit"} {
			set[entryRef{object: ref.object, page: page}] = true
		}
		return
	}
	set[ref] = true
}

// Declarations cannot refer to themselves, so every chain of copies ends.
func (u *viewUses) resolve(set map[entryRef]bool) map[entryRef]bool {
	out := make(map[entryRef]bool, len(set))
	for ref := range set {
		for source, ok := u.copies[ref]; ok; source, ok = u.copies[ref] {
			ref = source
		}
		out[ref] = true
	}
	return out
}

// renders reports whether a call displays the entry, as web.Render does. A
// helper outside web counts when it returns a response or HTML.
func (u *viewUses) renders(call *ast.CallExpr, arg ast.Expr) bool {
	sig, ok := u.info.TypeOf(call.Fun).(*types.Signature)
	i := slices.Index(call.Args, arg)
	if !ok || i < 0 || i >= sig.Params().Len() || sig.Variadic() && i == sig.Params().Len()-1 || entryKind(sig.Params().At(i).Type()) == "" {
		return false
	}
	if u.webFunc(call) != "" {
		return true
	}
	for result := range sig.Results().Variables() {
		switch types.TypeString(result.Type(), nil) {
		case webPath + ".Response", "html/template.HTML":
			return true
		}
	}
	return false
}

func (u *viewUses) webFunc(call *ast.CallExpr) string {
	id, _ := ast.Unparen(call.Fun).(*ast.Ident)
	if sel := selector(call.Fun); sel != nil {
		id = sel.Sel
	}
	if id == nil {
		return ""
	}
	if fn, ok := u.info.Uses[id].(*types.Func); ok && fn.Pkg() != nil && fn.Pkg().Path() == webPath {
		return fn.Name()
	}
	return ""
}

func entryKind(t types.Type) string {
	named, ok := types.Unalias(t).(*types.Named)
	if !ok || named.Obj().Pkg() == nil {
		return ""
	}
	name := named.Obj().Name()
	switch named.Obj().Pkg().Path() {
	case webPath:
		if slices.Contains([]string{"PageAction", "ResourceForms", "View", "Fragment"}, name) {
			return name
		}
	case viewPath:
		if name == "Entry" || name == "Fragment" {
			return name
		}
	}
	return ""
}
