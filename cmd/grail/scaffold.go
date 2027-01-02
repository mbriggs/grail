package main

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"github.com/jinzhu/inflection"
	"github.com/mbriggs/grail/internal/naming"
	"github.com/mbriggs/grail/internal/view"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/recordgen"
)

//go:embed scaffold/*.tmpl
var scaffoldFiles embed.FS
var templates = template.Must(template.New("scaffold").Delims("<%", "%>").Funcs(template.FuncMap{"words": words}).ParseFS(scaffoldFiles, "scaffold/*.tmpl"))

type resourceField struct {
	Column, Name, Query, Label, Type, Control, Parent string
	Display, EditValue, EditedText                    string
	Example                                           string // Test helper that supplies a parent ID.
	Choice                                            string // Parent column that names it in a list.
	Association                                       string // Field that Show loads the parent into.
	Placeholder                                       bool   // No earlier scaffold wrote that helper.
	Nullable, Optional, Partial                       bool   // From an existing table.
}

type resource struct {
	LockType                    string
	Module, Package, Domain     string
	Scope, Table                string
	Pages                       string // Its URL and view directory, usually the table.
	Actions                     []pageAction
	Shared                      *packageController // The package it joins, if it has one with others.
	Extra                       []routedAction     // Those from --member and --collection.
	Without                     map[string]bool    // Actions to leave out, such as new.
	Chosen                      bool               // By --only.
	InputName                   string             // The input package, if not the usual one.
	HasExample                  bool               // Another test declares the example helper.
	Associations                map[string]string  // Those of an existing record.
	BaseNames                   map[string]bool    // What the application controller declares.
	Narrow                      bool               // Its ID is an int32.
	OwnPaths, NoHeading         bool               // What the application controller lacks.
	PageTitles                  bool               // The application controller embeds web.ViewContent.
	OwnRoutes                   bool               // The application doesn't use the scaffold's shared files.
	Model, Controller, Relation string
	Fields                      []resourceField
	Parents                     map[string]string
	Modules                     map[string]string // What the packages are called that templates know as domain and parent1.
	References, Unique          []resourceField
	SQLite, Dates, Formatted    bool
	SignedIn                    bool
	SilentLayout                bool           // The application layout does not print notices.
	Under                       *resourceField // The parent in the URL, with --under.
}

func (r resource) render(name string) ([]byte, error) {
	var b bytes.Buffer
	if err := templates.ExecuteTemplate(&b, name+".tmpl", r); err != nil {
		return nil, err
	}
	if strings.HasSuffix(name, ".css") || strings.HasSuffix(name, ".md") {
		return b.Bytes(), nil
	}
	if strings.HasSuffix(name, ".html") || strings.HasSuffix(name, ".text") {
		src, err := view.Format(name+".grail", b.String())
		return []byte(src), err
	}
	src, err := format.Source(b.Bytes())
	if err != nil {
		return nil, err
	}
	return nameModules(src, r.Modules)
}

func (c cli) workdir() (string, error) {
	if c.dir == "" {
		return os.Getwd()
	}
	return filepath.EvalSymlinks(c.dir)
}

func (c cli) applicationModule() (string, error) {
	cwd, err := c.workdir()
	if err != nil {
		return "", err
	}
	dirName, root, err := findModule(cwd)
	if err != nil {
		return "", fmt.Errorf("reading application module: %w", err)
	}
	rel, err := filepath.Rel(dirName, cwd)
	if err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("application must be inside %s", dirName)
	}
	return filepath.ToSlash(filepath.Join(root, rel)), nil
}

func findModule(start string) (string, string, error) {
	for dir := start; ; dir = filepath.Dir(dir) {
		data, err := readSource(dir, "go.mod")
		if err == nil {
			if mod := parseModulePath(data); mod != "" {
				return dir, mod, nil
			}
			return "", "", fmt.Errorf("missing module directive in %s", filepath.Join(dir, "go.mod"))
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", fmt.Errorf("go.mod not found")
		}
	}
}

