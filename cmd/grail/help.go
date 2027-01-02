package main

import (
	"fmt"
	"slices"
	"strings"
)

// generators explains each one. What it takes is in usage.
var generators = []struct{ name, about, example string }{
	{"scaffold", "Writes a table, a form and pages for its rows, and a test.", `scaffold Link title:string url:string:uniq post:references`},
	{"controller", "Writes pages without a table, or for a table you have.", `controller Archive --from posts title body`},
	{"model", "Writes a migration that makes a table, without pages.", `model Tag name:string:uniq`},
	{"migration", "Writes a migration. The name can say what it does.", `migration AddNoteToPosts note:text`},
	{"job", "Writes a background job and its test.", `job domain SendDigest --every "0 8 * * 1 America/Toronto"`},
	{"worker", "Adds cmd/worker, the program that runs background jobs.", `worker`},
	{"authentication", "Adds sign-in and password reset.", `authentication`},
	{"accounts", "Adds sign-up, and pages to change a password or an email address. Needs authentication.", `accounts`},
	{"javascript", "Adds Turbo and Stimulus, without a build step.", `javascript`},
	{"stimulus", "Writes a script for a part of a page. Needs javascript.", `stimulus counter`},
	{"live", "Adds live updates to pages that are open, and the JavaScript they need.", `live`},
	{"lexxy", "Adds an editor for formatted text.", `lexxy`},
	{"browser", "Adds tests in a real browser.", `browser`},
	{"oauth", "Lets other applications in, with a person's permission. Needs authentication.", `oauth`},
	{"mcp", "Lets AI agents in. Needs oauth.", `mcp`},
	{"install", "Copies the migrations of Grail's own packages.", `install job cache`},
	{"copy", "Copies the migrations of another module.", `copy billing ../billing/migrations`},
	{"revert", "Writes a migration that takes back earlier ones.", `revert 20270102093000`},
}

func isHelp(arg string) bool { return arg == "--help" || arg == "-h" }

// generatorHelp answers a request for help. Otherwise done is false, and the named
// generator exists.
func generatorHelp(args []string) (text string, done bool, err error) {
	if len(args) == 0 || isHelp(args[0]) || args[0] == "help" {
		return generatorList(), true, nil
	}
	i := slices.IndexFunc(generators, func(g struct{ name, about, example string }) bool { return g.name == args[0] })
	if i < 0 {
		names := make([]string, len(generators))
		for i, g := range generators {
			names[i] = g.name
		}
		return "", true, fmt.Errorf("unknown generator %q. %s\n\n%s", args[0], suggest(args[0], names), generatorList())
	}
	if !slices.ContainsFunc(args, isHelp) {
		return "", false, nil
	}
	g := generators[i]
	return g.about + "\n\n" + strings.Join(generatorUsage(g.name), "\n") + "\n\nFor example:\n  grail generate " + g.example, true, nil
}

func generatorList() string {
	var b strings.Builder
	for _, g := range generators {
		fmt.Fprintf(&b, "grail generate %-15s %s\n", g.name, g.about)
	}
	return b.String() + "\nAdd --help to one for what it takes and an example."
}

// generatorUsage finds the lines of usage for one generator, and the indented ones below.
func generatorUsage(name string) []string {
	var lines []string
	ours := false
	for line := range strings.Lines(usage) {
		if !strings.HasPrefix(line, "  ") {
			words := strings.Fields(line)
			ours = len(words) > 2 && words[1] == "generate" && words[2] == name
		}
		if ours {
			lines = append(lines, strings.TrimRight(line, "\n"))
		}
	}
	return lines
}
