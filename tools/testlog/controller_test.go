package main

import (
	"github.com/mbriggs/grail/internal/testcases"
	"testing"
)

func TestControllerSQL(t *testing.T) { testcases.CheckControllers(t, "../../examples") }
