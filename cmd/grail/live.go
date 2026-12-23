package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	streamsSource = "web/streams/streams.go"
	csrfTag       = `{{ CSRFMetaTags() }}`
	liveImport    = `import "live"`
)

func livePages(module string, signedIn bool) []wiredPage {
	session := "nil"
	if signedIn {
		session = "controllers.SessionCookie.Token"
	}
	call := "streams.New(db, " + session + ")"
	return []wiredPage{
		{addStreamsField(module), applicationController, "import " + module + "/web/streams and add the field Streams *streams.Streams to ApplicationController"},
		{addStreams(module, session), "web/routes.go", "before registering resources, add\n" +
			"  app.Streams, err = " + call + "\n  if err != nil { return nil, err }\n" +
			"and mount app.Streams on GET /cable beside the assets"},
		{addCSRFTag, "web/views/layouts/application.html.grail", "add " + csrfTag + " to the head so buttons in live rows work"},
	}
}

// live installs everything a page needs to receive changes. Declaring a stream
// and broadcasting to it stay in the application's own code.
func (c cli) live(ctx context.Context, dir string, args []string) (result error) {
	lite := slices.Equal(args, []string{"--sqlite"})
	if len(args) > 0 && !lite {
		return errors.New("usage: grail generate live [--sqlite]")
	}
	if err := c.checkBootDatabase(lite); err != nil {
		return err
	}
	r, err := c.authenticationResource(lite)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(c.path("."))
	if err != nil {
		return err
	}
	defer closeResource(root, &result)
	if javascriptErr := c.javascript(nil); javascriptErr != nil {
		return javascriptErr
	}
	files, update, notes, err := livePlan(root, &r)
	if err != nil {
		return err
	}
	packages := []string{"cable"}
	if lite {
		packages = []string{"--sqlite", "cable"}
	}
	// Copying the same migration again does nothing, so a failed run can repeat.
	if err = installMigrations(dir, packages); err != nil {
		return err
	}
	update.tidy = func() error { return c.tidyModule(ctx, c.path(".")) }
	if err = writeScaffold(root, "", files, update); err != nil {
		return err
	}
	for _, edit := range update.edits {
		fmt.Println("updated " + edit.path)
	}
	for _, step := range notes {
		fmt.Println(step)
	}
	fmt.Println("Run bin/grail db:prepare, then declare your first stream in " + streamsSource + ".")
	return nil
}

// livePlan reads everything before the first edit.
func livePlan(root *os.Root, r *resource) (map[string][]byte, scaffoldUpdate, []string, error) {
	sessions, err := readOptional(root, "web/controllers/sessions_controller.go")
	if err != nil {
		return nil, scaffoldUpdate{}, nil, err
	}
	r.SignedIn = bytes.Contains(sessions, []byte("const SessionCookie web.SessionCookie"))
	files, usable, err := streamsFile(root, *r)
	if err != nil {
		return nil, scaffoldUpdate{}, nil, err
	}
	pages := livePages(r.Module, r.SignedIn)
	if !usable {
		// Code that uses this package as generated would not compile.
		notes := []string{streamsSource + " has no Streams type with a New function. Declare your streams in another package and use it below"}
		for _, page := range pages {
			notes = append(notes, "in "+page.path+", "+page.manual)
		}
		return nil, scaffoldUpdate{}, notes, nil
	}
	update, notes, err := wirePages(root, pages)
	if err != nil {
		return nil, update, nil, err
	}
	script, err := liveScriptNotes(root)
	return files, update, append(notes, script...), err
}

func readOptional(root *os.Root, path string) ([]byte, error) {
	src, err := root.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	return src, err
}

var (
	livePin   = regexp.MustCompile(`"live":\s*"live\.js"`)
	jsComment = regexp.MustCompile(`(?m)/\*(?s:.*?)\*/|(^|\s)//.*$`)
)

