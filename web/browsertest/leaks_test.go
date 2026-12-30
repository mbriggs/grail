package browsertest

import (
	"os"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
)

func TestMain(m *testing.M) { os.Exit(testcases.Run(m, nil)) }
