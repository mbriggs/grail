package main

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/jinzhu/inflection"
	"github.com/mbriggs/grail/internal/naming"
	"github.com/mbriggs/grail/recordgen"
)

const packageControllerUsage = `usage: grail generate controller PACKAGE/NAME [--base BASE] [--root] [ACTION ...] [--member PATH:METHOD ...] [--collection PATH:METHOD ...]
       grail generate controller PACKAGE/NAME --from TABLE [--under PARENT] [--only ACTION,...] [--base BASE] [--member PATH:METHOD ...] [--collection PATH:METHOD ...] COLUMN [COLUMN ...]`

const applicationBase = "ApplicationController"

// routedAction is an empty action of a controller that shares its package.
type routedAction struct {
	Name   string // The Go method.
	Page   string // Its view, for a GET.
	Method string
	Route  string // The path below the record or the list, for an action of its own.
	ID     bool   // It acts on one record.
	Custom bool
}

func (a routedAction) Reads() bool { return a.Method == http.MethodGet }

// Variable holds the page inside the register function.
func (a routedAction) Variable() string {
	return strings.ToLower(a.Name[:1]) + a.Name[1:] + "Page"
}

// Handler is the method as web.Methods takes it.
func (a routedAction) Handler(controller string) string {
	method := "(*" + controller + ")." + a.Name
	if a.ID {
		return "web.WithID(" + method + ")"
	}
	return method
}

// Button is the label of the button that runs a write.
func (a routedAction) Button(p packageController) string {
	if a.Custom || a.Name == "Destroy" {
		return sentence(naming.Snake(strings.Replace(a.Name, "Destroy", "Delete", 1))) + " " + words(p.Scope())
	}
	if p.Root && a.Name == "Create" { // Without an ID, one page can have both.
		return "Create " + words(p.Scope())
	}
	return "Save " + words(p.Scope())
}

// packageController is a controller in a package that holds several.
type packageController struct {
	Module, Dir, Package string
	Name                 string // Such as letters.
	Controller           string // Such as Letters.
	Base                 string // Such as OutreachController.
	Actions              []routedAction
	NewPackage           bool
	Root                 bool // Its pages answer at the package's own address, about no record.
	Public               bool // Its base lets visitors in without signing in.
	resource             resource
	pkg                  controllerPackage
}

func (p packageController) Type() string { return p.Controller + "Controller" }

// Register names the function that adds the routes.
func (p packageController) Register() string { return "register" + p.Controller }

// Path is where its views are, and its pages answer unless it is the Root.
func (p packageController) Path() string { return p.Dir + "/" + p.Name }

// Site is where its pages answer.
func (p packageController) Site() string {
	if p.Root {
		return p.Dir
	}
	return p.Path()
}

func (p packageController) Scope() string { return inflection.Singular(p.Name) }

// Row is the data of the pages about one record.
func (p packageController) Row() string {
	name := recordgen.GoName(p.Scope())
	return strings.ToLower(name[:1]) + name[1:] + "Page"
}

func (p packageController) Title() string { return sentence(p.Name) }

// Application reports a controller that starts from the application's own.
func (p packageController) Application() bool { return p.Base == applicationBase }

func (p packageController) BaseType() string {
	if p.Application() {
		return "controllers." + applicationBase
	}
	return p.Base
}

func (p packageController) OwnPaths() bool { return p.resource.OwnPaths }
func (p packageController) Heading() bool  { return !p.resource.NoHeading }

func (p packageController) pick(keep func(routedAction) bool) []routedAction {
	return slices.DeleteFunc(slices.Clone(p.Actions), func(a routedAction) bool { return !keep(a) })
}

