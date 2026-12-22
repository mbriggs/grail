package main

import (
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"html/template"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// routeHandler is what answers a route. File is empty outside the app.
type routeHandler struct {
	Name string
	File string
	Link template.URL // Opens File in an editor.
	Line int
}

type place struct {
	file string
	line int
}

// handlers finds functions in the app's current source. The running app sends
// only names, so a line stays right after an edit above it.
type handlers struct {
	source   appSource
	packages map[string]map[string]place
}

// find explains a name such as "example.com/shop/web.(*Products).Show".
func (h handlers) find(name string) routeHandler {
	if name == "" {
		return routeHandler{}
	}
	// Type arguments can hold whole package paths, even nested ones.
	if open, end := strings.Index(name, "["), strings.LastIndex(name, "]"); open >= 0 && end > open {
		name = name[:open] + name[end+1:]
	}
	// The linker escapes dots in the last part of a package's path.
	slash := strings.LastIndex(name, "/") + 1
	last, rest, _ := strings.Cut(name[slash:], ".")
	if plain, err := url.PathUnescape(last); err == nil {
		last = plain
	}
	symbol := strings.NewReplacer("(*", "", ")", "").Replace(rest)
	symbol = strings.TrimSuffix(symbol, "-fm")
	symbol, _, inside := strings.Cut(symbol, ".func")
	rel, ok := h.dir(name[:slash] + last)
	if !ok {
		return routeHandler{Name: last + "." + symbol}
	}
	out := routeHandler{Name: symbol}
	owner, action, supplied := strings.Cut(symbol, "#")
	if supplied {
		// A helper runs this action. A method with its name is the best
		// place to look, but the label doesn't claim that it answers.
		out.Name, symbol = owner+" ("+action+")", owner+"."+action
	}
	found, ok := h.declared(rel)[symbol]
	if supplied && !ok {
		found, ok = h.declared(rel)[owner]
	}
	if inside {
		out.Name = "Function in " + symbol
	}
	if ok {
		out.File, out.Line, out.Link = found.file, found.line, h.source.link(found.file, found.line)
	}
	return out
}

// dir turns a package's path into a directory of the app.
func (h handlers) dir(pkg string) (string, bool) {
	if h.source.module == "" || h.source.dir == "" {
		return "", false
	}
	if pkg == h.source.module || pkg == "main" {
		return ".", true
	}
	rel, ok := strings.CutPrefix(pkg, h.source.module+"/")
	return rel, ok && filepath.IsLocal(rel)
}

func (h handlers) declared(rel string) map[string]place {
	if known, ok := h.packages[rel]; ok {
		return known
	}
	found := map[string]place{}
	h.packages[rel] = found
	entries, err := os.ReadDir(filepath.Join(h.source.dir, rel))
	if err != nil {
		return found
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		h.read(path.Join(rel, entry.Name()), found)
	}
	return found
}

func (h handlers) read(name string, found map[string]place) {
	f, name := h.source.open(name)
	if f == nil {
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSource))
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return
	}
	// Leave out files for another system.
	if match, matchErr := build.Default.MatchFile(filepath.Join(h.source.dir, path.Dir(name)), path.Base(name)); matchErr == nil && !match {
		return
	}
	files := token.NewFileSet()
	// An unfinished edit still has most of its declarations.
	file, _ := parser.ParseFile(files, name, data, parser.SkipObjectResolution)
	if file == nil {
		return
	}
	for symbol, at := range declarations(file) {
		found[symbol] = place{file: name, line: files.Position(at).Line}
	}
}

func declarations(file *ast.File) map[string]token.Pos {
	found := map[string]token.Pos{}
	for _, d := range file.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			name := d.Name.Name
			if d.Recv != nil && len(d.Recv.List) == 1 {
				name = receiverName(d.Recv.List[0].Type) + "." + name
			}
			found[name] = d.Name.Pos()
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				if t, ok := spec.(*ast.TypeSpec); ok {
					found[t.Name.Name] = t.Name.Pos()
				}
			}
		}
	}
	return found
}

func receiverName(e ast.Expr) string {
	if star, ok := e.(*ast.StarExpr); ok {
		e = star.X
	}
	switch generic := e.(type) {
	case *ast.IndexExpr:
		e = generic.X
	case *ast.IndexListExpr:
		e = generic.X
	}
	if name, ok := e.(*ast.Ident); ok {
		return name.Name
	}
	return ""
}
