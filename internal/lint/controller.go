package lint

import (
	"go/ast"
	"go/types"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mbriggs/grail/internal/naming"
)

// Check the same promoted method required by web.controller. A helper or
// unrelated type can have a Controller suffix without being a Grail controller.
func isController(t types.Type) bool {
	if _, ok := t.(*types.Named); !ok {
		return false
	}
	for method := range types.NewMethodSet(types.NewPointer(t)).Methods() {
		fn := method.Obj()
		if fn.Name() == "setRequest" && fn.Pkg() != nil && fn.Pkg().Path() == "github.com/mbriggs/grail/web" {
			return true
		}
	}
	return false
}

func controllerFile(filename string, misplaced bool) bool {
	path := strings.ReplaceAll(filename, `\`, "/")
	return misplaced || strings.Contains("/"+filepath.ToSlash(filepath.Clean(path)), "/web/controllers/")
}

func (c *checker) controllers(filename string, misplaced bool) {
	if c.info == nil || !controllerFile(filename, misplaced) {
		return
	}
	claimed := false
	for _, decl := range c.file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok || ts.Assign.IsValid() || !isController(c.info.TypeOf(ts.Name)) {
					continue
				}
				name := ts.Name.Name
				want := name
				if !strings.HasSuffix(name, "Controller") {
					want += "Controller"
				}
				// OAuth is one word in a file name. Its Rails name, o_auth, is fine too.
				file, rails := naming.Snake(strings.ReplaceAll(want, "OAuth", "Oauth"))+".go", naming.Snake(want)+".go"
				if misplaced {
					c.report(ts.Pos(), "[controller-layout] declare "+want+" in web/controllers/"+file)
				} else if want != name || !slices.Contains([]string{file, rails}, filepath.Base(filename)) || claimed {
					c.report(ts.Pos(), "[controller-layout] declare "+want+" in its own file "+file)
				} else {
					claimed = true
				}
			}
		case *ast.FuncDecl:
			c.controllerMethod(d)
		}
	}
}

func (c *checker) controllerMethod(d *ast.FuncDecl) {
	if d.Recv == nil || len(d.Recv.List) == 0 {
		return
	}
	t := types.Unalias(c.info.TypeOf(d.Recv.List[0].Type))
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	named, ok := types.Unalias(t).(*types.Named)
	if !ok || c.files.File(named.Obj().Pos()) == c.files.File(d.Pos()) || !isController(named) {
		return
	}
	obj := named.Obj()
	file := filepath.Base(c.files.PositionFor(obj.Pos(), false).Filename)
	c.report(d.Name.Pos(), "[controller-layout] move "+obj.Name()+"."+d.Name.Name+" to "+file)
}