func (p packageController) Pages() []routedAction { return p.pick(routedAction.Reads) }
func (p packageController) Writes() []routedAction {
	return p.pick(func(a routedAction) bool { return !a.Reads() })
}
func (p packageController) Standard() []routedAction {
	return p.pick(func(a routedAction) bool { return !a.Custom })
}
func (p packageController) Member() []routedAction {
	return p.pick(func(a routedAction) bool { return a.Custom && (a.ID || p.Root) })
}
func (p packageController) Collection() []routedAction {
	return p.pick(func(a routedAction) bool { return a.Custom && !a.ID && !p.Root })
}

// HasRow reports whether a page is about one record.
func (p packageController) HasRow() bool {
	return slices.ContainsFunc(p.Pages(), func(a routedAction) bool { return a.ID })
}

// Address is an action's path, for the record with the ID 1.
func (p packageController) Address(a routedAction) string {
	at := "/" + p.Site()
	if a.ID {
		at += "/1"
	}
	switch {
	case a.Custom:
		at += "/" + a.Route
	case a.Name == "New" || a.Name == "Edit":
		at += "/" + a.Page
	}
	return at
}

// ButtonPage is the page that has a write's button: one about the same record, or
// about none. It is nil if there is no such page.
func (p packageController) ButtonPage(write routedAction) *routedAction {
	prefer := map[string]string{"Create": "New", "Update": "Edit"}[write.Name]
	var found *routedAction
	for _, page := range p.Pages() {
		if page.ID == write.ID && (found == nil || page.Name == prefer) {
			found = &page
		}
	}
	return found
}

// Tested are the writes that the generated test can send.
func (p packageController) Tested() []routedAction {
	return p.pick(func(a routedAction) bool { return !a.Reads() && p.ButtonPage(a) != nil })
}

// BadAddress has an ID that no record can have.
func (p packageController) BadAddress(a routedAction) string {
	return strings.Replace(p.Address(a), "/1", "/0", 1)
}

func (p packageController) TestName() string {
	return recordgen.GoName(strings.ReplaceAll(p.Path(), "/", "_"))
}

func (p packageController) view(page routedAction) string {
	heading := p.Title()
	if page.Name != "Index" {
		heading = sentence(page.Page) + " " + words(p.Scope())
	}
	if page.Name == "Show" {
		heading = sentence(p.Scope())
	}
	src := "<h2>" + heading + "</h2>\n"
	for _, write := range p.Writes() {
		if at := p.ButtonPage(write); at != nil && at.Name == page.Name {
			src += "{{ ButtonTo(" + strconv.Quote(write.Button(p)) + ", " + p.target(write) + methodOption(write.Method) + ") }}\n"
		}
	}
	return src
}

func (p packageController) target(write routedAction) string {
	switch {
	case write.ID && write.Custom:
		return "view.Paths.Nested(data.ID, " + strconv.Quote(write.Route) + ")"
	case write.ID:
		return "view.Paths.Show(data.ID)"
	case write.Custom:
		return strconv.Quote(p.Address(write))
	}
	return "view.Paths"
}

func methodOption(method string) string {
	if method == http.MethodPost {
		return ""
	}
	return ", method: " + strconv.Quote(strings.ToLower(method))
}

// packagedController writes one of several controllers that share a package and a base.
// Its actions are empty.
func (c cli) packagedController(migrations string, args []string, sqlite bool) error {
	base, args, err := cutFlag(args, "--base")
	if err != nil {
		return err
	}
	pages, args, err := cutTablePages(args)
	if err != nil {
		return err
	}
	if pages.table == "" && pages.parent+pages.only != "" {
		return errors.New("--under and --only need --from TABLE\n" + packageControllerUsage)
	}
	named := len(args)
	args = slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return arg == "--root" })
	root := len(args) < named
	if len(args) == 0 || slices.ContainsFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "-") }) {
		return errors.New(packageControllerUsage)
	}
	p, pkg, err := c.openPackage(args[0], base, sqlite)
	if err != nil {
		return err
	}
	p.Root = root
	if pages.table != "" {
		pages.columns = args[1:]
		return c.packagedTable(p, pkg, migrations, pages)
	}
	if err = p.checkRoot(pkg, pages.collections); err != nil {
		return err
	}
	if err = p.addActions(args[1:], pages.members, pages.collections, pkg); err != nil {
		return err
	}
	return c.publishPackaged(p, pkg, migrations)
}