func parseModulePath(data []byte) string {
	for line := range strings.SplitSeq(string(data), "\n") {
		line, _, _ = strings.Cut(line, "//")
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "module" {
			return strings.Trim(fields[1], "\"`")
		}
	}
	return ""
}

func (r resource) sources(cfg packages) (string, string, error) {
	filename := naming.Snake(r.Controller+"Controller") + ".go"
	controller := filepath.Join("web/controllers", r.controllerDir())
	input := filepath.Join(filepath.FromSlash(r.Domain), r.InputPackage())
	for _, other := range cfg.Records {
		if dir := filepath.Dir(other.Output); dir == input && r.Forms() || dir == controller {
			return "", "", fmt.Errorf("scaffold needs %s, but it contains %s", dir, other.Output)
		}
	}
	return filepath.Join(input, "input.go"), filepath.Join(controller, filename), nil
}

// newSources returns the input and controller files once their packages can take them.
func (c cli) newSources(r resource, cfg packages) (input, controller string, err error) {
	if input, controller, err = r.sources(cfg); err == nil && r.Forms() {
		err = c.checkInputNames(r, input)
	}
	return input, controller, err
}

// checkInputNames refuses a package that already uses a name from the new input file.
func (c cli) checkInputNames(r resource, input string) error {
	dir := filepath.Dir(input)
	files, err := os.ReadDir(c.path(dir))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, file := range files {
		name := filepath.Join(dir, file.Name())
		if file.IsDir() || name == input || filepath.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := parser.ParseFile(token.NewFileSet(), c.path(name), nil, 0)
		if err != nil {
			return err
		}
		for _, declared := range []string{"Input", r.Variable() + "Result"} {
			if src.Scope.Lookup(declared) != nil {
				return fmt.Errorf("%s already declares %s, which %s would declare too. Rename yours first", name, declared, input)
			}
		}
	}
	return nil
}

func (r resource) Example() string { return exampleHelper(r.Scope) }

func exampleHelper(scope string) string { return "example" + recordgen.GoName(scope) }

// Editable returns the field the request test changes. Changing a parent
// would need a second parent record.
func (r resource) Editable() *resourceField {
	for i := range r.Fields {
		if r.Fields[i].Parent == "" {
			return &r.Fields[i]
		}
	}
	return nil
}

func (r resource) InputPackage() string {
	if r.InputName != "" {
		return r.InputName
	}
	return resourcePackage(r.Model, "input")
}

func (r resource) ControllerPackage() string {
	if r.Shared != nil {
		return r.Shared.Package
	}
	return resourcePackage(r.Controller, "actions")
}

// Avoid special Go directories, keywords and existing scaffold imports.
func resourcePackage(name, suffix string) string {
	pkg := strings.ToLower(name)
	switch pkg {
	case "main", "init", "internal", "vendor", "testdata", "web", "controllers", "context", "http", "domain", "sqlite", "record", "model", "pg", "pgx", "math", "sql":
		return pkg + suffix
	}
	_, parentErr := strconv.Atoi(strings.TrimPrefix(pkg, "parent"))
	if !token.IsIdentifier(pkg) || types.Universe.Lookup(pkg) != nil || parentErr == nil {
		return pkg + suffix
	}
	return pkg
}

