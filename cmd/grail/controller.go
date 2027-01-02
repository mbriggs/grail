package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/jinzhu/inflection"
	"github.com/mbriggs/grail/internal/naming"
	"github.com/mbriggs/grail/recordgen"
	"github.com/mbriggs/grail/web"
)

const controllerUsage = `usage: grail generate controller NAME ACTION ...
       grail generate controller NAME --json ACTION ...
       grail generate controller NAME --from TABLE [--under PARENT] [--only ACTION,...] [--member PATH:METHOD ...] [--collection PATH:METHOD ...] COLUMN [COLUMN ...]
       grail generate controller PACKAGE/NAME [--base BASE] [--root] [ACTION ...] [--member PATH:METHOD ...] [--collection PATH:METHOD ...]
       grail generate controller PACKAGE/NAME --from TABLE [--base BASE] and what --from takes above`

// controller writes pages that need no new table, for named actions or for the rows
// of a table that already has generated records.
func (c cli) controller(migrations string, args []string) error {
	sqlite := len(args) > 0 && args[0] == "--sqlite"
	if sqlite {
		args = args[1:]
	}
	if slices.ContainsFunc(args, packaged) && !extendsTable(args) {
		return c.packagedController(migrations, args, sqlite)
	}
	pages, args, err := cutTablePages(args)
	if err != nil {
		return err
	}
	script := slices.Contains(args, "--json")
	args = slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return arg == "--json" })
	if pages.table == "" && (len(args) < 2 || pages.parent+pages.only != "") || pages.table != "" && script {
		return errors.New(controllerUsage)
	}
	name, err := controllerName(args)
	if err != nil {
		return err
	}
	r := resource{SQLite: sqlite, Scope: name, Pages: name, Controller: recordgen.GoName(name)}
	if err = c.inspectApplication(&r); err != nil {
		return err
	}
	if pages.table == "" {
		return c.actionController(r, migrations, args[1:], script)
	}
	pages.columns = args[1:]
	return c.tableController(r, migrations, pages)
}

// extendsTable reports routes of its own for a controller that has a table and no package.
func extendsTable(args []string) bool {
	from := slices.ContainsFunc(args, func(arg string) bool { return arg == "--from" || strings.HasPrefix(arg, "--from=") })
	return from && !slices.ContainsFunc(args, func(arg string) bool {
		flag, _, _ := strings.Cut(arg, "=")
		return strings.Contains(arg, "/") || flag == "--base" || flag == "--root"
	})
}

// packaged reports an argument that only a controller in a package has.
func packaged(arg string) bool {
	flag, _, _ := strings.Cut(arg, "=")
	return strings.Contains(arg, "/") || slices.Contains([]string{"--base", "--root", "--member", "--collection"}, flag)
}

func controllerName(args []string) (string, error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "_") || !identifier.MatchString(naming.Snake(args[0])) {
		return "", errors.New(controllerUsage)
	}
	return naming.Snake(args[0]), nil
}

// inspectApplication notes how this application differs from a generated one.
func (c cli) inspectApplication(r *resource) (err error) {
	if r.Module, err = c.applicationModule(); err != nil {
		return err
	}
	if r.OwnRoutes, err = c.ownRoutes(); err != nil {
		return err
	}
	return c.checkBase(r)
}

// cutFlags takes the value of each named flag, or "" for one that is missing.
func cutFlags(args []string, names ...string) (values, rest []string, err error) {
	for _, name := range names {
		var value string
		if value, args, err = cutFlag(args, name); err != nil {
			return nil, nil, err
		}
		values = append(values, value)
	}
	return values, args, nil
}

// cutFlag takes a flag out of the arguments that can be there once.
func cutFlag(args []string, name string) (string, []string, error) {
	value, rest, err := takeFlag(args, name)
	if err == nil && slices.ContainsFunc(rest, func(arg string) bool { return arg == name || strings.HasPrefix(arg, name+"=") }) {
		return "", nil, fmt.Errorf("%s is there twice", name)
	}
	return value, rest, err
}

// takeFlag takes the first "--name value" or "--name=value" out of the arguments.
func takeFlag(args []string, name string) (string, []string, error) {
	for i, arg := range args {
		value, joined := strings.CutPrefix(arg, name+"=")
		width := 1
		if !joined {
			if arg != name {
				continue
			}
			if width = 2; i+1 < len(args) {
				value = args[i+1]
			}
		}
		if value == "" || strings.HasPrefix(value, "-") {
			return "", nil, fmt.Errorf("%s needs a value", name)
		}
		return value, slices.Delete(slices.Clone(args), i, i+width), nil
	}
	return "", args, nil
}