// openPackage reads the package that a new controller joins, and picks its base.
func (c cli) openPackage(name, base string, sqlite bool) (p packageController, pkg controllerPackage, err error) {
	if p, err = namePackageController(name); err != nil {
		return p, pkg, err
	}
	p.resource.SQLite = sqlite
	if err = c.inspectApplication(&p.resource); err != nil {
		return p, pkg, err
	}
	p.Module = p.resource.Module
	if pkg, err = c.readControllerPackage(p.Dir); err != nil {
		return p, pkg, err
	}
	err = p.chooseBase(pkg, base)
	p.Public = p.Public || c.opensPages()
	return p, pkg, err
}

// cutRoutes takes every "--member path:method" out of the arguments.
func cutRoutes(args []string, name string) (routes, rest []string, err error) {
	for range len(args) {
		var route string
		if route, args, err = takeFlag(args, name); err != nil {
			return nil, nil, err
		}
		if route != "" {
			routes = append(routes, route)
		}
	}
	return routes, args, nil
}

func namePackageController(arg string) (packageController, error) {
	parts := strings.Split(arg, "/")
	for i, part := range parts {
		if parts[i] = naming.Snake(part); !identifier.MatchString(parts[i]) || strings.HasPrefix(parts[i], "_") {
			return packageController{}, fmt.Errorf("%q isn't a controller name\n%s", arg, packageControllerUsage)
		}
	}
	last := len(parts) - 1
	name := parts[last]
	if last == 0 {
		return packageController{}, fmt.Errorf("--base, --root, --member and --collection need a package, such as audience/%s. For the rows of a table, --member and --collection also work with --from TABLE. To add a page to a controller you have, write its method and its line in routes.go\n%s", name, packageControllerUsage)
	}
	for _, dir := range parts[:last] {
		if resourcePackage(dir, "_") != dir || strings.Contains(dir, "_") {
			return packageController{}, fmt.Errorf("%s can't be the name of a controller package. Choose a word that Go code here doesn't use yet, without underscores", dir)
		}
	}
	return packageController{Dir: strings.Join(parts[:last], "/"), Package: parts[last-1],
		Name: name, Controller: recordgen.GoName(name)}, nil
}

// chooseBase finds the controller to start from. A new package gets one of its own.
func (p *packageController) chooseBase(pkg controllerPackage, name string) error {
	if len(pkg.files) == 0 {
		if name != "" {
			return fmt.Errorf("web/controllers/%s has no controllers yet. Leave out --base and it gets a base of its own", p.Dir)
		}
		p.NewPackage, p.Base = true, recordgen.GoName(path.Base(p.Dir))+"Controller"
		if p.Base == p.Type() {
			return fmt.Errorf("%s is the name of the package's base. Give this controller another name", p.Type())
		}
		return nil
	}
	p.Package = pkg.name
	if only := pkg.bases(); name == "" && len(only) == 1 {
		name = only[0]
	} else if name == "" {
		name = path.Base(p.Dir)
	}
	if !pkg.reaches(name) {
		name = pkg.spelled(strings.TrimSuffix(recordgen.GoName(naming.Snake(name)), "Controller") + "Controller")
	}
	if pkg.leaf(name) {
		return fmt.Errorf("%s has pages of its own, so another controller can't start from it. Choose another with --base: %s", name,
			strings.Join(append(pkg.bases(), applicationBase), ", "))
	}
	if name != applicationBase && !pkg.reaches(name) {
		return fmt.Errorf("web/controllers/%s has no %s that embeds %s. Choose one with --base: %s", p.Dir, name, applicationBase,
			strings.Join(append(pkg.bases(), applicationBase), ", "))
	}
	p.Base = name
	p.resource.OwnPaths = p.resource.OwnPaths && !slices.Contains(pkg.chain(name), "Paths")
	p.Public = pkg.public(name)
	return nil
}