func (c cli) scaffold(dir string, args []string, sqlite bool) error {
	module, args, err := moduleArgs("scaffold", args)
	if err != nil {
		return err
	}
	name, parent, args, err := scaffoldArgs(args)
	if err != nil {
		return err
	}
	scope := naming.Snake(name)
	table := inflection.Plural(scope)
	migration := "create_" + table
	up, down, err := scaffoldMigration(scope, table, args, sqlite)
	if err != nil {
		return err
	}
	cfg, edit, err := c.packagesFor(module, table, dir)
	if err != nil {
		return err
	}
	i, err := cfg.owner(table)
	if err != nil {
		return err
	}
	target := cfg.Records[i]
	domain := filepath.Dir(target.Output)
	r := resource{SQLite: sqlite,
		Package: target.Package, Domain: filepath.ToSlash(domain),
		Scope: scope, Table: table, Pages: table, Model: recordgen.GoName(scope),
		Controller: recordgen.GoName(table), Relation: recordgen.RelationName(table),
		Modules: map[string]string{"domain": target.Package},
	}
	if bindErr := r.bind(parent, args, cfg); bindErr != nil {
		return bindErr
	}
	input, controller, err := c.newSources(r, cfg)
	if err != nil {
		return err
	}
	if parentErr := c.checkNewTable(&r, dir, cfg); parentErr != nil {
		return parentErr
	}
	if aliasErr := c.keepAliases(&r, input, controller); aliasErr != nil {
		return aliasErr
	}
	r.Module, err = c.applicationModule()
	if err != nil {
		return err
	}
	routesPath := "web/resources.go"
	routes, err := readSource(c.path("."), routesPath)
	fresh := os.IsNotExist(err)
	if fresh {
		routes, err = r.render("resources")
	}
	if err != nil {
		return err
	}
	routes, err = r.addRoute(routes)
	if err != nil {
		return err
	}
	plans := map[string]string{
		input:                       "model",
		controller:                  "controller",
		"web/" + table + "_test.go": "test",
	}
	for _, page := range []string{"index", "show", "new", "edit"} {
		plans["web/views/"+table+"/"+page+".html.grail"] = page + ".html"
	}
	if fresh {
		plans["web/routes.go"] = "routes"
		plans["main.go"] = "main"
	}
	return c.publishResource(r, plans, nil, dir, migration, up, down, scaffoldUpdate{path: routesPath, routes: routes, edits: edit.list()})
}

type scaffoldUpdate struct {
	edits  []sourceEdit
	tidy   func() error
	path   string
	routes []byte
}

const applicationLayout = "web/views/layouts/application.html.grail"

// silentLayout reports whether an existing layout leaves out saved notices, as one
// from an earlier version does.
func silentLayout(root *os.Root) (bool, error) {
	src, err := root.ReadFile(applicationLayout)
	if os.IsNotExist(err) {
		return false, nil
	}
	return !bytes.Contains(src, []byte("view.Notice")), err
}

func (c cli) publishResource(r resource, plans map[string]string, pages map[string][]byte, dir, migration, up, down string, update scaffoldUpdate) (result error) {
	if err := c.checkBootDatabase(r.SQLite); err != nil {
		return err
	}
	root, err := os.OpenRoot(c.path("."))
	if err != nil {
		return err
	}
	defer closeResource(root, &result)
	if r.SilentLayout, err = silentLayout(root); err != nil {
		return err
	}
	var base resource
	if err = c.checkBase(&base); err != nil {
		return err
	}
	r.PageTitles = base.PageTitles
	files, err := r.renderResourceFiles(root, plans)
	if err != nil {
		return err
	}
	if pagesErr := addPages(root, files, pages); pagesErr != nil {
		return pagesErr
	}
	if plans["web/controllers/sessions_controller.go"] != "" {
		filter, filterErr := addSessionFilter(root, applicationController, files)
		if filterErr != nil {
			return filterErr
		}
		if filter != nil {
			update.edits = append(update.edits, *filter)
		}
	}
	migrationName, err := createMigration(root, dir, migration, up, down)
	if err != nil {
		return err
	}
	if err := writeScaffold(root, migrationName, files, update); err != nil {
		return err
	}
	noteSilentLayout(r.SilentLayout)
	return nil
}

// noteSilentLayout says how an earlier layout can show what an action saved.
func noteSilentLayout(silent bool) {
	if silent {
		fmt.Println("to show messages such as \"Product saved.\", add these lines above {{ data }} in " + applicationLayout + "\n  " + `{% if view.Notice != "" %}<p role="status" data-turbo-temporary>{{ view.Notice }}</p>{% end %}` + "\n  " + `{% if view.Alert != "" %}<p role="alert" data-turbo-temporary>{{ view.Alert }}</p>{% end %}`)
	}
}

