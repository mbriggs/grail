package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/testdb/pg"
)

func TestBrowserTutorial(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	cmd := testcases.Node(t.Context(), "testdata/tutorial.mjs")
	cmd.Dir = "../../examples/guides/web"
	cmd.Env = append(os.Environ(), "GUIDE_WORKSPACE="+tutorialWorkspace(t), "GRAIL_ENV=development", "GRAIL_SQLITE_PATH=", "GRAIL_APP_TEST_URL=", "GRAIL_ADDR=127.0.0.1:0", "GOWORK=off")
	if raw := os.Getenv("GRAIL_TEST_URL"); raw != "" {
		for _, name := range []string{"GUIDE_DEV_URL", "GUIDE_TEST_URL", "GUIDE_RESTORE_URL", "GUIDE_TALKS_URL"} {
			cmd.Env = append(cmd.Env, name+"="+pgtest.Fresh(t, raw).Config().ConnString())
		}
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Reuse build paths across runs, but never clean up another runner's blog.
func tutorialWorkspace(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	id := sha256.Sum256([]byte(root))
	for i := range 8 {
		dir := filepath.Join(os.TempDir(), fmt.Sprintf("grail-tutorial-%x-%d", id[:8], i))
		err = os.Mkdir(dir, 0700)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if cleanupErr := os.RemoveAll(dir); cleanupErr != nil {
				t.Error(cleanupErr)
			}
		})
		return dir
	}
	t.Fatal("all tutorial workspaces are occupied")
	return ""
}

func TestTutorialWorkspace(t *testing.T) {
	first := tutorialWorkspace(t)
	t.Run("overlap", func(t *testing.T) {
		if tutorialWorkspace(t) == first {
			t.Fatal("concurrent tutorials shared a folder")
		}
	})
	if _, err := os.Stat(first); err != nil {
		t.Fatal(err)
	}
}