func (p *packageController) addActions(names, members, collections []string, pkg controllerPackage) error {
	p.reserve(pkg)
	for _, arg := range names {
		action, ok := standardActions[naming.Snake(arg)]
		if !ok {
			return fmt.Errorf("%q isn't one of index, show, new, create, edit, update and destroy. Add others with --member or --collection, such as --member %s:post", arg, arg)
		}
		if err := p.add(action); err != nil {
			return err
		}
	}
	for i, route := range slices.Concat(members, collections) {
		action, err := customAction(route, i < len(members))
		if err != nil {
			return err
		}
		if err := p.add(action); err != nil {
			return err
		}
	}
	if len(p.Actions) == 0 {
		return errors.New(packageControllerUsage)
	}
	if err := p.checkButtons(); err != nil {
		return err
	}
	return p.checkNames(pkg)
}

// checkRoot refuses a second page at the package's address, whose routes would clash.
func (p packageController) checkRoot(pkg controllerPackage, collections []string) error {
	if !p.Root {
		return nil
	}
	if len(collections) > 0 {
		return errors.New("a page at the package's own address has no list. Use --member instead of --collection")
	}
	for _, file := range pkg.files {
		for node := range ast.Preorder(file.ast) {
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				continue
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			at, literal := call.Args[0].(*ast.BasicLit)
			if ok && literal && sel.Sel.Name == "Resource" && at.Value == strconv.Quote(p.Dir) {
				return fmt.Errorf("%s already has the page at /%s. Add your action there", file.path, p.Dir)
			}
		}
	}
	return nil
}

// checkNames refuses to declare anything twice in the package.
func (p packageController) checkNames(pkg controllerPackage) error {
	for _, name := range []string{p.Type(), p.Register(), p.Row()} {
		if pkg.declared[name] && (name != p.Row() || p.HasRow()) {
			return fmt.Errorf("web/controllers/%s already declares %s", p.Dir, name)
		}
	}
	return nil
}

// checkButtons refuses two buttons that say the same on one page.
func (p packageController) checkButtons() error {
	seen := map[string]string{}
	for _, write := range p.Tested() {
		at := p.ButtonPage(write).Name + write.Button(p)
		if other := seen[at]; other != "" {
			return fmt.Errorf("%s and %s would both have the button %q on one page. Give one another name", other, write.Name, write.Button(p))
		}
		seen[at] = write.Name
	}
	return nil
}

var standardActions = map[string]routedAction{
	"index":   {Name: "Index", Page: "index", Method: http.MethodGet},
	"show":    {Name: "Show", Page: "show", Method: http.MethodGet, ID: true},
	"new":     {Name: "New", Page: "new", Method: http.MethodGet},
	"create":  {Name: "Create", Method: http.MethodPost},
	"edit":    {Name: "Edit", Page: "edit", Method: http.MethodGet, ID: true},
	"update":  {Name: "Update", Method: http.MethodPatch, ID: true},
	"destroy": {Name: "Destroy", Method: http.MethodDelete, ID: true},
}

func customAction(route string, member bool) (routedAction, error) {
	at, method, ok := strings.Cut(route, ":")
	method = strings.ToUpper(method)
	page := naming.Snake(strings.ReplaceAll(at, "-", "_"))
	if !ok || !identifier.MatchString(page) || page[0] == '_' || !slices.Contains([]string{"GET", "POST", "PUT", "PATCH", "DELETE"}, method) {
		return routedAction{}, fmt.Errorf("write %q as a path and a method, such as approve:post", route)
	}
	return routedAction{Name: recordgen.GoName(page), Page: page, Method: method, Route: at, ID: member, Custom: true}, nil
}

