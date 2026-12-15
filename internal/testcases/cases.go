// Package testcases tracks finite scenarios and live references in Grail tests.
package testcases

import "testing"

// Expect checks distinct cases per invocation. Count registrations before
// t.Run applies its filter so individual traces can still be replayed.
func Expect(t *testing.T, want int) func(string, func(*testing.T)) {
	t.Helper()
	seen := make(map[string]bool, want)
	t.Cleanup(func() {
		if len(seen) != want && !t.Skipped() {
			t.Errorf("registered %d distinct cases, want %d", len(seen), want)
		}
	})
	return func(name string, check func(*testing.T)) {
		t.Helper()
		if seen[name] {
			t.Fatalf("duplicate case %q", name)
		}
		seen[name] = true
		t.Run(name, check)
	}
}
