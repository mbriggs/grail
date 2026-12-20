package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestJSONImports checks production imports, including codegen and the CLI.
// Tests can still use the original codec to check compatibility on upgrades.
func TestJSONImports(t *testing.T) {
	const callers = `{{range .Imports}}{{if eq . "encoding/json"}}{{$.ImportPath}}{{end}}{{end}}`
	cmd := exec.CommandContext(t.Context(), "go", "list", "-f", callers, "./...")
	cmd.Dir = "../.."
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	for path := range strings.FieldsSeq(string(out)) {
		if path != "github.com/mbriggs/grail/internal/wirejson" {
			t.Errorf("%s imports encoding/json, use encoding/json/v2 or encoding/json/jsontext", path)
		}
	}
}
