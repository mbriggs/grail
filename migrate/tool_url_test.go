package migrate

import "testing"

// An address without anything in it leaves PGHOST, PGDATABASE and the others to the tools.
func TestToolURLFromVariables(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		"postgres://":                 "postgres:///",
		"postgres://?sslmode=disable": "postgres:///?sslmode=disable",
		"postgres:///shop":            "postgres:///shop",
		"postgres://db.example.org":   "postgres://db.example.org",
	} {
		if got, _, _, err := toolURL(raw); err != nil || got != want {
			t.Errorf("%s became %q, %v, want %q", raw, got, err, want)
		}
	}
}
