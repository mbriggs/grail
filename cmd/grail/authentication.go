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
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func (c cli) authentication(ctx context.Context, dir string, args []string) error {
	lite := slices.Equal(args, []string{"--sqlite"})
	if len(args) > 0 && !lite {
		return errors.New("usage: grail generate authentication [--sqlite]")
	}
	r, err := c.authenticationResource(lite)
	if err != nil {
		return err
	}
	path := "web/resources.go"
	src, err := readSource(c.path("."), path)
	if err != nil {
		return err
	}
	routes, err := r.insertRoutes(src, "", `sessions, resets, authErr := controllers.Authentication(application(db))
	if authErr != nil { return web.FormProtection{}, authErr }
	web.NewRoutes(mux).Resource("session",sessions)
	if resets != nil {
		mux.HandleFunc("GET "+controllers.NewResetPath, resets.New)
		mux.HandleFunc("POST "+controllers.ResetPath, resets.Create)
		mux.HandleFunc("GET "+controllers.ResetMember+"/edit", resets.Edit)
		mux.HandleFunc("PATCH "+controllers.ResetPath, resets.Update)
	}`)
	if err != nil {
		return err
	}
	if checkSessionControllerErr := c.checkSessionController(); checkSessionControllerErr != nil {
		return checkSessionControllerErr
	}
	routes, err = r.bindSession(routes)
	if err != nil {
		return err
	}
	return c.publishAuthentication(ctx, r, dir, path, routes)
}

func (c cli) publishAuthentication(ctx context.Context, r resource, dir, path string, routes []byte) error {
	dialect := postgresDDL
	if r.SQLite {
		dialect = sqliteDDL
	}
	up := fmt.Sprintf(`CREATE TABLE users (
    id %[1]s,
    email_address text NOT NULL UNIQUE,
    password_digest text NOT NULL
);
CREATE TABLE sessions (
    id %[1]s,
    user_id %[2]s NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_digest text NOT NULL UNIQUE,
    expires_at %[2]s NOT NULL
);
CREATE INDEX sessions_user ON sessions(user_id);
CREATE INDEX sessions_expiry ON sessions(expires_at);`, dialect.id, dialect.reference)
	plans := map[string]string{
		"cmd/create-user/main.go":                                   "create_user",
		filepath.Join(r.Domain, "passwords.go"):                     "passwords",
		filepath.Join(r.Domain, "password_mailer.go"):               "password_mailer",
		filepath.Join(r.Domain, "password_mailer/reset.html.grail"): "reset_mail.html",
		filepath.Join(r.Domain, "password_mailer/reset.text.grail"): "reset_mail.text",
		"cmd/mailers/main.go":                                       "mailers",
		"web/controllers/password_resets_controller.go":             "password_controller",
		"web/views/passwords/new.html.grail":                        "password_new.html",
		"web/views/passwords/edit.html.grail":                       "password_edit.html",
		"web/sessions_test.go":                                      "sessions_test",
		filepath.Join(r.Domain, "authentication.go"):                "authentication",
		"web/controllers/sessions_controller.go":                    "sessions",
		"web/views/session/new.html.grail":                          "sign_in.html",
		"web/views/session/show.html.grail":                         "account.html",
	}
	update := scaffoldUpdate{path: path, routes: routes, tidy: func() error { return c.tidyModule(ctx, c.path(".")) }}
	if err := c.passwordWorker(r, plans, &update); err != nil {
		return err
	}
	err := withJobMigrations(dir, r.SQLite, func() error {
		return c.publishResource(r, plans, nil, dir, "create_authentication", up, "DROP TABLE sessions;\nDROP TABLE users;", update)
	})
	if err != nil {
		return err
	}
	fmt.Println("Sign-in is now required on existing and new controllers embedding ApplicationController. Use controller Filters to exempt public actions. Direct HTTP handlers keep their own policy.")
	if src, err := os.ReadFile(c.path(streamsSource)); err == nil && !bytes.Contains(src, []byte("Check:")) {
		fmt.Println("To use private streams, set Check in " + streamsSource + " and pass controllers.SessionCookie.Token to streams.New in web/routes.go.")
	}
	fmt.Println("Run bin/grail db:prepare, then go run ./cmd/create-user seller@example.org and bin/grail server.")
	fmt.Println("Sign in at /session/new. Set RESET_KEY to enable password resets.")
	return nil
}

