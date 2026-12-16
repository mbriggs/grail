package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuthenticationPreflight(t *testing.T) {
	t.Parallel()
	app := cli{dir: t.TempDir(), env: map[string]string{"GRAIL_SQLITE_PATH": ""}}
	if err := os.WriteFile(app.path("go.mod"), []byte("module example.org/shop\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := writeSkeleton(app.dir, resource{Module: "example.org/shop"}); err != nil {
		t.Fatal(err)
	}
	path := app.path("web/routes.go")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	reject := func(args ...string) {
		t.Helper()
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := app.run(t.Context(), append([]string{"g", "authentication"}, args...)); err == nil {
			t.Fatal("accepted", args)
		}
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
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
		path := app.path("web/guards.go")
		if err := os.WriteFile(path, []byte("package web\n"+src), 0644); err != nil {
			t.Fatal(err)
		}
		reject()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	reject("--sqlite")
	reject("unknown")
	legacy := strings.Replace(string(original), "(http.Handler, error)", "http.Handler", 1)
	legacy = strings.Replace(legacy, "web.Forms(web.RequestIDs(web.ReportErrors(mux))), nil", "web.Forms(web.RequestIDs(web.ReportErrors(mux)))", 1)
	if err := os.WriteFile(path, []byte(legacy), 0644); err != nil {
		t.Fatal(err)
	}
	reject()
	edited := strings.Replace(string(original), "return web.Forms(", "// return web.Forms(mux)\n return customForms(", 1)
	if err := os.WriteFile(path, []byte(edited), 0644); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.WriteFile(path, original, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(app.path("grail.json"), []byte(`{"records":[{"package":"identity","output":"identity/records.gen.go","tables":["users"]},{"package":"shop","output":"shop/records.gen.go"}]}`), 0644); err != nil {
		t.Fatal(err)
	}
	reject()
}

func TestAuthenticationWebAlias(t *testing.T) {
	const src = `package web
import httpweb "github.com/mbriggs/grail/web"
func Routes(db DB) (Handler,error) {
	// grail:resources
	return httpweb.Forms(httpweb.ReportErrors(mux)),nil
}`
	r := resource{}
	routes, err := r.insertRoutes([]byte(src), "web.NewRoutes(mux).Resource(\"session\", sessions)")
	if err != nil {
		t.Fatal(err)
	}
	bound, err := bindSession(routes)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"httpweb.NewRoutes(mux)", "httpweb.FormProtection{SessionCookie: sessionCookie}.Handler(httpweb.ReportErrors(mux))"} {
		if !bytes.Contains(bound, []byte(want)) {
			t.Fatalf("missing %s in %s", want, bound)
		}
	}
	for _, other := range []string{
		strings.Replace(src, "httpweb.Forms", "web.Forms", 1),
		strings.ReplaceAll(strings.Replace(src, "github.com/mbriggs/grail/web", "example.org/other", 1), "httpweb", "web"),
	} {
		if _, err := bindSession([]byte(other)); err == nil {
			t.Fatalf("rewrote unrelated Forms call in %s", other)
		}
	}
}
