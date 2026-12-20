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
	Files               *token.FileSet
	Info                *types.Info
	Path, Filename      string
	Data                []byte
	MisplacedController bool
}

type checker struct {
	file     *ast.File
	info     *types.Info
	files    *token.FileSet
	path     string
	problems []error
}

func (c *checker) report(pos token.Pos, message string) {
	p := c.files.PositionFor(pos, false)
	c.problems = append(c.problems, fmt.Errorf("%s:%d:%d: %s", c.path, p.Line, p.Column, message))
}

// Check keeps syntax diagnostics available for test files, incomplete editor
// buffers and files excluded by the current build tags.
func (src Source) Check(domain bool) error {
	if src.File == nil || src.Info == nil {
		src.Files = token.NewFileSet()
		file, err := parser.ParseFile(src.Files, src.Path, src.Data, parser.SkipObjectResolution|parser.ParseComments)
		if err != nil {
			return err
		}
		src.File, src.Info = file, nil
	}
	if strings.HasSuffix(src.Path, "_test.go") {
		return nil
	}
	c := checker{file: src.File, files: src.Files, info: src.Info, path: src.Path}
	pkg := src.File.Name.Name
	c.controllers(src.Filename, src.MisplacedController)
	c.channels(src.Filename)
	// Editors may send just "query.go" from inside web/controllers/rooms.
	rolePath := src.Path
	if i := strings.LastIndex(filepath.ToSlash(src.Filename), "/web/"); i >= 0 {
		rolePath = src.Filename[i+1:]
	}
	if matchesRole(rolePath, pkg, webRole) {
		checkSQL(c.file, c.info, c.report)
	}
	if domain || pkg == "domain" || pkg == "models" {
		c.domain()
	}
	c.calls(matchesRole(rolePath, pkg, viewRole))
	return errors.Join(c.problems...)
}
