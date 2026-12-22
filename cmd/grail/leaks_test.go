package main

import (
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
)

func TestMain(m *testing.M) {
	// Without a key, each server a test starts would save one for the developer.
	if _, set := os.LookupEnv(secretEnv); !set {
		if err := os.Setenv(secretEnv, strings.Repeat("a", 64)); err != nil {
			panic(err)
		}
	}
	os.Exit(testcases.Run(m, testdb.ClosePools))
}
