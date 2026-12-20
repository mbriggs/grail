package testlog

import (
	"slices"
	"testing"
)

// Only the stored-format options need v1. Compatibility tests can still
// use the original codec to check upgrades.
func TestJSONImports(t *testing.T) {
	for _, b := range []*packageGraph{&standard, &sqliteOnly} {
		for name, pkg := range b.list(t) {
			if name != "internal/wirejson" && slices.Contains(pkg.Imports, "encoding/json") {
				t.Errorf("%s imports encoding/json with tags %q, use encoding/json/v2 or encoding/json/jsontext", name, b.tags)
			}
		}
	}
}
