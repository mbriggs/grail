package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Naming one stylesheet still looks for its classes in the whole application.
func TestLintStyles(t *testing.T) {
	t.Parallel()
	app := cli{dir: t.TempDir()}
	for name, src := range map[string]string{
		"grail.json":                     "{}",
		"web/views/home.html.grail":      `<p class="lead">Hello</p>`,
		"web/assets/app.css":             ".lead {}\n.lede { color: var(--brand) var(--ink) }\n.old {}\n.node--selected {}\n.attachment__name {}\n.comment {}",
		"web/assets/vendor/theme.css":    ":root { --brand: red }\n.unused {}",
		"web/assets/lexxy-content.css":   ".code-token__attr {}",
		"web/assets/vendor/lexxy.min.js": "", // An application can have the editor without our styles.
		"web/page_test.go":               "package web\nvar x = \"old\"",
		"node_modules/x/x.js":            "x = 'old'",
		"other/go.mod":                   "module example.org/other",
		"other/web/views/a.html.grail":   `<p class="old">`,
		"other/web/assets/other.css":     ".lead {}",
	} {
		path := filepath.Join(app.dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want []string, paths ...string) {
		t.Helper()
		err := app.lint(paths, nil)
		if err == nil {
			t.Fatal("found nothing")
		}
		lines := strings.Split(err.Error(), "\n")
		if len(lines) != len(want) {
			t.Fatal(err)
		}
		for i, line := range lines {
			if !strings.Contains(line, want[i]) {
				t.Errorf("%s, want %s", line, want[i])
			}
		}
	}
	lede, ink, old := `app.css:2:1: [unused-class]`, "app.css:2:33: [unset-variable] nothing sets --ink", "app.css:3:1: [unused-class]"
	comment := "app.css:6:1: [unused-class]" // Lexxy's color for code has the same name.
	check([]string{lede, ink, old, comment}, "web/assets/app.css")
	check([]string{`other.css:1:1: [unused-class]`}, "other/web/assets")
	check([]string{`other.css:1:1`, lede, ink, old, comment}, "other", "web/assets")
}
