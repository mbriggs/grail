// Package graillint exposes Grail application checks to analysis drivers.
package graillint

import (
	"path/filepath"

	"github.com/mbriggs/grail/internal/lint"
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
	for _, file := range pass.Files {
		path := pass.Fset.PositionFor(file.Pos(), false).Filename
		source := lint.Source{File: file, Files: pass.Fset, Info: pass.TypesInfo, Path: path, Filename: path}
		if err := source.Analyze(filepath.Base(filepath.Dir(path)) == "domain", emit); err != nil {
			return nil, err
		}
	}
	return nil, nil //nolint:nilnil // This analyzer reports diagnostics without a result type.
}