func (p *packageController) add(action routedAction) error {
	if why := p.resource.takenAction(action.Name); why != "" {
		return fmt.Errorf("can't generate %s: %s", action.Name, why)
	}
	if p.Root && action.Name == "Index" {
		return errors.New("a page at the package's own address has no list. Use show instead of index")
	}
	action.ID = action.ID && !p.Root
	if slices.ContainsFunc(p.Actions, func(a routedAction) bool { return a.Name == action.Name }) {
		return fmt.Errorf("%s is listed twice", action.Name)
	}
	p.Actions = append(p.Actions, action)
	return nil
}

func (p packageController) render(name string) ([]byte, error) {
	var b bytes.Buffer
	if err := templates.ExecuteTemplate(&b, name+".tmpl", p); err != nil {
		return nil, err
	}
	return format.Source(b.Bytes())
}

func (c cli) publishPackaged(p packageController, pkg controllerPackage, migrations string) error {
	dir := "web/controllers/" + p.Dir + "/"
	files := map[string][]byte{}
	for _, page := range p.Pages() {
		files["web/views/"+p.Path()+"/"+page.Page+".html.grail"] = []byte(p.view(page))
	}
	var err error
	if files[dir+naming.Snake(p.Type())+".go"], err = p.render("package_controller"); err != nil {
		return err
	}
	plans, update, notes, err := c.wirePackaged(p, pkg, files)
	if err != nil {
		return err
	}
	switch {
	case len(p.Pages()) == 0 && len(notes) == 0:
		notes = []string{"No test was written, since no page here can send these. Test them yourself:\n" + p.routeList()}
	case len(notes) == 0:
		if files["web/"+strings.ReplaceAll(p.Path(), "/", "_")+"_test.go"], err = p.render("package_test"); err != nil {
			return err
		}
		notes = p.untested()
	default:
		notes = append(notes, "No test was written, because the generator can't tell that these routes are connected. Test them the way your other pages are:\n"+p.routeList())
	}
	if err := c.publishResource(p.resource, plans, files, migrations, "", "", "", update); err != nil {
		return err
	}
	for _, note := range notes {
		c.say(note)
	}
	return nil
}

// untested names the writes that no page has a button for.
func (p packageController) untested() (notes []string) {
	for _, write := range p.Writes() {
		if p.ButtonPage(write) == nil {
			notes = append(notes, fmt.Sprintf("The test leaves out %s %s, because no page here can send it.", write.Method, p.Address(write)))
		}
	}
	return notes
}

func (p packageController) routeList() string {
	var b strings.Builder
	for _, a := range p.Actions {
		fmt.Fprintf(&b, "\n\t%-6s %s", a.Method, p.Address(a))
	}
	return b.String()
}

// wirePackaged connects the controller at the markers, or says what to add by hand.
func (c cli) wirePackaged(p packageController, pkg controllerPackage, files map[string][]byte) (plans map[string]string, update scaffoldUpdate, notes []string, err error) {
	plans = map[string]string{}
	if p.NewPackage {
		if files["web/controllers/"+p.Dir+"/"+naming.Snake(p.Base)+".go"], err = p.render("package_base"); err != nil {
			return nil, update, nil, err
		}
		update, err = c.wirePackage(p, plans)
		if p.resource.OwnRoutes && err == nil {
			notes = []string{fmt.Sprintf("This application arranges its own routes. Add this where it registers them:\n\n\t%s.Register(web.NewRoutes(mux), app)", p.Package)}
		}
		return plans, update, notes, err
	}
	edit, note, err := pkg.wire(p)
	if err != nil {
		return nil, update, nil, err
	}
	if note != "" {
		return plans, update, []string{note}, nil
	}
	update.edits = append(update.edits, edit)
	registered, err := c.registersPackage(p)
	if err == nil && !registered {
		notes = []string{"No file in web calls this package's Register, so check that something does."}
	}
	return plans, update, notes, err
}

