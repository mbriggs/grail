package browsertest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
)

func page(t *testing.T) string {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		testcases.WriteString(t, w, "<!doctype html><title>Shop</title><h1>Catalog</h1>")
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestBrowserScript(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	Run(t, "testdata/page.mjs", page(t), "Catalog")
}

// A failed check has to reach the Go test along with what the page showed.
func TestBrowserScriptFailure(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	out, err := run(t.Context(), t.TempDir(), "testdata/page.mjs", []string{page(t), "Orders"})
	if err == nil || !strings.Contains(string(out), "Catalog") || !strings.Contains(string(out), "Orders") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestBrowserMissingPlaywright(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	t.Setenv("GRAIL_PLAYWRIGHT", t.TempDir())
	out, err := run(t.Context(), t.TempDir(), "testdata/page.mjs", nil)
	if err == nil || !strings.Contains(string(out), "Cannot find module") {
		t.Fatalf("%v\n%s", err, out)
	}
}

// The script's own errors must reach Go, with or without Playwright.
func TestRun(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("needs Node")
	}
	dir := filepath.Join(t.TempDir(), "with space")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	playwright := filepath.Join(dir, "playwright")
	if err := os.WriteFile(playwright+".js", []byte("module.exports = {}"), 0600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "script.mjs")
	const source = `const {engine} = await import(process.env.GRAIL_BROWSER_MODULE)
console.log(engine, process.argv[2])
process.exit(process.argv[2] === "good" ? 0 : 3)`
	if err := os.WriteFile(script, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(cwd, playwright)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GRAIL_BROWSER_ENGINE", "firefox")
	for _, path := range []string{playwright, relative} {
		t.Setenv("GRAIL_PLAYWRIGHT", path)
		if out, err := run(t.Context(), dir, script, []string{"good"}); err != nil || string(out) != "firefox good\n" {
			t.Fatalf("%s: %v\n%s", path, err, out)
		}
	}
	if out, err := run(t.Context(), dir, script, []string{"bad"}); err == nil || string(out) != "firefox bad\n" {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Record what Run reports without marking this test as a browser test.
type outcome struct {
	testing.TB
	attrs, message string
}

func (o *outcome) Attr(key, value string) { o.attrs += key + "=" + value }
func (o *outcome) Skip(args ...any)       { o.message = fmt.Sprint(args...); runtime.Goexit() }
func (o *outcome) Fatalf(format string, args ...any) {
	o.message = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func TestOutcome(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("needs Node")
	}
	installed := filepath.Join(t.TempDir(), "playwright.js")
	if err := os.WriteFile(installed, []byte("module.exports = {}"), 0600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "script.mjs")
	if err := os.WriteFile(script, []byte("await import(process.env.GRAIL_BROWSER_MODULE)"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ playwright, attrs, message string }{
		{"", "grail.missing=GRAIL_PLAYWRIGHT", "set GRAIL_PLAYWRIGHT"},
		{installed, "grail.reference=GRAIL_PLAYWRIGHT", ""},
		{installed + ".missing", "grail.reference=GRAIL_PLAYWRIGHT", "Cannot find module"},
	} {
		t.Setenv("GRAIL_PLAYWRIGHT", test.playwright)
		got := &outcome{TB: t}
		done := make(chan struct{})
		go func() {
			defer close(done)
			Run(got, script)
		}()
		<-done
		if got.attrs != test.attrs || !strings.Contains(got.message, test.message) || (got.message == "") != (test.message == "") {
			t.Fatalf("%q: %s, %s", test.playwright, got.attrs, got.message)
		}
	}
}