// A customized application.js or import map loads live.js only when edited. An
// import without its pin would stop every script on the page.
func liveScriptNotes(root *os.Root) ([]string, error) {
	var notes []string
	pins, err := readOptional(root, importmapSource)
	if err != nil {
		return nil, err
	}
	if !livePin.Match(jsComment.ReplaceAll(pins, nil)) {
		notes = append(notes, `first add "live": "live.js" to the web.Pins in `+importmapSource)
	}
	script, err := readOptional(root, applicationJS)
	if err != nil {
		return nil, err
	}
	if !bytes.Contains(jsComment.ReplaceAll(script, nil), []byte(liveImport)) {
		notes = append(notes, "to catch up on missed changes, add this line to "+applicationJS+"\n  "+liveImport)
	}
	return notes, nil
}

// streamsFile reports whether the package will have what the routes call.
func streamsFile(root *os.Root, r resource) (map[string][]byte, bool, error) {
	existing, err := fs.Glob(root.FS(), "web/streams/*.go")
	if err != nil {
		return nil, false, err
	}
	if len(existing) == 0 {
		src, err := r.render("streams")
		return map[string][]byte{streamsSource: src}, true, err
	}
	var hasType, hasNew bool
	for _, name := range existing {
		src, err := root.ReadFile(name)
		if err != nil {
			return nil, false, err
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
		if err != nil {
			return nil, false, err
		}
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		for _, decl := range file.Decls {
			hasType = hasType || declaresStreams(decl)
			hasNew = hasNew || isStreamsNew(decl)
		}
	}
	return nil, hasType && hasNew, nil
}

// declaresStreams reports a Streams struct that embeds what the route serves.
func declaresStreams(decl ast.Decl) bool {
	group, ok := decl.(*ast.GenDecl)
	if !ok {
		return false
	}
	for _, spec := range group.Specs {
		if named, ok := spec.(*ast.TypeSpec); ok && named.Name.Name == "Streams" {
			fields, ok := named.Type.(*ast.StructType)
			return ok && slices.ContainsFunc(fields.Fields.List, func(f *ast.Field) bool {
				return len(f.Names) == 0 && strings.HasPrefix(types.ExprString(f.Type), "*turbo.Streams[")
			})
		}
	}
	return false
}

// isStreamsNew reports the generated signature. Anything else gets manual steps.
func isStreamsNew(decl ast.Decl) bool {
	fn, ok := decl.(*ast.FuncDecl)
	if !ok || fn.Recv != nil || fn.Name.Name != "New" || fn.Type.Results == nil {
		return false
	}
	var signature []string
	for _, field := range slices.Concat(fn.Type.Params.List, fn.Type.Results.List) {
		signature = append(signature, types.ExprString(field.Type))
	}
	return slices.Equal(signature, []string{"record.DB", "func(*http.Request) string", "*Streams", "error"})
}

func addStreamsField(module string) func([]byte) ([]byte, error) {
	return func(src []byte) ([]byte, error) {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, applicationController, src, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		controller := applicationStruct(file)
		if controller == nil {
			return nil, nil
		}
		name, err := namedImport(file, module+"/web/streams")
		if err != nil {
			return nil, err
		}
		if field := fieldType(controller, "Streams"); field != nil {
			if name != "" && isStreams(field, name) {
				return src, nil
			}
			return nil, nil
		}
		at := fset.PositionFor(controller.Fields.Closing, false).Offset
		imports := ""
		if name == "" {
			if name = "streams"; availableName(file, name) != name {
				return nil, nil
			}
			imports = "\t" + strconv.Quote(module+"/web/streams")
		}
		// Edit from the end so earlier offsets stay valid.
		added := "Streams *" + name + ".Streams\n"
		if src[at-1] != '\n' {
			added = "\n" + added
		}
		src = slices.Concat(src[:at], []byte(added), src[at:])
		if imports != "" {
			src = insertRouteImports(fset, file, src, imports)
		}
		return format.Source(src)
	}
}

func isStreams(x ast.Expr, pkg string) bool {
	pointer, ok := x.(*ast.StarExpr)
	if !ok {
		return false
	}
	named, ok := pointer.X.(*ast.SelectorExpr)
	return ok && named.Sel.Name == "Streams" && isIdentifier(named.X, pkg)
}

func fieldType(s *ast.StructType, want string) ast.Expr {
	for _, field := range s.Fields.List {
		for _, name := range field.Names {
			if name.Name == want {
				return field.Type
			}
		}
	}
	return nil
}

func applicationStruct(file *ast.File) *ast.StructType {
	for _, decl := range file.Decls {
		group, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range group.Specs {
			if named, ok := spec.(*ast.TypeSpec); ok && named.Name.Name == "ApplicationController" {
				controller, _ := named.Type.(*ast.StructType)
				return controller
			}
		}
	}
	return nil
}

// callsFunction ignores comments and strings that mention the call.
func callsFunction(file *ast.File, pkg, name string) bool {
	for node := range ast.Preorder(file) {
		if call, ok := node.(*ast.CallExpr); ok {
			if fun, ok := call.Fun.(*ast.SelectorExpr); ok && fun.Sel.Name == name && isIdentifier(fun.X, pkg) {
				return true
			}
		}
	}
	return false
}

func addStreams(module, session string) func([]byte) ([]byte, error) {
	return func(src []byte) ([]byte, error) {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "web/routes.go", src, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		name, err := namedImport(file, module+"/web/streams")
		if err != nil {
			return nil, err
		}
		mounted := mountsCable(file)
		if name != "" && callsFunction(file, name, "New") && mounted {
			return src, nil
		}
		if name != "" || mounted || availableName(file, "streams") != "streams" || !generatedRoutes(string(src)) {
			return nil, nil
		}
		imports, ok := streamsImports(file, module, session != "nil")
		if !ok {
			return nil, nil
		}
		src = insertRouteImports(fset, file, bytes.Clone(src), imports)
		added := routesAssets + "\tapp.Streams, err = streams.New(db, " + session + ")\n\tif err != nil {\n\t\treturn nil, err\n\t}\n\tpublic.Handle(\"GET /cable\", app.Streams)\n"
		return format.Source(bytes.Replace(src, []byte(routesAssets), []byte(added), 1))
	}
}

// mountsCable ignores a comment that mentions the route.
func mountsCable(file *ast.File) bool {
	for node := range ast.Preorder(file) {
		if text, ok := node.(*ast.BasicLit); ok && text.Kind == token.STRING && strings.HasSuffix(strings.Trim(text.Value, "`\""), "/cable") {
			return true
		}
	}
	return false
}

func streamsImports(file *ast.File, module string, signedIn bool) (string, bool) {
	imports := "\t" + strconv.Quote(module+"/web/streams")
	if !signedIn {
		return imports, true
	}
	name, err := namedImport(file, module+"/web/controllers")
	if err == nil && name == "" {
		return imports + "\n\t" + strconv.Quote(module+"/web/controllers"), true
	}
	return imports, err == nil && name == "controllers"
}

const routesAssets = "\tpublic.Handle(" + nestedAssets + ", assets)\n"

// generatedRoutes checks the order too. Controllers copy app when they register,
// so the streams must be ready first.
func generatedRoutes(src string) bool {
	order := []string{"func Routes(db record.DB)", "\tapp := application(db)\n", "\tassets, err := web.LoadAssets(", routesAssets, "registerResources("}
	last := -1
	for _, line := range order {
		at := strings.Index(src, line)
		if at <= last || strings.Count(src, line) != 1 {
			return false
		}
		last = at
	}
	return true
}

func addCSRFTag(src []byte) ([]byte, error) {
	page := htmlComment.ReplaceAll(src, nil)
	if bytes.Contains(page, []byte("CSRFMetaTags(")) {
		return src, nil
	}
	place := []byte(importmapTag)
	if bytes.Count(src, place) != 1 || !bytes.Contains(page, place) {
		return nil, nil
	}
	// Keep the indentation of the line it joins.
	at := bytes.Index(src, place)
	indent := src[bytes.LastIndexByte(src[:at], '\n')+1 : at]
	if len(bytes.TrimSpace(indent)) != 0 {
		return nil, nil
	}
	return bytes.Replace(src, place, []byte(csrfTag+"\n"+string(indent)+importmapTag), 1), nil
}