// wirePackage calls the new package's Register at the marker in web/resources.go.
func (c cli) wirePackage(p packageController, plans map[string]string) (update scaffoldUpdate, err error) {
	const file = "web/resources.go"
	if p.resource.OwnRoutes {
		return update, nil
	}
	src, err := readSource(c.path("."), file)
	if errors.Is(err, fs.ErrNotExist) {
		plans["web/routes.go"], plans["main.go"] = "routes", "main"
		src, err = p.resource.render("resources")
	}
	if err != nil {
		return update, err
	}
	update.path = file
	update.routes, err = p.resource.insertRoutes(src, p.Dir, "controllers.Register(web.NewRoutes(mux),application(db))")
	return update, err
}

// registersPackage looks in the web package for a call to this package's Register.
func (c cli) registersPackage(p packageController) (bool, error) {
	entries, err := os.ReadDir(c.path("web"))
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".go" || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		src, err := readSource(c.path("web"), entry.Name())
		if err != nil {
			return false, err
		}
		file, err := parser.ParseFile(token.NewFileSet(), entry.Name(), src, parser.SkipObjectResolution)
		if err != nil {
			return false, err
		}
		name, err := namedImport(file, p.Module+"/web/controllers/"+p.Dir)
		if err != nil || name != "" && calls(file, name, "Register") {
			return err == nil, err
		}
	}
	return false, nil
}

func calls(file *ast.File, pkg, function string) bool {
	for node := range ast.Preorder(file) {
		if call, ok := node.(*ast.CallExpr); ok {
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if ok && typeName(sel.X) == pkg && sel.Sel.Name == function {
				return true
			}
		}
	}
	return false
}

// controllerPackage is what the Go files of a package of controllers declare.
type controllerPackage struct {
	name     string
	set      *token.FileSet
	files    []controllerFile
	embeds   map[string][]string // What each struct embeds, by the type's own name.
	fields   map[string][]string // The fields and methods of each type.
	declared map[string]bool
	imported map[string]bool // The names that its files give to other packages.
}

type controllerFile struct {
	path string
	src  []byte
	ast  *ast.File
}

func newControllerPackage() controllerPackage {
	return controllerPackage{set: token.NewFileSet(), embeds: map[string][]string{}, fields: map[string][]string{}, declared: map[string]bool{}, imported: map[string]bool{}}
}

func (c cli) readControllerPackage(dir string) (pkg controllerPackage, err error) {
	pkg = newControllerPackage()
	within := "web/controllers/" + dir
	entries, err := os.ReadDir(c.path(within))
	if errors.Is(err, fs.ErrNotExist) {
		return pkg, nil
	}
	if err != nil {
		return pkg, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || filepath.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := readSource(c.path(within), name)
		if err != nil {
			return pkg, err
		}
		file, err := parser.ParseFile(pkg.set, within+"/"+name, src, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return pkg, err
		}
		pkg.name = file.Name.Name
		pkg.files = append(pkg.files, controllerFile{within + "/" + name, src, file})
		pkg.read(file)
	}
	return pkg, nil
}

func (pkg controllerPackage) read(file *ast.File) {
	for _, id := range packageNames(file) {
		pkg.declared[id.Name] = true
	}
	for _, spec := range file.Imports {
		pkg.imported[importName(spec)] = true
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv != nil {
				if id, ok := starless(d.Recv.List[0].Type).(*ast.Ident); ok {
					pkg.fields[id.Name] = append(pkg.fields[id.Name], d.Name.Name)
				}
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				if typ, ok := spec.(*ast.TypeSpec); ok {
					pkg.readStruct(typ)
				}
			}
		}
	}
}

func (pkg controllerPackage) readStruct(typ *ast.TypeSpec) {
	record, ok := typ.Type.(*ast.StructType)
	if !ok {
		return
	}
	for _, field := range record.Fields.List {
		for _, name := range field.Names {
			pkg.fields[typ.Name.Name] = append(pkg.fields[typ.Name.Name], name.Name)
		}
		if len(field.Names) == 0 {
			pkg.embeds[typ.Name.Name] = append(pkg.embeds[typ.Name.Name], typeName(field.Type))
		}
	}
}

