package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFormatEditorBuffer(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	err := (cli{}).format([]string{"--stdin-filename", "notice.text.grail"}, strings.NewReader("  {{data}}\n"), &out)
	if err != nil || out.String() != "  {{ data }}\n" {
		t.Fatalf("formatted buffer = %q, %v", out.String(), err)
	}
}

// Without a path or a pipe, the command would wait for someone to type a template.
func TestFormatWithoutInput(t *testing.T) {
	t.Parallel()
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := null.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := (cli{}).format(nil, null, &strings.Builder{}); err == nil || !strings.Contains(err.Error(), "usage: grail fmt") {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"-"}, {"--stdin-filename", "empty.html.grail"}} {
		if err := (cli{}).format(args, null, &strings.Builder{}); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
	var out strings.Builder
	if err := (cli{}).format([]string{"-"}, strings.NewReader("{{data}}"), &out); err != nil || out.String() != "{{ data }}" {
		t.Fatal(out.String(), err)
	}
}

func TestFormatCommand(t *testing.T) {
	t.Parallel()
	c := cli{dir: t.TempDir()}
	path := filepath.Join(c.dir, "page.grail")
	write := func(src string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string) {
		t.Helper()
		got, err := readSource(c.dir, "page.grail")
		if err != nil || string(got) != want {
			t.Fatalf("file = %q, %v", got, err)
		}
	}
	run := func(args ...string) error { return c.run(t.Context(), append([]string{"fmt"}, args...)) }
	write("{{data}}")
	if err := run("--check", "."); err == nil || !strings.Contains(err.Error(), "page.grail") {
		t.Fatalf("check: %v", err)
	}
	if err := run("--check"); err == nil || !strings.Contains(err.Error(), "page.grail") {
		t.Fatalf("check without a path: %v", err)
	}
	check("{{data}}")
	for want, args := range map[string][]string{
		"choose either":         {"-w", "--check"},
		"requires a file":       {"-w"},
		"cannot be combined":    {"--stdin-filename", "a.grail", "."},
		"flag provided but not": {"--nope"},
	} {
		if err := run(args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v", args, err)
		}
	}
	if err := run("-w", "."); err != nil {
		t.Fatal(err)
	}
	check("{{ data }}")
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("permissions: %v %v", info, err)
	}
	if err := run("--check", "."); err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{"{{data", "{% if data.OK %}", "{% else %}", "{{data.}}"} {
		write(src)
		if err := run("-w", "page.grail"); err == nil || !strings.Contains(err.Error(), "page.grail:1:") {
			t.Fatalf("%q: %v", src, err)
		}
		check(src)
	}
}

func TestRootedSourceUpdates(t *testing.T) {
	t.Parallel()
	dir, elsewhere := t.TempDir(), t.TempDir()
	tree := sourceRoot(t, dir)
	other := sourceRoot(t, elsewhere)
	for _, root := range []*os.Root{tree, other} {
		if err := root.Mkdir("pages", 0700); err != nil {
			t.Fatal(err)
		}
		if err := root.WriteFile("pages/view.grail", []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Replace a directory after the formatter has read the old tree.
	called := false
	err := walkSources(dir, func(root *os.Root, name string, data []byte, mode os.FileMode) error {
		if string(data) != "original" || called {
			t.Fatal(name, string(data), called)
		}
		called = true
		if err := tree.Rename("pages", "saved"); err != nil {
			t.Fatal(err)
		}
		if err := tree.Symlink(filepath.Join(elsewhere, "pages"), "pages"); err != nil {
			t.Fatal(err)
		}
		return replaceFile(root, name, []byte("formatted"), mode.Perm())
	}, []string{".grail"})
	if !called || err == nil {
		t.Fatalf("replaced a file through a changed directory, called=%v err=%v", called, err)
	}
	if err := tree.WriteFile("migration.sql", nil, 0600); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{"a.go": nil, "pages/b.go": nil}
	if err := writeScaffold(tree, "migration.sql", files, scaffoldUpdate{path: "routes.go"}); err == nil {
		t.Fatal("generated code outside the application")
	}
	for _, name := range []string{"migration.sql", "a.go", "routes.go"} {
		if _, err := tree.Lstat(name); !os.IsNotExist(err) {
			t.Errorf("partial output %s: %v", name, err)
		}
	}
	for root, name := range map[*os.Root]string{tree: "saved", other: "pages"} {
		if got, err := root.ReadFile(name + "/view.grail"); err != nil || string(got) != "original" {
			t.Errorf("changed %s: %q, %v", name, got, err)
		}
		if _, err := root.Lstat(name + "/b.go"); !os.IsNotExist(err) {
			t.Errorf("unexpected %s/b.go: %v", name, err)
		}
	}
}
