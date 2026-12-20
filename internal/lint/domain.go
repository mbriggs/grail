package lint

import (
	"go/ast"
	"strconv"
	"strings"
)

// HTTP clients are useful in the domain. Look for server-side dependencies
// in declarations rather than banning net/http or inspecting callback bodies.
func (c *checker) domain() {
	http := ""
	for _, imp := range c.file.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		if p == "net/http" {
			http = "http"
			if imp.Name != nil {
				http = imp.Name.Name
			}
		}
		if c.ignored(imp.Pos(), "domain-dependency") {
			continue
		}
		if p == "github.com/mbriggs/grail/web" || p == "github.com/mbriggs/grail/actioncable" || strings.Contains(p, "/web/") {
			c.report(imp.Pos(), "[domain-dependency] move presentation import "+p+" out of the domain")
		}
	}
	if http == "" {
		return
	}
	for _, decl := range c.file.Decls {
		var node ast.Node
		switch d := decl.(type) {
		case *ast.FuncDecl:
			node = d.Type
		case *ast.GenDecl:
			node = d
		default:
			continue
		}
		ast.Inspect(node, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.FuncLit:
				return false
			case *ast.SelectorExpr:
				id, ok := x.X.(*ast.Ident)
				if !ok || id.Name != http {
					return true
				}
				switch x.Sel.Name {
				case "Request", "ResponseWriter", "Handler", "HandlerFunc":
					c.report(x.Pos(), "[domain-dependency] pass domain values instead of http."+x.Sel.Name)
				}
			}
			return true
		})
	}
}
