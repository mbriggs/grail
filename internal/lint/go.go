package lint

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"strings"
)

// Source retains the caller's spelling of a path for diagnostics.
type Source struct {
	File                *ast.File
	Package             []*ast.File // Every file sharing Info, for checks across files.
	Files               *token.FileSet
	Info                *types.Info
	Path, Filename      string
	Data                []byte
	MisplacedController bool
}

// Diagnostic keeps analysis drivers out of the runtime view compiler.
type Diagnostic struct {
	Message     string
	Pos, NilEnd token.Pos
}

type checker struct {
	file  *ast.File
	pkg   []*ast.File
	info  *types.Info
	files *token.FileSet
	emit  func(Diagnostic)
}

func (c *checker) report(pos token.Pos, message string) {
	c.emit(Diagnostic{Pos: pos, Message: message})
}

// Check keeps syntax diagnostics available for test files, incomplete editor
// buffers and files excluded by the current build tags.
func (src Source) Check(domain bool) error {
	if src.File == nil || src.Info == nil {
		src.Files = token.NewFileSet()
	}
	var problems []error
	err := src.Analyze(domain, func(d Diagnostic) {
		p := src.Files.PositionFor(d.Pos, false)
		problems = append(problems, fmt.Errorf("%s:%d:%d: %s", src.Path, p.Line, p.Column, d.Message))
	})
	return errors.Join(append(problems, err)...)
}

// Analyze reports at token positions for editor and vet integrations.
func (src Source) Analyze(domain bool, emit func(Diagnostic)) error {
	if src.File == nil || src.Info == nil {
		if src.Files == nil {
			src.Files = token.NewFileSet()
		}
		file, err := parser.ParseFile(src.Files, src.Path, src.Data, parser.SkipObjectResolution|parser.ParseComments)
		if err != nil {
			return err
		}
		src.File, src.Info = file, nil
	}
	if strings.HasSuffix(src.Path, "_test.go") {
		return nil
	}
	c := checker{file: src.File, pkg: src.Package, files: src.Files, info: src.Info, emit: emit}
	pkg := src.File.Name.Name
	src.Filename = filepath.ToSlash(strings.ReplaceAll(src.Filename, `\`, "/"))
	c.controllers(src.Filename, src.MisplacedController)
	c.channels(src.Filename)
	// Editors may send just "query.go" from inside web/controllers/rooms.
	rolePath := src.Path
	if i := strings.LastIndex(src.Filename, "/web/"); i >= 0 {
		rolePath = src.Filename[i+1:]
	}
	if matchesRole(rolePath, pkg, webRole) {
		checkSQL(c.file, c.info, c.report)
	}
	if domain || pkg == "domain" || pkg == "models" {
		c.domain()
	}
	c.calls(matchesRole(rolePath, pkg, viewRole))
	if c.info != nil {
		c.generated(src.Filename)
		c.engine()
		c.validation()
		c.fieldNames()
		c.uniqueMessages()
		c.filters()
		c.filterMethods()
		c.unusedActions()
		c.views()
		c.pathComparisons()
		c.security()
	}
	return nil
}
