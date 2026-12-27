// Package graillint exposes Grail application checks to analysis drivers.
package graillint

import (
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/mbriggs/grail/internal/lint"
	"github.com/mbriggs/grail/internal/viewlint"
	"golang.org/x/tools/go/analysis"
)

// Analyzer runs the typed checks used by grail lint on one package.
var Analyzer = &analysis.Analyzer{Name: "grail", Doc: "check Grail application conventions", Run: run}

func run(pass *analysis.Pass) (any, error) {
	emit := func(issue lint.Diagnostic) {
		d := analysis.Diagnostic{Pos: issue.Pos, Message: issue.Message}
		if issue.NilEnd.IsValid() {
			d.SuggestedFixes = []analysis.SuggestedFix{{Message: "Return nil", TextEdits: []analysis.TextEdit{{Pos: issue.Pos, End: issue.NilEnd, NewText: []byte("nil")}}}}
		}
		pass.Report(d)
	}
	roots := lint.ControllerRoots{}
	domains := map[string]bool{}
	for _, file := range pass.Files {
		path, pathErr := filepath.Abs(pass.Fset.PositionFor(file.Pos(), false).Filename)
		if pathErr != nil {
			return nil, pathErr
		}
		dir := filepath.Dir(path)
		if _, known := domains[dir]; !known {
			domain, err := domainDir(dir)
			if err != nil {
				return nil, err
			}
			domains[dir] = domain
		}
		want := roots.Lookup(dir)
		source := lint.Source{MisplacedController: want != "" && !strings.HasPrefix(path, want), File: file, Files: pass.Fset, Info: pass.TypesInfo, Package: pass.Files, Path: path, Filename: path}
		if err := source.Analyze(domains[dir], emit); err != nil {
			return nil, err
		}
		viewlint.Check(source, emit)
	}
	return nil, nil //nolint:nilnil // This analyzer reports diagnostics without a result type.
}

func domainDir(dir string) (bool, error) {
	if filepath.Base(dir) == "domain" {
		return true, nil
	}
	for root := dir; ; root = filepath.Dir(root) {
		raw, err := os.ReadFile(filepath.Join(root, "grail.json")) //nolint:gosec // Read the analyzed package’s own project configuration.
		if err == nil {
			return configuredDomain(raw, root, dir)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil || root == filepath.Dir(root) {
			return false, nil
		}
	}
}
func configuredDomain(raw []byte, root, dir string) (bool, error) {
	var cfg struct {
		Records []struct {
			Package string   `json:"package"`
			Output  string   `json:"output"`
			Tables  []string `json:"tables"`
		} `json:"records"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return false, err
	}
	for _, r := range cfg.Records {
		if r.Package == "main" && r.Tables != nil && len(r.Tables) == 0 {
			continue
		}
		if filepath.Join(root, filepath.Dir(r.Output)) == dir {
			return true, nil
		}
	}
	return false, nil
}