// createMigration writes the migration, if there is one, and returns its path in root.
func createMigration(root *os.Root, dir, name, up, down string) (string, error) {
	within, err := filepath.Rel(root.Name(), dir)
	if err != nil || !filepath.IsLocal(within) {
		return "", fmt.Errorf("migration directory must be inside %s", root.Name())
	}
	if name == "" {
		return "", nil
	}
	path, err := migrate.Create(dir, name, up, down)
	if err != nil {
		return "", err
	}
	return filepath.Join(within, filepath.Base(path)), nil
}

// addPages adds views that need no template.
func addPages(root *os.Root, files, pages map[string][]byte) error {
	for path, src := range pages {
		if _, err := root.Lstat(path); !os.IsNotExist(err) {
			return fmt.Errorf("refusing to overwrite %s", path)
		}
		files[path] = src
	}
	return nil
}

// Render all files before writing the migration. Shared templates are
// installed once, while a resource-specific file must never be overwritten.
func (r resource) renderResourceFiles(root *os.Root, plans map[string]string) (map[string][]byte, error) {
	shared := map[string]string{
		"db/migrations.go":             "migrations",
		"internal/boot/database.go":    "database",
		"internal/testapp/database.go": "test_database",
		"web/application_test.go":      "application_test",
		applicationController:          "views",
		"web/views.go":                 "files",
		"web/assets/app.css":           "app.css",
		applicationLayout:              "layout.html",
	}
	if r.OwnRoutes {
		shared = nil
	}
	for file, key := range shared {
		if _, statErr := root.Lstat(file); os.IsNotExist(statErr) {
			plans[file] = key
		} else if statErr != nil {
			return nil, statErr
		}
	}
	files := map[string][]byte{}
	for rel, key := range plans {
		if _, statErr := root.Lstat(rel); !os.IsNotExist(statErr) {
			return nil, fmt.Errorf("refusing to overwrite %s", rel)
		}
		data, renderErr := r.render(key)
		if renderErr != nil {
			return nil, fmt.Errorf("%s: %w", rel, renderErr)
		}
		files[rel] = data
	}
	return files, nil
}

func (r resource) addRoute(src []byte) ([]byte, error) {
	return r.insertRoutes(src, r.ControllerPackage(), r.registration())
}

func (r resource) registration() string {
	if r.Under != nil {
		return fmt.Sprintf(`web.NewRoutes(mux).Scope("%s/{%s}").Resources(%q,"id",controllers.Actions(application(db)))`, r.ParentTable(), r.Under.Column, r.Pages)
	}
	return fmt.Sprintf(`const path%[1]s = %[2]q
	web.NewRoutes(mux).Resources(path%[1]s,"id",controllers.Actions(application(db),path%[1]s))`, r.Controller, r.Pages)
}