// pageAction is one page of a controller without a table, or one that a script calls.
type pageAction struct {
	Name, Page, Path string
	Method           string // The HTTP method.
	Standard         bool   // Bound by its own web.Methods field.
}

// Variable names the page inside Actions.
func (a pageAction) Variable() string {
	return strings.ToLower(a.Name[:1]) + a.Name[1:] + "Page"
}

// Reads reports an action without a body.
func (a pageAction) Reads() bool { return a.Method == "GET" }

// Input names the type of an action's body.
func (a pageAction) Input() string { return strings.ToLower(a.Name[:1]) + a.Name[1:] + "Input" }

// Writes reports whether any action takes a body.
func (r resource) Writes() bool {
	return slices.ContainsFunc(r.Actions, func(a pageAction) bool { return !a.Reads() })
}

// CustomActions are the actions without a web.Methods field.
func (r resource) CustomActions() []pageAction {
	return slices.DeleteFunc(slices.Clone(r.Actions), func(a pageAction) bool { return a.Standard })
}

// Title is the controller's heading, such as Stock reports.
func (r resource) Title() string { return sentence(naming.Snake(r.Controller)) }

// sentence starts with a capital, as in Client product. words doesn't.
func sentence(name string) string {
	text := words(name)
	return strings.ToUpper(text[:1]) + text[1:]
}

func words(name string) string {
	parts := strings.Split(name, "_")
	for i, part := range parts {
		if upper := strings.ToUpper(part); len(part) > 1 && recordgen.GoName(part) == upper {
			parts[i] = upper // Such as SKU.
		}
	}
	return strings.Join(parts, " ")
}

// takenAction says why a page can't use a name. A method on the controller would hide
// one that the application or its layout calls.
func (r resource) takenAction(name string) string {
	switch name {
	case "Filters", "Helpers", "LoadViews", "Controller", "ApplicationController", "ApplicationHelper", "Heading", "Paths", "Files", "DB", "UserID", "RedirectToLogin", "ReturnTo":
		return "controllers already use that name"
	}
	base := reflect.TypeFor[*web.Controller]()
	_, method := base.MethodByName(name)
	_, field := base.Elem().FieldByName(name)
	if method || field || r.BaseNames[name] {
		return "controllers already use that name"
	}
	return ""
}

// bind gives an action its method and path, or says why it can't have one.
func (r resource) bindAction(a *pageAction, script bool) string {
	root := r.Pages
	writes := map[string]string{"Create": "POST", "Update": "PATCH", "Destroy": "DELETE"}[a.Name]
	switch {
	case a.Name == "Index" || a.Name == "Show":
		a.Standard, a.Path = true, root
	case writes != "" && !script:
		return fmt.Sprintf("it changes data, so it isn't a page. Write the method yourself and bind it in Actions, as in\n\n  %[1]s: (*%[2]sController).%[1]s,\n\nOne that acts on a single record goes under Member, as in\n\n  Member: web.Custom[*%[2]sController]{\"POST cancel\": web.WithID((*%[2]sController).Cancel)},", a.Name, r.Controller)
	case writes != "":
		a.Standard, a.Path, a.Method = true, root, writes
	case a.Name == "New" || a.Name == "Edit":
		if a.Standard = true; script {
			return "it is a page with a form"
		}
	case script:
		a.Method = "POST"
	}
	return ""
}

func (r *resource) bindActions(names []string, script bool) error {
	seen := map[string]bool{}
	for _, arg := range names {
		page := naming.Snake(arg)
		if !identifier.MatchString(page) || page[0] == '_' {
			return fmt.Errorf("%q isn't an action name\n%s", arg, controllerUsage)
		}
		action := pageAction{Name: recordgen.GoName(page), Page: page, Path: r.Pages + "/" + strings.ReplaceAll(page, "_", "-"), Method: "GET"}
		why := r.takenAction(action.Name)
		if why == "" {
			why = r.bindAction(&action, script)
		}
		if why != "" {
			return fmt.Errorf("can't generate %s: %s", action.Name, why)
		}
		if seen[action.Name] {
			return fmt.Errorf("%s is listed twice", action.Name)
		}
		seen[action.Name] = true
		r.Actions = append(r.Actions, action)
	}
	if seen["Index"] && seen["Show"] {
		return errors.New("a page for each record needs its table. Use --from TABLE, or grail generate scaffold for a new one")
	}
	return nil
}

