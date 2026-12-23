package main

import (
	"bytes"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuthenticationPreflight(t *testing.T) {
	t.Parallel()
	app := cli{dir: t.TempDir(), env: map[string]string{"GRAIL_SQLITE_PATH": ""}}
	if err := os.WriteFile(app.path("go.mod"), []byte("module example.org/shop\n"), 0600); err != nil {
		t.Fatal(err)
	}
	root := sourceRoot(t, app.dir)
	if err := writeSkeleton(root, resource{Module: "example.org/shop"}); err != nil {
		t.Fatal(err)
	}
	path := "web/resources.go"
	original, err := root.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	reject := func(args ...string) {
		t.Helper()
		before, err := root.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := app.run(t.Context(), append([]string{"g", "authentication"}, args...)); err == nil {
			t.Fatal("accepted", args)
		}
		if after, err := root.ReadFile(path); err != nil || !bytes.Equal(before, after) {
			t.Fatal("rewrote routes", err)
		}
		if files, err := filepath.Glob(app.path("db/migrate/*.sql")); err != nil || len(files) > 0 {
			t.Fatal(files, err)
		}
	}
	for _, src := range []string{
		"type ApplicationController struct { DB any }",
		"func (*ApplicationController) Filters() {}",
		"func (ApplicationController) requireAuthentication() {}",
	} {
		guardsPath := app.path("web/guards.go")
		if err := os.WriteFile(guardsPath, []byte("package web\n"+src), 0600); err != nil {
			t.Fatal(err)
		}
		reject()
		if err := os.Remove(guardsPath); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(app.path("web/controllers"), 0700); err != nil {
		t.Fatal(err)
	}
	guard := app.path("web/controllers/guards.go")
	if err := os.WriteFile(guard, []byte("package controllers\nfunc requireAuthentication() {}"), 0600); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.Remove(guard); err != nil {
		t.Fatal(err)
	}
	reject("--sqlite")
	reject("unknown")
	legacy := strings.Replace(string(original), "(web.FormProtection, error)", "http.Handler", 1)
	legacy = strings.Replace(legacy, "web.FormProtection{}, nil", "web.Forms(mux)", 1)
	if err := root.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	reject()
	edited := strings.Replace(string(original), "return web.FormProtection{}, nil", "// return web.FormProtection{}, nil\n return customForms()", 1)
	if err := root.WriteFile(path, []byte(edited), 0600); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := root.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(app.path("grail.json"), []byte(`{"records":[{"package":"identity","output":"identity/records.gen.go","tables":["users"]},{"package":"shop","output":"shop/records.gen.go"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	reject()
}

func TestAuthenticationWebAlias(t *testing.T) {
	t.Parallel()
	const src = `package web
import httpweb "github.com/mbriggs/grail/web"
import ctrl "example.org/shop/web/controllers"
func registerResources(db DB) (httpweb.FormProtection,error) {
	// grail:resources
	return httpweb.FormProtection{},nil
}`
	r := resource{Module: "example.org/shop"}
	routes, err := r.insertRoutes([]byte(src), "", "web.NewRoutes(mux).Resource(\"session\", sessions)")
	if err != nil {
		t.Fatal(err)
	}
	swapped := strings.NewReplacer("httpweb", "controllers", "ctrl ", "web ").Replace(src)
	aliased, err := r.insertRoutes([]byte(swapped), "", "web.NewRoutes(mux).Resource(\"session\", controllers.Sessions(application(db)))")
	if err != nil || !bytes.Contains(aliased, []byte("controllers.NewRoutes(mux).Resource(\"session\", web.Sessions(application(db)))")) {
		t.Fatalf("swapped import aliases: %s, %v", aliased, err)
	}
	bound, err := r.bindSession(routes)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"httpweb.NewRoutes(mux)", "httpweb.FormProtection{SessionCookie: ctrl.SessionCookie}, nil"} {
		if !bytes.Contains(bound, []byte(want)) {
			t.Fatalf("missing %s in %s", want, bound)
		}
	}
	for _, other := range []string{
		strings.Replace(src, "httpweb.FormProtection{}", "web.FormProtection{}", 1),
		strings.ReplaceAll(strings.Replace(src, "github.com/mbriggs/grail/web", "example.org/other", 1), "httpweb", "web"),
	} {
		if _, err := r.bindSession([]byte(other)); err == nil {
			t.Fatalf("rewrote unrelated Forms call in %s", other)
		}
	}
}

func TestAuthenticationControllerEdit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := sourceRoot(t, dir)
	name := "application_controller.go"
	original := []byte(`package controllers
import httpweb "github.com/mbriggs/grail/web"
type ApplicationController struct { httpweb.Controller; DB any; UserID int64 }
// Keep the owner's custom formatting.
func (*ApplicationController) Label() string { return "shop" }
`)
	write := func(data []byte) {
		t.Helper()
		if err := root.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(original)
	edit, err := addSessionFilter(root, name, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(edit.after, original) || !bytes.Contains(edit.after, []byte("httpweb.Filters[*ApplicationController]")) {
		t.Fatalf("unexpected edit:\n%s", edit.after)
	}
	for _, conflict := range []bool{false, true} {
		want := original
		if conflict {
			want = append(bytes.Clone(original), []byte("// another edit\n")...)
			write(want)
		}
		migration := filepath.Join(dir, "migration.sql")
		if err := os.WriteFile(migration, nil, 0600); err != nil {
			t.Fatal(err)
		}
		// Publishing routes to a directory fails after the controller update.
		err := writeScaffold(root, "migration.sql", nil, scaffoldUpdate{path: ".", filter: edit})
		if err == nil || conflict != strings.Contains(err.Error(), "changed during generation") {
			t.Fatal(conflict, err)
		}
		if data, err := root.ReadFile(name); err != nil || !bytes.Equal(data, want) {
			t.Fatal("lost application controller", string(data), err)
		}
		if _, err := os.Stat(migration); !os.IsNotExist(err) {
			t.Fatal("left migration behind", err)
		}
	}
	// Authentication can also be the first generator in a new application.
	files := map[string][]byte{name: original}
	if edit, err := addSessionFilter(root, name, files); err != nil || edit != nil || !bytes.Contains(files[name], []byte("Before: requireAuthentication")) {
		t.Fatal(edit, err)
	}
}

func TestAuthenticationPublication(t *testing.T) {
	t.Parallel()
	for _, lite := range []bool{false, true} {
		app := cli{dir: t.TempDir(), env: map[string]string{"GRAIL_SQLITE_PATH": ""}}
		root := sourceRoot(t, app.dir)
		if err := writeGoMod(root, "example.org/shop", "../.."); err != nil {
			t.Fatal(err)
		}
		if err := writeSkeleton(root, resource{Module: "example.org/shop", SQLite: lite}); err != nil {
			t.Fatal(err)
		}
		args := []string{"g", "authentication"}
		if lite {
			app.env["GRAIL_SQLITE_PATH"] = "app.db"
			args = append(args, "--sqlite")
		}
		// Preserve preinstalled jobs in one app and start the other from scratch.
		if lite {
			if err := app.run(t.Context(), []string{"g", "install", "job"}); err != nil {
				t.Fatal(err)
			}
		}
		checkAuthTidyFailure(t, root, app, args)
		if err := app.run(t.Context(), args); err != nil {
			t.Fatal(err)
		}
		installed := jobCopies(t, root)
		if len(installed) == 0 {
			t.Fatal("no job migrations")
		}
		if err := app.run(t.Context(), []string{"g", "install", "job"}); err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(installed, jobCopies(t, root)) {
			t.Fatal("authentication did not install all job migrations")
		}
		if mod, err := root.ReadFile("go.mod"); err != nil || !bytes.Contains(mod, []byte("golang.org/x/term ")) {
			t.Fatal("missing create-user dependency", err)
		}
		routes, err := root.ReadFile("web/resources.go")
		if err != nil || !bytes.Contains(routes, []byte("controllers.Authentication(")) {
			t.Fatal(string(routes), err)
		}
		files, err := filepath.Glob(app.path("db/migrate/*create_authentication.sql"))
		if err != nil || len(files) != 1 {
			t.Fatal(files, err)
		}
	}
}

func jobCopies(t *testing.T, root *os.Root) map[string]string {
	t.Helper()
	paths, err := fs.Glob(root.FS(), "db/migrate/*.job.sql")
	if err != nil {
		t.Fatal(err)
	}
	files := make(map[string]string, len(paths))
	for _, path := range paths {
		data, err := root.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = string(data)
	}
	return files
}

func checkAuthTidyFailure(t *testing.T, root *os.Root, app cli, args []string) {
	t.Helper()
	before := jobCopies(t, root)
	routes, err := root.ReadFile("web/resources.go")
	if err != nil {
		t.Fatal(err)
	}
	app.env["GOFLAGS"] = "-grail-invalid-tidy-option"
	err = app.run(t.Context(), args)
	delete(app.env, "GOFLAGS")
	if err == nil || !strings.Contains(err.Error(), "go mod tidy") {
		t.Fatalf("expected a module error, got %v", err)
	}
	if !maps.Equal(before, jobCopies(t, root)) {
		t.Fatal("failed tidy changed job migrations")
	}
	after, err := root.ReadFile("web/resources.go")
	if err != nil || !bytes.Equal(routes, after) {
		t.Fatal("failed tidy changed routes", err)
	}
}

func TestAppSessionBinding(t *testing.T) {
	t.Parallel()
	const src = `package web
 import w "github.com/mbriggs/grail/web"
 import c "example.org/shop/web/controllers"
 func registerResources(db DB)(w.FormProtection,error){
 return w.FormProtection{MaxUploads: 4},nil
 }`
	r := resource{Module: "example.org/shop"}
	got, err := r.bindSession([]byte(src))
	if err != nil || !bytes.Contains(got, []byte("w.FormProtection{SessionCookie: c.SessionCookie,")) || !bytes.Contains(got, []byte("MaxUploads: 4")) {
		t.Fatal(string(got), err)
	}
	if _, err := r.bindSession(got); err == nil {
		t.Fatal("overwrote existing form policy")
	}
	for _, result := range []string{
		"w.FormProtection{}, err",
		"customPolicy(), nil",
		"w.OtherPolicy{}, nil",
		"w.FormProtection{cookie}, nil",
	} {
		edited := strings.Replace(src, "w.FormProtection{MaxUploads: 4},nil", result, 1)
		if _, err := r.bindSession([]byte(edited)); err == nil {
			t.Errorf("rewrote custom return %s", result)
		}
	}
}
