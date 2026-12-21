package testlog

import (
	"slices"
	"testing"
)

// Only the stored-format options need v1. Compatibility tests can still
// use the original codec to check upgrades.
func TestJSONImports(t *testing.T) {
	for name, pkg := range standard.list(t) {
		if name != "internal/wirejson" && slices.Contains(pkg.Imports, "encoding/json") {
			t.Errorf("%s imports encoding/json, use encoding/json/v2 or encoding/json/jsontext", name)
		}
	}
}
