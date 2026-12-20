package sqlite

import (
	"os"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
)

func TestMain(m *testing.M) {
	// The crash child deliberately exits with open pools and a live checkpointer.
	if os.Getenv("GRAIL_WAL_TEST_CHILD") != "" {
		os.Exit(m.Run())
	}
	os.Exit(testcases.Run(m, testdb.ClosePools))
}