// Inspect the source before generating a migration. The application's
// record package may not exist yet, so this cannot require a build.
func (r resource) insertRoutes(src []byte, controllerPackage, registration string) ([]byte, error) {
	files := token.NewFileSet()
	file, err := parser.ParseFile(files, "web/resources.go", src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var marker token.Pos
	for _, group := range file.Comments {
		for _, c := range group.List {
			if strings.TrimSpace(c.Text) != "// grail:resources" {
				continue
			}
			pos := files.PositionFor(c.Pos(), false)
			if len(bytes.TrimSpace(src[pos.Offset-pos.Column+1:pos.Offset])) != 0 {
				continue
			}
			if marker.IsValid() {
				return nil, errors.New("web/resources.go needs only one // grail:resources marker")
			}
			marker = c.Pos()
		}
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil || marker <= fn.Body.Pos() || marker >= fn.Body.End() {
			continue
		}
		if err := r.checkRouteDB(file, fn); err != nil {
			return nil, err
		}
		offset := files.PositionFor(marker, false).Offset
		line := strings.ReplaceAll(registration, "application(db)", routeApplication(fn)) + "\n\t"
		return r.registerRoutes(files, file, src, offset, controllerPackage, line)
	}
	return nil, errors.New("web/resources.go needs a standalone // grail:resources marker inside the route function")
}

// Reuse the shared controller under its local name. Older applications
// construct one from db at each registration.
func routeApplication(fn *ast.FuncDecl) string {
	for _, field := range fn.Type.Params.List {
		sel, ok := field.Type.(*ast.SelectorExpr)
		if ok && sel.Sel.Name == "ApplicationController" && len(field.Names) == 1 {
			return field.Names[0].Name
		}
	}
	return "application(db)"
}

// An edited routes file can use a different name for web or contain
// only standard library handlers. Only qualify the generated declaration.
const frameworkWeb = "github.com/mbriggs/grail/web"

func (r resource) registerRoutes(files *token.FileSet, file *ast.File, src []byte, offset int, controllerPackage, line string) ([]byte, error) {
	resourcePath := r.Module + "/web/controllers"
	if controllerPackage != "" {
		resourcePath += "/" + controllerPackage
	}
	var imports, aliases []string
	for _, item := range []struct{ qualifier, path string }{{"web", frameworkWeb}, {"controllers", resourcePath}} {
		if !strings.Contains(line, item.qualifier+".") {
			continue
		}
		name, err := namedImport(file, item.path)
		if err != nil {
			return nil, err
		}
		if name == "" {
			name = filepath.Base(item.path)
			spec := strconv.Quote(item.path)
			if item.path == resourcePath {
				if alias := availableName(file, name); alias != name {
					name, spec = alias, alias+" "+spec
				}
			}
			imports = append(imports, spec)
		}
		aliases = append(aliases, item.qualifier+".", name+".")
	}
	line = strings.NewReplacer(aliases...).Replace(line)
	src = slices.Insert(src, offset, []byte(line)...)
	if len(imports) > 0 {
		src = insertRouteImports(files, file, src, strings.Join(imports, "\n"))
	}
	return format.Source(src)
}

// A resource like Order may need the same qualifier as an existing package
// or a local variable in Routes. Keep the application's spelling intact.
func availableName(file *ast.File, name string) string {
	used := map[string]bool{}
	for node := range ast.Preorder(file) {
		switch n := node.(type) {
		case *ast.Ident:
			used[n.Name] = true
		case *ast.ImportSpec:
			if n.Name == nil {
				path, _ := strconv.Unquote(n.Path.Value)
				used[filepath.Base(path)] = true
			}
		}
	}
	for used[name] {
		name += "actions"
	}
	return name
}

func insertRouteImports(files *token.FileSet, file *ast.File, src []byte, imports string) []byte {
	for _, decl := range file.Decls {
		if g, ok := decl.(*ast.GenDecl); ok && g.Tok == token.IMPORT && g.Rparen.IsValid() {
			offset := files.PositionFor(g.Rparen, false).Offset
			if src[offset-1] != '\n' {
				imports = "\n" + imports
			}
			return slices.Insert(src, offset, []byte(imports+"\n")...)
		}
	}
	afterPackage := files.PositionFor(file.Name.End(), false).Offset
	return slices.Insert(src, afterPackage, []byte("\nimport (\n"+imports+"\n)\n")...)
}

func namedImport(file *ast.File, want string) (string, error) {
	for _, imp := range file.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		if path != want {
			continue
		}
		if imp.Name == nil {
			return filepath.Base(path), nil
		}
		if imp.Name.Name == "_" || imp.Name.Name == "." {
			return "", fmt.Errorf("need a named %s import", path)
		}
		return imp.Name.Name, nil
	}
	return "", nil
}

