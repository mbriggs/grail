package testcases

import (
	"os"
	"strings"
	"testing"
)

func TestFixtureComparison(t *testing.T) {
	for _, tc := range []struct{ recorded, mismatch string }{
		{"arm64\n", ""},
		{"amd64\n", "byte 1:"},
		{"arm64", "byte 5:"},
		{"arm64\nextra", "byte 6:"},
	} {
		cmd := GoCommand(t.Context(), "env", "GOARCH")
		cmd.Env = append(os.Environ(), "GOARCH=arm64")
		err := checkFixture(cmd, []byte(tc.recorded))
		if (err == nil) != (tc.mismatch == "") || err != nil && !strings.Contains(err.Error(), tc.mismatch) {
			t.Errorf("recorded %q, want %q, got %v", tc.recorded, tc.mismatch, err)
		}
	}
	if err := checkFixture(GoCommand(t.Context(), "env", "-unknown-flag"), nil); err == nil {
		t.Fatal("accepted a failed comparison with empty output")
	}
}
