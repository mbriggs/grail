package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFormatEditorBuffer(t *testing.T) {
	var out strings.Builder
	err := (cli{}).format([]string{"--stdin-filename", "notice.text.grail"}, strings.NewReader("  {{data}}\n"), &out)
	if err != nil || out.String() != "  {{ data }}\n" {
		t.Fatalf("formatted buffer = %q, %v", out.String(), err)
	}
}

func TestFormatCommand(t *testing.T) {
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
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("file = %q, %v", got, err)
		}
	}
	run := func(args ...string) error { return c.run(t.Context(), append([]string{"fmt"}, args...)) }
	write("{{data}}")
	if err := run("--check", "."); err == nil || !strings.Contains(err.Error(), "page.grail") {
		t.Fatalf("check: %v", err)
	}
	check("{{data}}")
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