// Bind masked tokens to the new session without rewriting unrelated calls,
// comments or string literals in an edited routes file.
func (r resource) bindSession(src []byte) ([]byte, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "web/resources.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	ctrl, err := namedImport(f, r.Module+"/web/controllers")
	if err != nil {
		return nil, err
	}
	if ctrl == "" {
		return nil, errors.New("authentication needs controllers in web/resources.go")
	}
	name, err := namedImport(f, frameworkWeb)
	if err != nil {
		return nil, err
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != "registerResources" || fn.Body == nil || len(fn.Body.List) == 0 {
			continue
		}
		if pos := appFormsPosition(fn, name); pos.IsValid() {
			at := fset.PositionFor(pos, false).Offset
			field := "SessionCookie:" + ctrl + ".SessionCookie,"
			return format.Source(slices.Insert(src, at, []byte(field)...))
		}

	}
	return nil, errors.New("authentication needs registerResources ending in return web.FormProtection{}, nil without a custom SessionCookie in web/resources.go")
}

func isIdentifier(expr ast.Expr, name string) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == name
}

func appFormsPosition(fn *ast.FuncDecl, name string) token.Pos {
	ret, ok := fn.Body.List[len(fn.Body.List)-1].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 2 {
		return token.NoPos
	}
	if !isIdentifier(ret.Results[1], "nil") {
		return token.NoPos
	}
	forms, ok := ast.Unparen(ret.Results[0]).(*ast.CompositeLit)
	if !ok {
		return token.NoPos
	}
	typ, ok := forms.Type.(*ast.SelectorExpr)
	if !ok || typ.Sel.Name != "FormProtection" {
		return token.NoPos
	}
	if !isIdentifier(typ.X, name) {
		return token.NoPos
	}
	for _, elem := range forms.Elts {
		field, ok := elem.(*ast.KeyValueExpr)
		if !ok {
			return token.NoPos
		}
		key, ok := field.Key.(*ast.Ident)
		if !ok || key.Name == "SessionCookie" {
			return token.NoPos
		}
	}
	return forms.Lbrace + 1
}

// The session declaration lives in a new file. Catch conflicts with
// edited controllers before creating any migrations or changing routes.
func (c cli) checkSessionController() error {
	for _, dir := range []string{"web", "web/controllers"} {
		if err := c.checkControllerDir(dir); err != nil {
			return err
		}
	}
	return nil
}

func (c cli) checkControllerDir(dir string) error {
	files, err := os.ReadDir(c.path(dir))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, file := range files {
		name := file.Name()
		if file.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := parser.ParseFile(token.NewFileSet(), c.path(filepath.Join(dir, name)), nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		if err := sessionConflicts(src); err != nil {
			return fmt.Errorf("%s/%s: %w", dir, name, err)
		}
	}
	return nil
}

func sessionConflicts(src *ast.File) error {
	for _, decl := range src.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if err := sessionMethodConflict(src.Name.Name, d); err != nil {
				return err
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				t, ok := spec.(*ast.TypeSpec)
				if !ok || t.Name.Name != "ApplicationController" {
					continue
				}
				fields, ok := t.Type.(*ast.StructType)
				if !ok || !hasSessionFields(fields) {
					return errors.New("authentication needs DB and UserID fields on ApplicationController, initialize the embedded controller with DB in routes")
				}
			}
		}
	}
	return nil
}

func hasSessionFields(controller *ast.StructType) bool {
	var db, user bool
	for _, field := range controller.Fields.List {
		for _, name := range field.Names {
			db = db || name.Name == "DB"
			user = user || name.Name == "UserID"
		}
	}
	return db && user
}

const applicationController = "web/controllers/application_controller.go"

type sourceEdit struct {
	path          string
	before, after []byte
}

