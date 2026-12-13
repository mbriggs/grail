package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"testing"
)

func TestProfileUnion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cover.out")
	const profile = `mode: atomic
grail/job/q.go:3.2,4.6 3 0
grail/job/q.go:3.2,4.6 3 7
grail/job/q.go:5.1,5.6 1 0
grail/job/q.go:8.1,9.1 4 0
other/job/q.go:5.1,5.6 1 1
`
	if err := os.WriteFile(path, []byte(profile), 0600); err != nil {
		t.Fatal(err)
	}
	blocks, err := parseCoverProfile(path, "grail")
	if err != nil {
		t.Fatal(err)
	}
	f := funcScore{cc: 4, startLine: 3, startCol: 2, endLine: 7, endCol: 1}
	scoreFunc(&f, blocks["job/q.go"], "pessimistic")
	if f.totalStmts != 4 || f.coveredStmts != 3 || f.cov != 0.75 || f.crap != 4.25 {
		t.Fatalf("%+v", f)
	}
}
func TestRiskBoundary(t *testing.T) {
	for cc, want := range map[int]float64{5: 30, 6: 42} {
		f := funcScore{cc: cc}
		scoreFunc(&f, nil, "pessimistic")
		if f.crap != want || f.cov != 0 {
			t.Fatalf("%+v", f)
		}
	}
}
func TestBranchCount(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "sample.go", `package sample
 func f(a,b bool){if a && b || a {for {break}}; switch {case a: return; default: return}}`, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := cyclomaticComplexity(file.Decls[0].(*ast.FuncDecl).Body); got != 6 {
		t.Fatal(got)
	}
}