func (c cli) actionController(r resource, migrations string, names []string, script bool) error {
	if err := r.bindActions(names, script); err != nil {
		return err
	}
	if script {
		return c.scriptController(r, migrations)
	}
	return c.pageController(r, migrations)
}

func (c cli) pageController(r resource, migrations string) error {
	dir := "web/controllers/" + r.ControllerPackage()
	plans := map[string]string{
		dir + "/" + naming.Snake(r.Controller+"Controller") + ".go": "page_controller",
		"web/" + r.Pages + "_test.go":                               "page_test",
	}
	pages := map[string][]byte{}
	for _, action := range r.Actions {
		heading := sentence(action.Page)
		if action.Path == r.Pages {
			heading = r.Title()
		}
		pages["web/views/"+r.Pages+"/"+action.Page+".html.grail"] = []byte("<h2>" + heading + "</h2>\n")
	}
	return c.publishController(r, migrations, plans, pages, r.actionRoutes())
}

// scriptController writes actions that read and answer JSON, without a page.
func (c cli) scriptController(r resource, migrations string) error {
	return c.publishController(r, migrations, map[string]string{
		"web/controllers/" + r.ControllerPackage() + "/" + naming.Snake(r.Controller+"Controller") + ".go": "script_controller",
		"web/" + r.Pages + "_test.go": "script_test",
	}, nil, r.actionRoutes())
}

func (r resource) actionRoutes() string {
	variable := strings.ToLower(r.Controller[:1]) + r.Controller[1:] + "Actions"
	registration := variable + ":=controllers.Actions(application(db))"
	for _, action := range r.Actions {
		handler := "Custom(" + strconv.Quote(action.Name) + ")"
		if action.Standard {
			handler = action.Name
		}
		registration += fmt.Sprintf("\n\tweb.NewRoutes(mux).Collection(%q,%q,%s.%s)", action.Method, action.Path, variable, handler)
	}
	return registration
}

// publishController adds the routes at the marker in web/resources.go. An application
// that arranges its routes another way gets them printed, and none of the files a
// scaffold shares.
func (c cli) publishController(r resource, migrations string, plans map[string]string, pages map[string][]byte, registration string) error {
	const path = "web/resources.go"
	update := scaffoldUpdate{path: path}
	src, err := readSource(c.path("."), path)
	if errors.Is(err, fs.ErrNotExist) && !r.OwnRoutes {
		plans["web/routes.go"], plans["main.go"] = "routes", "main"
		src, err = r.render("resources")
	}
	if !r.OwnRoutes {
		if err == nil {
			update.routes, err = r.insertRoutes(src, r.ControllerPackage(), registration)
		}
		if err != nil {
			return err
		}
		return c.publishResource(r, plans, pages, migrations, "", "", "", update)
	}
	delete(plans, "web/"+r.Pages+"_test.go")
	if err := c.publishResource(r, plans, pages, migrations, "", "", "", scaffoldUpdate{}); err != nil {
		return err
	}
	registration = strings.ReplaceAll(registration, "controllers.Actions(application(db)", r.ControllerPackage()+".Actions(app")
	fmt.Printf("This application arranges its own routes. Add these where it registers them, and test the pages the way its other tests do:\n\n\t%s\n", registration)
	return nil
}

