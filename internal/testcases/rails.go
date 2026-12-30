package testcases

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// RailsFixture keeps deterministic comparisons live without a Rails
// checkout. External runs require the same bytes from the real framework.
// The test's name puts it in those runs. Keep time-dependent or randomized protocols in separate live tests.
func RailsFixture(t *testing.T, libs []string, input io.Reader, args ...string) []byte {
	t.Helper()
	if !strings.HasPrefix(t.Name(), "TestRails") && !strings.HasPrefix(t.Name(), "TestSolid") {
		t.Fatal("a comparison with Rails needs a name that starts with TestRails or TestSolid")
	}
	path := t.Name() + ".out"
	recorded, err := fs.ReadFile(os.DirFS("testdata/rails"), path)
	if err != nil || len(recorded) == 0 {
		t.Fatalf("missing Rails fixture %s: %v", path, err)
	}
	if os.Getenv("GRAIL_RAILS_ROOT") == "" {
		return recorded
	}
	root := Reference(t, "GRAIL_RAILS_ROOT")
	var flags []string
	for _, lib := range libs {
		flags = append(flags, "-I"+filepath.Join(root, lib, "lib"))
	}
	cmd := Ruby(t.Context(), append(flags, args...)...)
	cmd.Stdin, cmd.Stderr = input, os.Stderr
	if err := checkFixture(cmd, recorded); err != nil {
		t.Fatalf("Rails comparison %s: %v", path, err)
	}
	return recorded
}

// Show the first disagreement even for a long series of calendar results.
func checkFixture(cmd *exec.Cmd, recorded []byte) error {
	live, err := cmd.Output()
	if err != nil {
		return err
	}
	if bytes.Equal(live, recorded) {
		return nil
	}
	i := 0
	for i < len(live) && i < len(recorded) && live[i] == recorded[i] {
		i++
	}
	return fmt.Errorf("output changed at byte %d: got %.80q, recorded %.80q", i, live[i:], recorded[i:])
}