// Only diagnose known database handles. Applications can supply their own.
func (r resource) checkRouteDB(file *ast.File, fn *ast.FuncDecl) error {
	for _, field := range fn.Type.Params.List {
		if !slices.ContainsFunc(field.Names, func(name *ast.Ident) bool { return name.Name == "db" }) {
			continue
		}
		var typ bytes.Buffer
		if err := format.Node(&typ, token.NewFileSet(), ast.Unparen(field.Type)); err != nil {
			return err
		}
		for _, imp := range file.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			name := filepath.Base(path)
			if imp.Name != nil {
				name = imp.Name.Name
			}
			switch {
			case path == "database/sql" && typ.String() == "*"+name+".DB" && !r.SQLite:
				return errors.New("web/resources.go uses SQLite: run grail generate scaffold --sqlite or set GRAIL_SQLITE_PATH")
			case path == "github.com/mbriggs/grail/record/pg" && typ.String() == name+".DB" && r.SQLite:
				return errors.New("web/resources.go uses PostgreSQL: omit --sqlite and unset GRAIL_SQLITE_PATH")
			}
		}
	}
	return nil
}

// Publish the routes last. Only remove files this invocation created.
func writeScaffold(root *os.Root, migration string, files map[string][]byte, update scaffoldUpdate) (err error) {
	var created []string
	if migration != "" {
		created = append(created, migration)
	}
	defer func() {
		if err != nil {
			for _, path := range created {
				err = errors.Join(err, root.Remove(path))
			}
		}
	}()
	for _, path := range slices.Sorted(maps.Keys(files)) {
		if err := root.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		f, err := root.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err != nil {
			return err
		}
		created = append(created, path)
		_, writeErr := f.Write(files[path])
		if err := errors.Join(writeErr, f.Close()); err != nil {
			return err
		}
	}
	// Tidy needs the new imports. Keep routes and the sign-in filter unpublished
	// until the Go tool succeeds so failures can be retried safely.
	if update.tidy != nil {
		if err := update.tidy(); err != nil {
			return err
		}
	}
	if err := update.publish(root); err != nil {
		return err
	}
	for _, path := range created {
		fmt.Println(filepath.Join(root.Name(), path))
	}
	return nil
}

func (u scaffoldUpdate) publish(root *os.Root) (err error) {
	for _, edit := range u.edits {
		if err = edit.replace(root, edit.before, edit.after); err != nil {
			return err
		}
		defer func() {
			if err != nil {
				err = errors.Join(err, edit.replace(root, edit.after, edit.before))
			}
		}()
	}
	if u.path == "" {
		return nil
	}
	return replaceFile(root, u.path, u.routes, 0644)
}

func (r *resource) integerType() string {
	if r.SQLite {
		return "int64"
	}
	return "int32"
}

func (r *resource) bindFields(args []string, cfg packages) error {
	fields := map[string]bool{"Save": true, "Validate": true, "ID": true, "CreatedAt": true, "UpdatedAt": true, "LockVersion": true}
	queries := map[string]bool{}
	for _, arg := range args {
		if lockVersion(arg) && r.LockType == "" {
			r.LockType = "int64"
			continue
		}
		col, kind, index, err := splitColumn(arg)
		if err != nil {
			return err
		}
		f := resourceField{Column: col, Name: recordgen.GoName(col), Query: recordgen.QueryField(col), Label: sentence(col)}
		if col[0] == '_' || fields[f.Name] || queries[f.Query] {
			return fmt.Errorf("invalid or conflicting field %q", col)
		}
		fields[f.Name], queries[f.Query] = true, true
		if addErr := r.addField(f, kind, arg, cfg); addErr != nil {
			return addErr
		}
		if index == "uniq" {
			r.Unique = append(r.Unique, r.Fields[len(r.Fields)-1])
		}
	}
	if len(r.Fields) == 0 {
		return fmt.Errorf("expected an editable field alongside lock_version")
	}
	return nil
}

func (r *resource) parentRelation(cfg packages, table string) (string, error) {
	i, err := cfg.owner(table)
	if err != nil {
		return "", err
	}
	dir := filepath.ToSlash(filepath.Dir(cfg.Records[i].Output))
	alias := "domain"
	if dir != r.Domain {
		if r.Parents == nil {
			r.Parents = make(map[string]string)
		}
		alias = fmt.Sprintf("parent%d", i)
		r.Parents[alias] = dir
		if r.Modules != nil {
			r.Modules[alias] = cfg.Records[i].Package
		}
	}
	return alias + "." + recordgen.RelationName(table), nil
}