// typeName is a type's own name, or "" for a pointer or anything unnamed.
func typeName(expr ast.Expr) string {
	switch x := expr.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return x.Sel.Name
	}
	return ""
}

// chain is a struct and everything that it embeds, however deep.
func (pkg controllerPackage) chain(name string) []string {
	names := []string{name}
	for range len(pkg.embeds) {
		for _, n := range names {
			for _, inner := range pkg.embeds[n] {
				if !slices.Contains(names, inner) {
					names = append(names, inner)
				}
			}
		}
	}
	return names
}

// reaches reports a struct here that embeds the application's controller.
func (pkg controllerPackage) reaches(name string) bool {
	return pkg.embeds[name] != nil && slices.Contains(pkg.chain(name), applicationBase)
}

// spelled is a declared name the way this package writes it, such as ApiController.
func (pkg controllerPackage) spelled(name string) string {
	for typ := range pkg.embeds {
		if !pkg.declared[name] && strings.EqualFold(typ, name) {
			return typ
		}
	}
	return name
}

// bases lists the controllers here that have no pages of their own.
func (pkg controllerPackage) bases() (names []string) {
	for name := range pkg.embeds {
		if pkg.reaches(name) && !pkg.leaf(name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// leaf reports a controller with actions, which name it in web.Methods[*Controller].
func (pkg controllerPackage) leaf(name string) bool {
	return slices.ContainsFunc(pkg.files, func(f controllerFile) bool {
		for node := range ast.Preorder(f.ast) {
			index, ok := node.(*ast.IndexExpr)
			if ok && typeName(index.X) == "Methods" && typeName(starless(index.Index)) == name {
				return true
			}
		}
		return false
	})
}

// public reports a base that skips sign-in, itself or through what it embeds.
func (pkg controllerPackage) public(base string) bool {
	chain := pkg.chain(base)
	for _, file := range pkg.files {
		for _, decl := range file.ast.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if ok && fn.Recv != nil && slices.Contains(chain, typeName(starless(fn.Recv.List[0].Type))) && skipsSignIn(fn) {
				return true
			}
		}
	}
	return false
}

// opensPages reports an application whose sign_in filter leaves some pages out, so a
// test can't know which of them need it.
func (c cli) opensPages() bool {
	file, err := parser.ParseFile(token.NewFileSet(), c.path(applicationController), nil, parser.SkipObjectResolution)
	if err != nil {
		return false // The command reports a controller that it can't read elsewhere.
	}
	for node := range ast.Preorder(file) {
		filter, ok := node.(*ast.CompositeLit)
		if !ok {
			continue
		}
		named, limited := false, false
		for _, element := range filter.Elts {
			pair, ok := element.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			switch typeName(pair.Key) {
			case "Name":
				value, ok := pair.Value.(*ast.BasicLit)
				named = ok && value.Value == `"sign_in"`
			case "Before":
			default:
				limited = true
			}
		}
		if named && limited {
			return true
		}
	}
	return false
}

func skipsSignIn(fn *ast.FuncDecl) bool {
	for node := range ast.Preorder(fn) {
		if pair, ok := node.(*ast.KeyValueExpr); ok && typeName(pair.Key) == "Skip" {
			if value, ok := pair.Value.(*ast.BasicLit); ok && value.Value == `"sign_in"` {
				return true
			}
		}
	}
	return false
}

// members are the names that a controller with this base already has.
func (pkg controllerPackage) members(base string) map[string]bool {
	taken := map[string]bool{}
	for _, name := range pkg.chain(base) {
		for _, field := range pkg.fields[name] {
			taken[field] = true
		}
	}
	return taken
}

// registrar is a function that adds routes and has a value of the base.
type registrar struct {
	file         controllerFile
	fn           *ast.FuncDecl
	routes, base string
	marker       token.Pos
}

func (pkg controllerPackage) registrars(base string) (found []registrar) {
	for _, file := range pkg.files {
		for _, decl := range file.ast.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || fn.Recv != nil {
				continue
			}
			r := registrar{file: file, fn: fn, routes: parameter(fn, "Routes"), base: parameter(fn, base)}
			end := fn.Body.End()
			if r.marker = markerIn(pkg.set, file.ast, fn, "// grail:controllers"); r.marker.IsValid() {
				end = r.marker
			}
			if r.base == "" {
				r.base = localOf(fn, base, end)
			}
			if r.routes != "" && r.base != "" {
				found = append(found, r)
			}
		}
	}
	return found
}

// takesRoutes reports a function or method here that could register a controller. One
// such as registerOrders only adds its own.
func (pkg controllerPackage) takesRoutes() bool {
	return slices.ContainsFunc(pkg.files, func(f controllerFile) bool {
		return slices.ContainsFunc(f.ast.Decls, func(decl ast.Decl) bool {
			fn, ok := decl.(*ast.FuncDecl)
			return ok && parameter(fn, "Routes") != "" && (fn.Name.Name == "register" || !strings.HasPrefix(fn.Name.Name, "register"))
		})
	})
}

func parameter(fn *ast.FuncDecl, typ string) string {
	for _, field := range fn.Type.Params.List {
		if typeName(field.Type) == typ && len(field.Names) == 1 {
			return field.Names[0].Name
		}
	}
	return ""
}

// localOf finds a variable that the function makes with a literal of the type,
// before a position.
func localOf(fn *ast.FuncDecl, typ string, before token.Pos) string {
	for _, stmt := range fn.Body.List {
		assign, ok := stmt.(*ast.AssignStmt)
		if !ok || assign.Tok != token.DEFINE || stmt.End() > before || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
			continue
		}
		literal, ok := assign.Rhs[0].(*ast.CompositeLit)
		name, named := assign.Lhs[0].(*ast.Ident)
		if ok && named && typeName(literal.Type) == typ {
			return name.Name
		}
	}
	return ""
}

