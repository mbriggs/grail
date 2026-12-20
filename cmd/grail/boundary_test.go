package main

import (
	"strings"
	"testing"
)

func FuzzModuleDeclaration(f *testing.F) {
	f.Add("shop/v2")
	f.Add("a.b-c_d")
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 256 {
			return
		}
		path := "example.org/" + strings.Map(func(r rune) rune {
			if strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-", r) {
				return r
			}
			return 'x'
		}, s)
		for _, quote := range []string{"", "\"", "`"} {
			src := "// module ignored\n\tmodule\t" + quote + path + quote + " // app\r\n"
			if got := parseModulePath([]byte(src)); got != path {
				t.Fatal(got, path)
			}
		}
		if strings.ContainsAny(s, "\r\n") {
			return
		}
		if got := parseModulePath([]byte("//" + s + "\nmodule example.org/shop")); got != "example.org/shop" {
			t.Fatal(got)
		}
	})
}