func scaffoldMigration(scope, table string, args []string, sqlite bool) (string, string, error) {
	if len(args) == 0 || !identifier.MatchString(scope) || scope[0] == '_' || inflection.Singular(table) != scope || strings.HasPrefix(table, "join_table_") {
		return "", "", fmt.Errorf("expected a singular resource name and at least one field")
	}
	migration := "create_" + table
	dialect := postgresDDL
	if sqlite {
		dialect = sqliteDDL
	}
	return dialect.columns(migration, args, true)
}

func (r *resource) addField(f resourceField, kind, arg string, cfg packages) error {
	f.EditValue, f.EditedText = "42", "42"
	switch kind {
	case "references":
		parent := strings.TrimSuffix(f.Column, "_id")
		relation, err := r.parentRelation(cfg, inflection.Plural(parent))
		if err != nil {
			return err
		}
		f.Type, f.Parent = "int64", relation
		f.Example = exampleHelper(parent)
		f.Label = strings.TrimSuffix(f.Label, " ID") + " ID"
		r.References = append(r.References, f)
	case "text":
		f.Type, f.Control = "string", "textarea"
	case "string":
		f.Type = "string"
	case "date":
		r.Dates = true
		f.Type, f.Display = "time.Time", `.Format("2006-01-02")`
		f.EditValue, f.EditedText = "2025-03-01", "2025-03-01"
	case "timestamp", "datetime":
		r.Dates = true
		f.Type, f.Control = "time.Time", "timestamp"
		f.Label += " (UTC)"
		f.Display = `.UTC().Format("2006-01-02T15:04:05.999999999Z07:00")`
		f.EditValue, f.EditedText = "2025-03-01T02:30", "2025-03-01T02:30:00Z"
	case "boolean":
		f.Type = "bool"
		f.EditValue, f.EditedText = "0", "false"
	case "bigint":
		f.Type = "int64"
	case "float":
		f.Type = "float64"
	case "decimal", "uuid":
		r.Formatted = true
		f.Control = kind
		if kind == "uuid" {
			f.Type, f.Display = "pgtype.UUID", ".String()"
			f.EditValue = "72a907d2-9700-496b-a891-6cc7fe4a1536"
		} else {
			f.Type, f.Display = "pgtype.Numeric", ".Value()"
			f.EditValue = "-9999999999999999.9999999999999999"
		}
		if r.SQLite {
			f.Type, f.Display = "string", ""
		}
		f.EditedText = f.EditValue
	case "integer":
		f.Type = r.integerType()
	default:
		return fmt.Errorf("unsupported scaffold field %q, use string, text, integer, bigint, float, decimal, uuid, date, datetime, timestamp, boolean or references", arg)
	}
	r.Fields = append(r.Fields, f)
	return nil
}

// Routes use the same record.DB on both engines. Check the adapter at startup
// before creating engine-specific migrations or editing the application.
func (c cli) checkBootDatabase(sqlite bool) error {
	const path = "internal/boot/database.go"
	src, err := readSource(c.path("."), path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.ImportsOnly)
	if err != nil {
		return err
	}
	var hasSQLite, hasPG bool
	for _, imp := range file.Imports {
		pkg, _ := strconv.Unquote(imp.Path.Value)
		switch pkg {
		case "github.com/mbriggs/grail/record/sqlite":
			hasSQLite = true
		case "github.com/mbriggs/grail/record/pg":
			hasPG = true
		}
	}
	// Custom startup code may use both engines or supply its own adapter.
	if hasSQLite == hasPG {
		return nil
	}
	if hasSQLite && !sqlite {
		return errors.New(path + " uses SQLite: pass --sqlite or set GRAIL_SQLITE_PATH")
	}
	if hasPG && sqlite {
		return errors.New(path + " uses PostgreSQL: omit --sqlite and unset GRAIL_SQLITE_PATH")
	}
	return nil
}
