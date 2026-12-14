package testcases

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestCaseBounds(t *testing.T) {
	if mode := os.Getenv("GRAIL_CASE_FIXTURE"); mode != "" {
		run := Expect(t, 2)
		run("one", func(*testing.T) {})
		if mode != "omit" {
			run(mode, func(*testing.T) {})
		}
		return
	}
	for mode, want := range map[string]string{"omit": "registered 1 distinct cases", "one": "duplicate case", "two": ""} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCaseBounds$/one")
		cmd.Env = append(os.Environ(), "GRAIL_CASE_FIXTURE="+mode)
		out, err := cmd.CombinedOutput()
		if (err == nil) != (want == "") || !strings.Contains(string(out), want) {
			t.Errorf("%s: %v %s", mode, err, out)
		}
	}
}
