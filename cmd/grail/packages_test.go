package main

import (
	"os"
	"testing"
)

func TestInvalidOwnership(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, targets := range []string{
		`{"package":"shop","output":"../shop/records.gen.go"}`,
		`{"package":"shop","output":"shop/records.gen.go","table":["products"]}`,
		`{"package":"shop","output":"shop/records.gen.go"},{"package":"people","output":"people/records.gen.go"}`,
		`{"package":"shop","output":"shop/records.gen.go","tables":["products"]},{"package":"people","output":"people/records.gen.go","tables":["products"]}`,
		`{"package":"shop","output":"shop/records.gen.go","tables":["products"]},{"package":"people","output":"shop/other.gen.go"}`,
	} {
		if err := os.WriteFile("grail.json", []byte(`{"records":[`+targets+`]}`), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := readPackages(); err == nil {
			t.Errorf("accepted conflicting configuration %s", targets)
		}
	}
}
