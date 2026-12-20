package graillint

import (
	"testing"

	"github.com/golangci/plugin-module-register/register"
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
	analysistest.RunWithSuggestedFixes(t, analysistest.TestData(), checks[0], "app")
}
