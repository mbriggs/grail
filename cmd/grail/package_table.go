package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mbriggs/grail/internal/naming"
)

// packagedTable writes the pages of a table into a package that has several controllers.
func (c cli) packagedTable(p packageController, pkg controllerPackage, migrations string, pages tablePages) error {
	if p.Root {
		return fmt.Errorf("--root is a page about no record, so it can't use --from. Leave out --root and the pages answer at /%s", p.Path())
	}
	p.reserve(pkg)
	r := p.resource
	r.Pages, r.Controller, r.Shared = p.Path(), p.Controller, &p
	r.NoHeading = r.NoHeading || pkg.members(p.Base)["Heading"] || pkg.embedded(p.Base)["Heading"]
	p.pkg = pkg
	return c.tableController(r, migrations, pages)
}

// reserve notes which names an action can't have because the base uses them.
func (p *packageController) reserve(pkg controllerPackage) {
	if p.resource.BaseNames == nil {
		p.resource.BaseNames = map[string]bool{}
	}
	for name := range pkg.members(p.Base) {
		p.resource.BaseNames[name] = true
	}
}

// checkShared compares the finished controller with its package, so it knows every name
// that the controller uses. Go also refuses a name that one file declares and another imports.
func (r resource) checkShared(template string) error {
	src, err := r.render(template)
	if err != nil {
		return err
	}
	file, err := parser.ParseFile(token.NewFileSet(), "", src, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	p := r.Shared
	for _, id := range packageNames(file) {
		if p.pkg.declared[id.Name] {
			return fmt.Errorf("web/controllers/%s already declares %s", p.Dir, id.Name)
		}
		if p.pkg.imported[id.Name] {
			return fmt.Errorf("a file in web/controllers/%s imports a package as %s, which this controller would declare. Give it another name", p.Dir, id.Name)
		}
	}
	for _, spec := range file.Imports {
		if name := importName(spec); p.pkg.declared[name] {
			return fmt.Errorf("web/controllers/%s declares %s, but this controller imports a package with that name. Rename yours first", p.Dir, name)
		}
	}
	return p.checkBase(file)
}

// checkBase refuses a base that hides what the pages need from the application's
// controller, or that has an action which they would hide.
func (p packageController) checkBase(file *ast.File) error {
	members := p.pkg.members(p.Base)
	for name := range p.pkg.embedded(p.Base) {
		members[name] = true
	}
	written := newControllerPackage()
	written.read(file)
	own := map[string]bool{}
	for _, name := range written.fields[p.Type()] {
		own[name] = true
		if ast.IsExported(name) && name != "Filters" && members[name] {
			return fmt.Errorf("%s already has %s, which this controller would hide. Leave the action out with --only, or choose another base with --base", p.Base, name)
		}
	}
	for node := range ast.Preorder(file) {
		use, ok := node.(*ast.SelectorExpr)
		if ok && typeName(use.X) == "c" && !own[use.Sel.Name] && members[use.Sel.Name] {
			return fmt.Errorf("%s has its own %s, but the pages of a table need the one from the application's controller. Rename it, or choose another base with --base", p.Base, use.Sel.Name)
		}
	}
	return nil
}

// embedded names the types that a base embeds as fields. The application's controller and
// web.Paths provide what the pages expect.
func (pkg controllerPackage) embedded(base string) map[string]bool {
	names := map[string]bool{}
	for _, file := range pkg.files {
		for _, decl := range file.ast.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range gen.Specs {
				typ, ok := spec.(*ast.TypeSpec)
				if !ok || !slices.Contains(pkg.chain(base), typ.Name.Name) {
					continue
				}
				if record, ok := typ.Type.(*ast.StructType); ok {
					for _, field := range record.Fields.List {
						name := typeName(starless(field.Type))
						if qualified, ok := field.Type.(*ast.SelectorExpr); ok && name == "Paths" && typeName(qualified.X) == "web" {
							continue
						}
						if len(field.Names) == 0 {
							names[name] = true
						}
					}
				}
			}
		}
	}
	return names
}

func importName(spec *ast.ImportSpec) string {
	if spec.Name != nil {
		return spec.Name.Name
	}
	return path.Base(strings.Trim(spec.Path.Value, `"`))
}

func (c cli) publishShared(r resource, migrations string, plans map[string]string) error {
	if err := r.checkShared(plans[r.controllerFile()]); err != nil {
		return err
	}
	files := r.extraViews()
	wiring, update, notes, err := c.wirePackaged(*r.Shared, r.Shared.pkg, files)
	if err != nil {
		return err
	}
	for name, template := range wiring {
		plans[name] = template
	}
	if len(notes) > 0 {
		delete(plans, "web/"+r.slug()+"_test.go")
		notes = append(notes, "No test was written, because the generator can't tell that these routes are connected. Test them the way your other pages are.")
	}
	if err := c.publishResource(r, plans, files, migrations, "", "", "", update); err != nil {
		return err
	}
	for _, note := range notes {
		c.say(note)
	}
	return nil
}

func (r resource) controllerFile() string {
	return filepath.Join("web/controllers", r.controllerDir(), naming.Snake(r.Controller+"Controller")+".go")
}

// controllerDir is below web/controllers.
func (r resource) controllerDir() string {
	if r.Shared != nil {
		return r.Shared.Dir
	}
	return r.ControllerPackage()
}

// commandName is how the command names the controller.
func (r resource) commandName() string {
	if r.Shared != nil {
		return r.Pages
	}
	return r.Controller
}

// BaseType is what the controller embeds.
func (r resource) BaseType() string {
	if r.Shared != nil {
		return r.Shared.BaseType()
	}
	return "controllers." + applicationBase
}

// UsesControllers reports whether the controller names the application's own.
func (r resource) UsesControllers() bool { return r.Shared == nil || r.Shared.Application() }

// FormVariable starts the names of the form's variables. Controllers for the same table
// can share a package, so there it comes from the controller.
func (r resource) FormVariable() string {
	if r.Shared == nil {
		return r.Variable()
	}
	return strings.ToLower(r.Controller[:1]) + r.Controller[1:]
}

// slug is the address as a file name.
func (r resource) slug() string { return strings.ReplaceAll(r.Pages, "/", "_") }

// Leaf is the last part of the address.
func (r resource) Leaf() string { return path.Base(r.Pages) }

// TestName keeps the tests of controllers in different packages apart.
func (r resource) TestName() string {
	if r.Shared == nil {
		return r.Controller
	}
	return r.Shared.TestName()
}

// ParentPath is where the parent's pages would be. A package that is named after the parent
// already says it.
func (r resource) ParentPath() string {
	switch {
	case r.Shared == nil:
		return r.ParentTable()
	case path.Base(r.Shared.Dir) == r.ParentTable():
		return r.Shared.Dir
	}
	return r.Shared.Dir + "/" + r.ParentTable()
}

// GuestPage is a page that sends a visitor to sign in, for the generated test.
func (r resource) GuestPage() string {
	if r.Shared == nil || r.Shared.Public {
		return ""
	}
	at := "/" + r.Pages
	if r.Under != nil {
		at = "/" + r.ParentPath() + "/1/" + r.Leaf()
	}
	switch kept := r.kept(); {
	case slices.Contains(kept, "index"):
		return at
	case slices.Contains(kept, "new"):
		return at + "/new"
	}
	return at + "/1" // Without an index, there is a show.
}
