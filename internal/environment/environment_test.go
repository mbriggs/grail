package environment

import "testing"

// A misspelled production must stop the app rather than run it unprotected.
func TestNames(t *testing.T) {
	for _, tc := range []struct {
		name             string
		known, protected bool
	}{
		{"", true, false},
		{"development", true, false},
		{"test", true, false},
		{"staging", true, true},
		{"production", true, true},
		{"prod", false, false},
		{"Production", false, false},
		{" production", false, false},
	} {
		if err := Check(tc.name); (err == nil) != tc.known {
			t.Errorf("Check(%q) = %v", tc.name, err)
		}
		if got := Protected(tc.name); got != tc.protected {
			t.Errorf("Protected(%q) = %v", tc.name, got)
		}
	}
}
