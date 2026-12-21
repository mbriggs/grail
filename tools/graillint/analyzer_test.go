package graillint

import (
	"go/token"
	"path/filepath"
	"testing"

	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/analysistest"
)

func TestAnalyzer(t *testing.T) {
	factory, err := register.GetPlugin("grail")
	if err != nil {
		t.Fatal(err)
	}
	p, err := factory(nil)
	if err != nil || p.GetLoadMode() != register.LoadModeTypesInfo {
		t.Fatal(err)
	}
	checks, err := p.BuildAnalyzers()
	if err != nil || len(checks) != 1 {
		t.Fatal(err)
	}
	analysistest.RunWithSuggestedFixes(t, analysistest.TestData(), checks[0], "app", "github.com/mbriggs/grail/cache", "store/inventory", "store/web/controllers")
}

// Vet drivers can supply a basename from the package directory or a
// ./-prefixed filename from the module root. Keep the original token offsets.
func TestRelativePaths(t *testing.T) {
	root := analysistest.TestData()
	for _, test := range []struct {
		pkg, dir, file string
		want           int
	}{
		{"store/inventory", "inventory", "misplaced_controller.go", 2},
		{"store/web/controllers", ".", "./web/controllers/home_controller.go", 0},
	} {
		t.Run(test.pkg, func(t *testing.T) {
			results := analysistest.Run(t, root, Analyzer, test.pkg)
			t.Chdir(filepath.Join(root, "src", "store", test.dir))
			pass := results[0].Pass
			file := pass.Fset.File(pass.Files[0].Pos())
			files := token.NewFileSet()
			files.AddFile(test.file, file.Base(), file.Size())
			var got []string
			_, err := run(&analysis.Pass{Files: pass.Files, Fset: files, TypesInfo: pass.TypesInfo, Report: func(d analysis.Diagnostic) { got = append(got, d.Message) }})
			if err != nil || len(got) != test.want {
				t.Fatal(got, err)
			}
		})
	}
}
