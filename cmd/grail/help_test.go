package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestGeneratorHelp(t *testing.T) {
	t.Parallel()
	var named, used []string
	for _, g := range generators {
		named = append(named, g.name)
		for _, args := range [][]string{{"--help"}, {"--sqlite", "--help"}, {"x", "-h"}} {
			var out bytes.Buffer
			// A folder without an application. Help needs none, and writes nothing.
			c := cli{dir: t.TempDir(), out: &out, env: map[string]string{"GRAIL_SQLITE_PATH": "none.db"}}
			err := c.command(t.Context(), slices.Concat([]string{"g", g.name}, args))
			if got := out.String(); err != nil || !strings.HasPrefix(got, g.about) || !strings.Contains(got, "\ngrail generate "+g.name) || !strings.Contains(got, "  grail generate "+g.example) || strings.Contains(got, "db:migrate") {
				t.Errorf("%s %q: %v\n%s", g.name, args, err, got)
			}
		}
		if !strings.HasPrefix(g.example+" ", g.name+" ") {
			t.Error("the example is for another generator", g.example)
		}
	}
	for line := range strings.Lines(usage) {
		if words := strings.Fields(line); len(words) > 2 && words[0] == "grail" && words[1] == "generate" {
			used = append(used, words[2])
		}
	}
	app := cli{dir: t.TempDir(), out: io.Discard}
	if err := os.WriteFile(filepath.Join(app.dir, "go.mod"), []byte("module example.com/shop\n"), 0600); err != nil {
		t.Fatal(err)
	}
	job := strings.Split(generators[slices.Index(named, "job")].example, `"`)
	if _, err := app.parseJob(append(strings.Fields(job[0])[1:], job[1])); err != nil {
		t.Error("the example for a job", err)
	}
	slices.Sort(named)
	slices.Sort(used)
	if used = slices.Compact(used); !slices.Equal(named, used) {
		t.Errorf("help names %q, usage names %q", named, used)
	}
	if lines := generatorUsage("scaffold"); len(lines) != 2 || !strings.Contains(lines[1], "types:") || len(generatorUsage("controller")) != 4 {
		t.Error(lines)
	}
	for _, args := range [][]string{nil, {"help"}, {"--help"}} {
		var out bytes.Buffer
		if err := (cli{out: &out}).command(t.Context(), append([]string{"generate"}, args...)); err != nil || strings.Count(out.String(), "\n") != len(generators)+2 {
			t.Errorf("%q: %v\n%s", args, err, out.String())
		}
	}
	for _, args := range [][]string{{"scafold"}, {"scafold", "Post", "--help"}} {
		err := (cli{}).command(t.Context(), append([]string{"generate"}, args...))
		if err == nil || !strings.Contains(err.Error(), `unknown generator "scafold"`) || !strings.Contains(err.Error(), "grail generate scaffold ") {
			t.Error(args, err)
		}
	}
}
