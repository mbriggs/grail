//go:build !grail_sqlite

package web

import (
	"os"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/testdb"
)

func TestBrowserTutorial(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	cmd := testcases.Node(t.Context(), "testdata/tutorial.mjs")
	cmd.Env = append(os.Environ(), "GRAIL_ENV=development", "GRAIL_SQLITE_PATH=", "GRAIL_APP_TEST_URL=", "GRAIL_ADDR=127.0.0.1:0", "GOWORK=off")
	if raw := os.Getenv("GRAIL_TEST_URL"); raw != "" {
		for _, name := range []string{"GUIDE_DEV_URL", "GUIDE_TEST_URL", "GUIDE_RESTORE_URL", "GUIDE_DEPOT_URL"} {
			cmd.Env = append(cmd.Env, name+"="+testdb.Postgres(t, raw).Config().ConnString())
		}
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
