package main

import (
	"strings"
	"testing"
)

func FuzzModuleDeclaration(f *testing.F) {
	f.Fuzz(func(t *testing.T, s string) {
		if strings.ContainsAny(s, "\r\n") {
			return
		}
		if got := parseModulePath([]byte("//" + s + "\nmodule example.org/shop")); got != "example.org/shop" {
			t.Fatal(got)
		}
	})
}
