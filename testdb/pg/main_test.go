package pgtest_test

import (
	"os"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
)

// A race that leaves its change running would leak a goroutine.
func TestMain(m *testing.M) { os.Exit(testcases.Run(m, testdb.ClosePools)) }
