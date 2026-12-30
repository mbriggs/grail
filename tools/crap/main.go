// Package crap fails functions that are too complex for how well they're tested.
//
// The score is CC² × (1 − coverage)³ + CC, where CC is the cyclomatic complexity.
package crap

import (
	"cmp"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"math"
	"slices"
	"strings"

	"golang.org/x/tools/cover"
)

const limit = 30

type function struct {
	name, place string
	complexity  int
	tested      float64
}

func (f function) score() float64 {
	cc := float64(f.complexity)
	return cc*cc*math.Pow(1-f.tested, 3) + cc
}

// Check scores each function in a profile from go test -coverprofile and prints those
// above the limit. The module's sources are in tree.
func Check(out io.Writer, tree fs.FS, module, profile string) error {
	profiles, err := cover.ParseProfiles(profile)
	if err != nil {
		return err
	}
	if len(profiles) == 0 {
		return errors.New("crap: the coverage profile is empty")
	}
	var failed []function
	for _, p := range profiles {
		name, ok := strings.CutPrefix(p.FileName, module+"/")
		if !ok {
			return fmt.Errorf("crap: %s is outside %s", p.FileName, module)
		}
		functions, err := inspect(tree, name, p.Blocks)
		if err != nil {
			return err
		}
		failed = append(failed, slices.DeleteFunc(functions, func(f function) bool { return f.score() <= limit })...)
	}
	if len(failed) == 0 {
		return nil
	}
	slices.SortStableFunc(failed, func(a, b function) int { return cmp.Compare(b.score(), a.score()) })
	for _, f := range failed {
		if _, err := fmt.Fprintln(out, f); err != nil {
			return err
		}
	}
	return fmt.Errorf("%d functions are too complex for their tests", len(failed))
}

// String says what brings the function down to the limit.
func (f function) String() string {
	at := fmt.Sprintf("%s: %s: complexity %d", f.place, f.name, f.complexity)
	if f.complexity >= limit {
		return at + ". Split it."
	}
	need := 1 - math.Cbrt(float64(limit-f.complexity)/float64(f.complexity*f.complexity))
	return fmt.Sprintf("%s, %.0f%% tested. Test at least %.0f%% of it, or split it.", at, math.Floor(f.tested*100), math.Ceil(need*100))
}

func inspect(tree fs.FS, name string, blocks []cover.ProfileBlock) ([]function, error) {
	src, err := fs.ReadFile(tree, name)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil || ast.IsGenerated(file) {
		return nil, err
	}
	var out []function
	for _, decl := range file.Decls {
		ast.Inspect(decl, func(node ast.Node) bool {
			var body *ast.BlockStmt
			name := "func"
			switch fn := node.(type) {
			case *ast.FuncDecl:
				body, name = fn.Body, fn.Name.Name
			case *ast.FuncLit: // One in a package variable. Those in a function count as part of it.
				body = fn.Body
			default:
				return true
			}
			if body == nil {
				return false
			}
			start, end := fset.Position(body.Pos()), fset.Position(body.End())
			var total, tested int
			for _, b := range blocks {
				if cmp.Or(cmp.Compare(b.StartLine, start.Line), cmp.Compare(b.StartCol, start.Column)) >= 0 &&
					cmp.Or(cmp.Compare(b.EndLine, end.Line), cmp.Compare(b.EndCol, end.Column)) <= 0 {
					total += b.NumStmt
					if b.Count > 0 {
						tested += b.NumStmt
					}
				}
			}
			f := function{name: name, place: fset.Position(node.Pos()).String(), complexity: complexity(body), tested: 1}
			if total > 0 {
				f.tested = float64(tested) / float64(total)
			}
			out = append(out, f)
			return false
		})
	}
	return out, nil
}

func complexity(body ast.Node) int {
	n := 1
	ast.Inspect(body, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt:
			n++
		case *ast.CaseClause:
			if node.List != nil {
				n++
			}
		case *ast.CommClause:
			if node.Comm != nil {
				n++
			}
		case *ast.BinaryExpr:
			if node.Op == token.LAND || node.Op == token.LOR {
				n++
			}
		}
		return true
	})
	return n
}