// wire adds the call at the marker of a function that has the base, or explains it.
func (pkg controllerPackage) wire(p packageController) (edit sourceEdit, note string, err error) {
	found := pkg.registrars(p.Base)
	for _, r := range found {
		if !r.marker.IsValid() {
			continue
		}
		offset := pkg.set.PositionFor(r.marker, false).Offset
		call := p.Register() + "(" + r.routes + ", " + r.base + ")\n\t"
		after, err := format.Source(slices.Insert(bytes.Clone(r.file.src), offset, []byte(call)...))
		return sourceEdit{path: r.file.path, before: r.file.src, after: after}, "", err
	}
	// A function that only registers another controller has the base too.
	i := slices.IndexFunc(found, func(r registrar) bool { return r.fn.Name.IsExported() })
	if i < 0 {
		if !pkg.takesRoutes() {
			call := "makes a " + p.Base + " and calls " + p.Register() + "(root, base)"
			if p.Application() {
				call = "calls " + p.Register() + "(root, app)"
			}
			return edit, fmt.Sprintf("web/controllers/%s doesn't register its own routes yet. Write a Register(root web.Routes, app controllers.ApplicationController) there that %s, and call it from the application's routes.", p.Dir, call), nil
		}
		after := ", once the " + p.Base + " exists"
		if p.Application() {
			after = ""
		}
		return edit, fmt.Sprintf("Add a call to %s(root web.Routes, base %s) where web/controllers/%s registers its routes%s.",
			p.Register(), p.BaseType(), p.Dir, after), nil
	}
	r := found[i]
	return edit, fmt.Sprintf("Add this to %s in %s:\n\n\t%s(%s, %s)\n\nA line of its own that says // grail:controllers lets the generator add the next one.",
		r.fn.Name, r.file.path, p.Register(), r.routes, r.base), nil
}
