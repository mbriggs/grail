package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Check the transitive graph. An adapter can import a driver indirectly
// through a policy package without tripping a direct import rule.
func TestDriverDependencies(t *testing.T) {
	t.Run("query-descriptions", func(t *testing.T) {
		// SQLite statement inspection uses the driver's libc bindings. Only
		// the generator command needs them, even indirectly. Go list excludes
		// test imports, so the database-backed generator tests still run.
		const callers = `{{range .Deps}}{{if eq . "github.com/mbriggs/grail/internal/querydescribe"}}{{$.ImportPath}}{{end}}{{end}}`
		cmd := exec.CommandContext(t.Context(), "go", "list", "-f", callers, "github.com/mbriggs/grail/...")
		cmd.Dir = "../.."
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		for path := range strings.FieldsSeq(string(out)) {
			if path != "github.com/mbriggs/grail/cmd/grail" {
				t.Errorf("%s depends on internal/querydescribe outside the CLI", path)
			}
		}
	})
	for _, tc := range []struct {
		name, excluded string
		args           []string
	}{
		{"sqlite-records", "github.com/jackc/pgx", []string{"./record/sqlite", "./examples/sqlite/inventory"}},
		{"sqlite-apps", "github.com/jackc/pgx", []string{"-tags=grail_sqlite", "./schema/sqlite", "./examples/sqlite", "./examples/campfire", "./examples/campfire/cmd/...", "./mailbox", "./mailer/deliveries"}},
		{"postgres", "modernc.org/sqlite", []string{"./record", "./job", "./examples/store"}},
		{"job", "github.com/mbriggs/grail/record/sqlite", []string{"./job"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"list", "-deps"}, tc.args...)
			//nolint:gosec // All go list arguments are literals from this test.
			cmd := exec.CommandContext(t.Context(), "go", args...)
			cmd.Dir = "../.."
			cmd.Stderr = os.Stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			for path := range strings.FieldsSeq(string(out)) {
				if path == tc.excluded || strings.HasPrefix(path, tc.excluded+"/") {
					t.Fatalf("go %v imports %s", args, path)
				}
			}
		})
	}
}
