package actioncable

import (
	"os"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
)

func TestMain(m *testing.M) { os.Exit(testcases.Run(m, testdb.ClosePools)) }
