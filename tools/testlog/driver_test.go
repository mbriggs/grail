package main

import (
	"os/exec"
	"strings"
	"testing"
)

// Check the transitive graph. An adapter can import a driver indirectly
// through a policy package without tripping a direct import rule.
func TestDriverDependencies(t *testing.T) {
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
			cmd := exec.CommandContext(t.Context(), "go", args...)
			cmd.Dir = "../.."
			out, err := cmd.CombinedOutput()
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