// ownRoutes reports an application without the marker that generated routes go under.
func (c cli) ownRoutes() (bool, error) {
	src, err := readSource(c.path("."), "web/resources.go")
	if err == nil {
		return !strings.Contains(string(src), "// grail:resources"), nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	_, err = os.Stat(c.path("web/routes.go"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// tablePages says which rows a controller shows, and what it does with them.
type tablePages struct {
	table, parent, only           string
	members, collections, columns []string
}

// cutTablePages takes the flags out of the arguments. What is left names the columns.
func cutTablePages(args []string) (pages tablePages, rest []string, err error) {
	flags, args, err := cutFlags(args, "--from", "--under", "--only")
	if err != nil {
		return pages, nil, err
	}
	pages.table, pages.parent, pages.only = flags[0], flags[1], flags[2]
	if pages.members, args, err = cutRoutes(args, "--member"); err != nil {
		return pages, nil, err
	}
	pages.collections, args, err = cutRoutes(args, "--collection")
	return pages, args, err
}

func (c cli) tableController(r resource, migrations string, pages tablePages) error {
	table, parent, columns := pages.table, pages.parent, pages.columns
	if err := r.keepOnly(pages.only); err != nil {
		return err
	}
	if err := r.addRoutes(pages.members, pages.collections); err != nil {
		return err
	}
	cfg, err := c.readPackages()
	if err != nil {
		return err
	}
	record, err := c.tableRecord(&r, table, cfg)
	if err != nil {
		return err
	}
	if len(columns) == 0 {
		return record.suggest(r.commandName(), table, parent, r)
	}
	if parent != "" {
		parent = parentColumn(parent)
	}
	missing, err := r.bindRecord(record, parent, columns, cfg)
	if err != nil {
		return err
	}
	if r.InputName, err = c.spareInput(r); err != nil {
		return err
	}
	input, controller, err := c.newSources(r, cfg)
	if err != nil {
		return err
	}
	if err = c.checkParents(&r, migrations, cfg); err != nil {
		return err
	}
	if err = c.keepAliases(&r, input, controller); err != nil {
		return err
	}
	if r.Shared != nil {
		err = c.publishShared(r, migrations, r.plans(input, controller))
	} else {
		err = c.publishController(r, migrations, r.plans(input, controller), r.extraViews(), r.registration())
	}
	if err != nil {
		return err
	}
	r.report(missing)
	if note := r.extraNote(); note != "" {
		c.say(note)
	}
	return nil
}

// tableRecord names the pages after a table, and reads its record and parents.
func (c cli) tableRecord(r *resource, table string, cfg packages) (record existingRecord, err error) {
	i, err := cfg.owner(table)
	if err != nil {
		return record, err
	}
	target := cfg.Records[i]
	r.Table, r.Package, r.Domain = table, target.Package, filepath.ToSlash(filepath.Dir(target.Output))
	r.Modules = map[string]string{"domain": target.Package}
	r.Scope = inflection.Singular(table)
	r.Model, r.Relation = recordgen.GoName(r.Scope), recordgen.RelationName(table)
	if record, err = c.readRecord(target.Output, r.Model); err != nil {
		return record, err
	}
	if record.table != "" && record.table != table {
		return record, fmt.Errorf("there is no table %s. Did you mean %s?", table, record.table)
	}
	err = c.findParents(&record, cfg)
	return record, err
}

// IDType is the type of the record's ID.
func (r resource) IDType() string {
	if r.Narrow {
		return "int32"
	}
	return "int64"
}

// Repeatable reports whether the same form can be saved twice.
func (r resource) Repeatable() bool {
	return !slices.ContainsFunc(r.Unique, func(f resourceField) bool { return !f.Partial })
}

func (r resource) Widen(id string) string {
	if r.Narrow {
		return "int64(" + id + ")"
	}
	return id
}

func (r resource) WidenParent() string {
	id := "row." + r.Under.Name
	if r.Under.Type == "int32" {
		return "int64(" + id + ")"
	}
	return id
}

// checkBase finds what an application controller of its own leaves for this one to add.
func (c cli) checkBase(r *resource) error {
	src, err := readSource(c.path("."), applicationController)
	if errors.Is(err, fs.ErrNotExist) {
		r.PageTitles = true
		return nil // The scaffold writes it.
	}
	if err != nil {
		return err
	}
	file, err := parser.ParseFile(token.NewFileSet(), applicationController, src, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	r.OwnPaths, r.NoHeading, r.PageTitles, r.BaseNames = true, true, false, map[string]bool{}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv != nil && isNamed(starless(d.Recv.List[0].Type), "ApplicationController") {
				r.BaseNames[d.Name.Name] = true
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				if typ, ok := spec.(*ast.TypeSpec); ok && typ.Name.Name == "ApplicationController" {
					r.readBase(typ)
				}
			}
		}
	}
	return nil
}

func starless(expr ast.Expr) ast.Expr {
	if star, ok := expr.(*ast.StarExpr); ok {
		return star.X
	}
	return expr
}

func (r *resource) readBase(typ *ast.TypeSpec) {
	record, ok := typ.Type.(*ast.StructType)
	if !ok {
		return
	}
	for _, field := range record.Fields.List {
		if sel, ok := field.Type.(*ast.SelectorExpr); ok && len(field.Names) == 0 {
			switch sel.Sel.Name {
			case "Paths":
				r.OwnPaths = false
			case "ViewContent":
				r.PageTitles = true
			}
		}
		for _, name := range field.Names {
			r.BaseNames[name.Name] = true
			if name.Name == "Heading" {
				r.NoHeading = false
			}
		}
	}
}

// bindRecord picks the columns that the form edits. A new row needs a value in every
// required column, so leaving one out leaves out New and Create too.
func (r *resource) bindRecord(record existingRecord, parent string, names []string, cfg packages) ([]string, error) {
	if err := r.bindKey(record); err != nil {
		return nil, err
	}
	if parent != "" {
		names = append(slices.Clone(names), parent)
	}
	if err := r.checkNames(record, names); err != nil {
		return nil, err
	}
	var missing []string
	for _, column := range record.columns {
		if !slices.Contains(names, column.name) {
			if column.required && (column.name != "lock_version" || !record.versioned) {
				missing = append(missing, column.name)
			}
			continue
		}
		kind, why := r.fieldKind(record, column)
		if why != "" {
			verb := "edit"
			if !r.Forms() {
				verb = "show"
			}
			return nil, fmt.Errorf("can't %s %s: %s", verb, column.name, why)
		}
		if err := r.addColumn(column, kind, cfg); err != nil {
			return nil, err
		}
	}
	if err := r.nestUnder(parent); err != nil {
		return nil, err
	}
	return r.leaveOutNew(missing)
}

// bindKey takes over the columns that every generated page handles itself.
func (r *resource) bindKey(record existingRecord) error {
	id := record.idType()
	if id == "" {
		return fmt.Errorf("%s has no single integer id, which these pages need. Write a controller without --from for it", r.Table)
	}
	r.Narrow, r.Associations = id == "int32", record.associations
	if record.versioned {
		r.LockType = record.column("lock_version").typ
	}
	return nil
}

func (r *resource) checkNames(record existingRecord, names []string) error {
	for i, name := range names {
		column := record.column(name)
		if column == nil {
			var known []string
			for _, column := range record.columns {
				if column.written && !slices.Contains([]string{"id", "created_at", "updated_at", "lock_version"}, column.name) {
					known = append(known, column.name)
				}
			}
			return fmt.Errorf("%s has no %s column. %s", r.Table, name, suggest(name, known))
		}
		if name == "id" || name == "lock_version" && record.versioned || slices.Contains(names[:i], name) {
			return fmt.Errorf("%s is already taken care of, so leave it out", name)
		}
	}
	return nil
}

func (r *resource) nestUnder(column string) error {
	i := slices.IndexFunc(r.Fields, func(f resourceField) bool { return f.Column == column })
	if i >= 0 {
		under := r.Fields[i]
		if under.Parent == "" || under.Nullable {
			return fmt.Errorf("%s isn't a required reference to another table", column)
		}
		r.Under, r.Fields = &under, slices.Delete(slices.Clone(r.Fields), i, i+1)
		// FormReferences expects the parent in the URL first.
		j := slices.IndexFunc(r.References, func(f resourceField) bool { return f.Column == column })
		r.References = slices.Insert(slices.Delete(r.References, j, j+1), 0, under)
	}
	if len(r.Fields) == 0 {
		return fmt.Errorf("%s needs a column, besides its ID, version and parent", r.Table)
	}
	return nil
}

func (r *resource) addColumn(column recordColumn, kind string, cfg packages) error {
	f := resourceField{Column: column.name, Name: column.field, Query: recordgen.QueryField(column.name),
		Label: sentence(column.name), Nullable: column.nullable(), Optional: !column.required, Partial: column.partial}
	references := len(r.References)
	if err := r.addField(f, kind, column.name, cfg); err != nil {
		return err
	}
	added := &r.Fields[len(r.Fields)-1]
	added.Type = column.typ
	if len(r.References) > references {
		r.References[references] = *added
	}
	if column.unique {
		r.Unique = append(r.Unique, *added)
	}
	return nil
}

func (r resource) report(missing []string) {
	if len(missing) > 0 {
		fmt.Printf("\nThe form leaves out %s, which a new row needs, so there are no New and Create actions.\n", strings.Join(missing, ", "))
	}
	if !r.Has("index") && !r.NoHeading {
		fmt.Println("\nThere's no list, but a generated layout links the heading to where it would be. Change that link in the layout, or add the index action.")
	}
	if r.Under == nil {
		fmt.Printf("\nEvery visitor who can open these pages can reach every row of %s. If each row belongs to someone, start the queries in the controller from their rows.\n", r.Table)
	}
}
