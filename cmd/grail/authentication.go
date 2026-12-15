package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
)

func (c cli) authentication(dir string, args []string) error {
	lite := slices.Equal(args, []string{"--sqlite"})
	if len(args) > 0 && !lite {
		return errors.New("usage: grail generate authentication [--sqlite]")
	}
	cfg, err := c.readPackages()
	if err != nil {
		return err
	}
	i, err := cfg.owner("users")
	if err != nil {
		return err
	}
	j, err := cfg.owner("sessions")
	if err != nil {
		return err
	}
	if i != j {
		return errors.New("authentication needs users and sessions in the same records package")
	}
	target := cfg.Records[i]
	module, err := c.applicationModule()
	if err != nil {
		return err
	}
	r := resource{SQLite: lite, Module: module, Package: target.Package, Domain: filepath.ToSlash(filepath.Dir(target.Output)), Controller: "Sessions", Table: "session"}
	path := c.path("web/routes.go")
	src, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	routes, err := r.insertRoutes(src, `sessions, resets := authenticationActions(db)
	web.NewRoutes(mux).Resource("session",sessions)
	if resets != nil {
		mux.HandleFunc("GET /passwords/new", resets.New)
		mux.HandleFunc("POST /passwords", resets.Create)
		mux.HandleFunc("GET /passwords/{token}/edit", resets.Edit)
		mux.HandleFunc("PATCH /passwords/{token}", resets.Update)
	}`)
	if err != nil {
		return err
	}
	routes, err = bindSession(routes)
	if err != nil {
		return err
	}
	dialect := postgresDDL
	if lite {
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
CREATE INDEX sessions_user ON sessions(user_id);`, dialect.id, dialect.reference)
	plans := map[string]string{
		filepath.Join(r.Domain, "passwords.go"):                     "passwords",
		filepath.Join(r.Domain, "password_mailer.go"):               "password_mailer",
		filepath.Join(r.Domain, "password_mailer/reset.html.grail"): "reset_mail.html",
		filepath.Join(r.Domain, "password_mailer/reset.text.grail"): "reset_mail.text",
		"cmd/passwords/main.go":                                     "password_worker",
		"web/passwords.go":                                          "password_controller",
		"web/templates/passwords/new.html.grail":                    "password_new.html",
		"web/templates/passwords/edit.html.grail":                   "password_edit.html",
		"web/sessions_test.go":                                      "sessions_test",
		filepath.Join(r.Domain, "authentication.go"):                "authentication",
		"web/sessions.go":                                           "sessions",
		"web/templates/session/new.html.grail":                      "sign_in.html",
		"web/templates/session/show.html.grail":                     "account.html",
	}
	if err := c.publishResource(r, plans, dir, "create_authentication", up, "DROP TABLE sessions;\nDROP TABLE users;", path, routes); err != nil {
		return err
	}
	fmt.Println("Run bin/grail g install job, bin/grail db:prepare and go mod tidy. Set RESET_KEY to enable password resets. Only /session requires sign-in. Existing routes keep their access rules.")
	return nil
}

// Bind masked tokens to the new session without rewriting unrelated calls,
// comments or string literals in an edited routes file.
func bindSession(src []byte) ([]byte, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "web/routes.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != "Routes" || fn.Body == nil || len(fn.Body.List) == 0 {
			continue
		}
		ret, ok := fn.Body.List[len(fn.Body.List)-1].(*ast.ReturnStmt)
		if !ok || len(ret.Results) != 1 {
			break
		}
		call, ok := ret.Results[0].(*ast.CallExpr)
		if !ok {
			break
		}
		start, end := fset.PositionFor(call.Fun.Pos(), false).Offset, fset.PositionFor(call.Fun.End(), false).Offset
		if string(src[start:end]) != "web.Forms" {
			break
		}
		return format.Source(slices.Replace(src, start, end, []byte("web.FormProtection{SessionCookie:sessionCookie}.Handler")...))
	}
	return nil, errors.New("authentication needs Routes to return web.Forms(...) in web/routes.go")
}
