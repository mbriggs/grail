package main

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
)

const modulePrefix = "github.com/mbriggs/grail/"

type listedPackage struct {
	Dir, ImportPath                                   string
	Imports, Deps, GoFiles, TestGoFiles, XTestGoFiles []string
}

// Read each build graph once. Imports and Deps exclude test dependencies,
// while the file lists let the verification checks inspect tests separately.
type packageGraph struct {
	packages map[string]listedPackage
	tags     string
	once     sync.Once
}

var standard packageGraph
var sqliteOnly = packageGraph{tags: "grail_sqlite"}

func (b *packageGraph) list(t *testing.T) map[string]listedPackage {
	t.Helper()
	b.once.Do(func() {
		//nolint:gosec // Both build tags are fixed in this file.
		cmd := exec.CommandContext(t.Context(), "go", "list", "-tags="+b.tags,
			"-json=Dir,ImportPath,Imports,Deps,GoFiles,TestGoFiles,XTestGoFiles", modulePrefix+"...")
		cmd.Dir = "../.."
		// Inventory the checkout's examples even when the caller tests the
		// framework alone with GOWORK=off.
		cmd.Env = append(cmd.Environ(), "GOWORK=auto")
		cmd.Stderr = os.Stderr
		data, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		dec := jsontext.NewDecoder(bytes.NewReader(data))
		packages := make(map[string]listedPackage)
		for {
			var pkg listedPackage
			decodeErr := json.UnmarshalDecode(dec, &pkg)
			if errors.Is(decodeErr, io.EOF) {
				break
			}
			if decodeErr != nil {
				t.Fatal(decodeErr)
			}
			packages[strings.TrimPrefix(pkg.ImportPath, modulePrefix)] = pkg
		}
		b.packages = packages
	})
	if len(b.packages) == 0 {
		t.Fatalf("no workspace packages found with tags %q", b.tags)
	}
	return b.packages
}
