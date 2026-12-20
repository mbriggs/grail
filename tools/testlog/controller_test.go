package testlog

import (
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
)

func TestControllerSQL(t *testing.T) { testcases.CheckControllers(t, "../../examples") }