// list is for an update that may have no such edit.
func (e *sourceEdit) list() []sourceEdit {
	if e == nil {
		return nil
	}
	return []sourceEdit{*e}
}

// replace takes nil for a file that doesn't exist.
func (e sourceEdit) replace(root *os.Root, expected, next []byte) error {
	data, err := root.ReadFile(e.path)
	missing := os.IsNotExist(err)
	if err != nil && !missing {
		return err
	}
	if missing != (expected == nil) || !bytes.Equal(data, expected) {
		return fmt.Errorf("%s changed during generation", e.path)
	}
	if next == nil {
		return root.Remove(e.path)
	}
	return replaceFile(root, e.path, next, 0644)
}

// Install the inherited policy alongside ApplicationController, including
// when the developer has already edited the scaffold.
func addSessionFilter(root *os.Root, path string, files map[string][]byte) (*sourceEdit, error) {
	src, fresh := files[path]
	if !fresh {
		data, err := root.ReadFile(path)
		if err != nil {
			return nil, err
		}
		src = data
	}
	file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	name, err := namedImport(file, frameworkWeb)
	if err != nil {
		return nil, err
	}
	if name == "" || file.Name.Name != "controllers" {
		return nil, fmt.Errorf("%s needs a Grail web import in package controllers", path)
	}
	if !declaresApplicationController(file) {
		return nil, fmt.Errorf("%s must declare ApplicationController", path)
	}
	method := fmt.Sprintf(`
// Every action loads the session, then requires sign-in. A public action
// skips sign_in and still knows who is signed in.
func (*ApplicationController) Filters() %[1]s.Filters[*ApplicationController] {
	return %[1]s.Filters[*ApplicationController]{
		{Name: "session", Before: loadSession},
		{Name: "sign_in", Before: requireSignIn},
	}
}
`, name)
	updated := append(bytes.Clone(src), method...)
	if fresh {
		files[path] = updated
		return nil, nil //nolint:nilnil // Fresh files need no edit to an existing file.
	}
	return &sourceEdit{path, src, updated}, nil
}

func declaresApplicationController(file *ast.File) bool {
	for _, node := range file.Decls {
		decl, ok := node.(*ast.GenDecl)
		if !ok || decl.Tok != token.TYPE {
			continue
		}
		for _, spec := range decl.Specs {
			if spec.(*ast.TypeSpec).Name.Name == "ApplicationController" {
				return true
			}
		}
	}
	return false
}

func (c cli) authenticationResource(lite bool) (resource, error) {
	cfg, err := c.readPackages()
	if err != nil {
		return resource{}, err
	}
	i, err := cfg.owner("users")
	if err != nil {
		return resource{}, err
	}
	j, err := cfg.owner("sessions")
	if err != nil {
		return resource{}, err
	}
	if i != j {
		return resource{}, errors.New("authentication needs users and sessions in the same records package")
	}
	target := cfg.Records[i]
	module, err := c.applicationModule()
	if err != nil {
		return resource{}, err
	}
	return resource{SQLite: lite, Module: module, Package: target.Package, Domain: filepath.ToSlash(filepath.Dir(target.Output)), Controller: "Sessions", Table: "session"}, nil
}

func sessionMethodConflict(pkg string, d *ast.FuncDecl) error {
	if d.Recv == nil && pkg == "controllers" && slices.Contains([]string{"Authentication", "loadSession", "requireSignIn"}, d.Name.Name) {
		return fmt.Errorf("authentication already defines %s", d.Name.Name)
	}
	if d.Recv == nil || !slices.Contains([]string{"Filters", "loadSession", "requireSignIn"}, d.Name.Name) {
		return nil
	}
	receiver := ast.Unparen(d.Recv.List[0].Type)
	if ptr, ok := receiver.(*ast.StarExpr); ok {
		receiver = ast.Unparen(ptr.X)
	}
	if id, ok := receiver.(*ast.Ident); ok && id.Name == "ApplicationController" {
		return fmt.Errorf("ApplicationController already declares %s, merge the session check with your existing filters", d.Name.Name)
	}
	return nil
}
