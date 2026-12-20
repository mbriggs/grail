package main

import (
	"github.com/mbriggs/grail/tools/graillint"
	"golang.org/x/tools/go/analysis"
	"testing"
)

func TestVetAnalyzer(t *testing.T) {
	if err := analysis.Validate([]*analysis.Analyzer{graillint.Analyzer}); err != nil {
		t.Fatal(err)
	}
}
