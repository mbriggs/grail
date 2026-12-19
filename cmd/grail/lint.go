package main

import (
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mbriggs/grail/internal/lint"
	"github.com/mbriggs/grail/internal/view"
	gopackages "golang.org/x/tools/go/packages"
)

func (c cli) lint(args []string, in io.Reader) error {
	flags := flag.NewFlagSet("grail lint", flag.ContinueOnError)
	filename := flags.String("stdin-filename", "<stdin>", "filename for diagnostics and file type when reading -")
	if err := flags.Parse(args); err != nil {
		return err
	}
	paths := flags.Args()
	if len(paths) == 1 && paths[0] == "-" {
		data, err := io.ReadAll(in)
		if err != nil {
			return err
		}
		if filepath.Ext(*filename) != ".go" {
			return view.LintFile(*filename, string(data), c.path(*filename))
		}
		abs, err := filepath.Abs(c.path(*filename))
		if err != nil {
			return err
		}
		return lintGo([]lint.Source{{Path: *filename, Filename: abs, Data: data}}, map[string][]byte{abs: data})
	}
	if *filename != "<stdin>" {
		return errors.New("grail lint: --stdin-filename requires -")
	}
	if len(paths) == 0 {
		paths = []string{"."}
	}
	var sources []lint.Source
	err := c.walkFiles(paths, func(path string, data []byte, _ os.FileMode) error {
		if filepath.Ext(path) != ".go" {
			return view.LintFile(path, string(data), path)
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		sources = append(sources, lint.Source{Path: path, Filename: abs, Data: data})
		return nil
	}, ".grail", ".go")
	return errors.Join(err, lintGo(sources, nil))
}

// Load each module once. Type check whole packages but only report on selected files.
// A controllers directory opts the application into controller placement.
// Include unsaved controllers when checking a batch of editor buffers.
func checkControllerLocations(sources []lint.Source) {
	roots := map[string]bool{}
	for i := range sources {
		path := filepath.ToSlash(sources[i].Filename)
		if j := strings.LastIndex(path, "/web/controllers/"); j >= 0 {
			roots[path[:j]] = true
		}
	}
	for i := range sources {
		path := filepath.ToSlash(sources[i].Filename)
		j := strings.LastIndex(path, "/web/")
		if j < 0 || strings.HasPrefix(path[j:], "/web/controllers/") {
			continue
		}
		root := path[:j]
		if _, known := roots[root]; !known {
			dir, err := os.Stat(filepath.Join(root, "web/controllers"))
			roots[root] = err == nil && dir.IsDir()
		}
		sources[i].MisplacedController = roots[root]
	}
}

func lintGo(sources []lint.Source, overlay map[string][]byte) error {
	checkControllerLocations(sources)
	modules := make(map[string][]string)
	domains := make(map[string]bool)
	seen := make(map[string]bool)
	selected := make(map[string]*lint.Source)
	for i := range sources {
		src := &sources[i]
		if strings.HasSuffix(src.Path, "_test.go") {
			continue
		}
		selected[src.Filename] = src
		dir := filepath.Dir(src.Filename)
		if seen[dir] {
			continue
		}
		seen[dir] = true
		for root := dir; ; root = filepath.Dir(root) {
			if _, err := os.Stat(filepath.Join(root, "grail.json")); err == nil {
				p, err := (cli{dir: root}).loadPackages()
				if err != nil {
					return err
				}
				for _, r := range p.Records {
					domains[filepath.Join(root, filepath.Dir(r.Output))] = true
				}
			}
			if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
				rel, err := filepath.Rel(root, dir)
				if err != nil {
					return err
				}
				modules[root] = append(modules[root], "./"+filepath.ToSlash(rel))
				break
			}
			if root == filepath.Dir(root) {
				break
			}
		}
	}
	var problems []error
	for root, dirs := range modules {
		slices.Sort(dirs)
		cfg := gopackages.Config{Dir: root, Mode: gopackages.LoadSyntax, Overlay: overlay}
		pkgs, err := gopackages.Load(&cfg, dirs...)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		for _, pkg := range pkgs {
			if slices.ContainsFunc(pkg.Errors, func(e gopackages.Error) bool { return e.Kind == gopackages.ParseError }) {
				continue
			}
			for _, file := range pkg.Syntax {
				name := pkg.Fset.PositionFor(file.Pos(), false).Filename
				if src := selected[name]; src != nil {
					src.File, src.Files, src.Info = file, pkg.Fset, pkg.TypesInfo
				}
			}
		}
	}
	for _, src := range sources {
		dir := filepath.Dir(src.Filename)
		if err := src.Check(domains[dir] || filepath.Base(dir) == "domain"); err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}
