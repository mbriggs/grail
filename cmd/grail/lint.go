package main

import (
	"errors"
	"flag"
	"fmt"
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
	err := c.walkFiles(paths, func(root *os.Root, name string, data []byte, _ os.FileMode) error {
		path := filepath.Join(root.Name(), name)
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

// A controllers directory opts the application into controller placement.
// Include unsaved controllers when checking a batch of editor buffers.
func checkControllerLocations(sources []lint.Source) {
	roots := controllerRoots{}
	for _, src := range sources {
		if i := strings.LastIndex(filepath.ToSlash(src.Filename), "/web/controllers/"); i >= 0 {
			root := src.Filename[:i]
			roots[root] = filepath.Join(root, "web/controllers") + string(filepath.Separator)
		}
	}
	for i, src := range sources {
		want := roots.lookup(filepath.Dir(src.Filename))
		sources[i].MisplacedController = want != "" && !strings.HasPrefix(src.Filename, want)
	}
}

// Cache the nearest application's controller directory, stopping at go.mod
// so that a nested module can choose its own layout.
type controllerRoots map[string]string

func (roots controllerRoots) lookup(dir string) string {
	if path, ok := roots[dir]; ok {
		return path
	}
	path := filepath.Join(dir, "web/controllers")
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		roots[dir] = path + string(filepath.Separator)
	} else if _, err := os.Stat(filepath.Join(dir, "go.mod")); os.IsNotExist(err) && dir != filepath.Dir(dir) {
		roots[dir] = roots.lookup(filepath.Dir(dir))
	} else {
		roots[dir] = ""
	}
	return roots[dir]
}

// Load each module once. Type check whole packages but only report on selected files.
func lintGo(sources []lint.Source, overlay map[string][]byte) error {
	for i := range sources {
		src := &sources[i]
		name := canonicalPath(src.Filename)
		if data, ok := overlay[src.Filename]; ok && name != src.Filename {
			delete(overlay, src.Filename)
			overlay[name] = data
		}
		src.Filename = name
	}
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
		// Go treats testdata as fixtures. These files may belong to different
		// package fragments assembled by generator tests.
		if overlay == nil && strings.Contains(filepath.ToSlash(src.Filename), "/testdata/") {
			continue
		}
		selected[src.Filename] = src
		dir := filepath.Dir(src.Filename)
		if seen[dir] {
			continue
		}
		seen[dir] = true
		if err := addLintDirectory(dir, modules, domains); err != nil {
			return err
		}
	}
	var problems []error
	for root, dirs := range modules {
		slices.Sort(dirs)
		cfg := gopackages.Config{Dir: root, Mode: gopackages.LoadSyntax, Overlay: overlay}
		problems = append(problems, loadLintPackages(&cfg, dirs, selected)...)
	}
	for _, src := range sources {
		dir := filepath.Dir(src.Filename)
		if err := src.Check(domains[dir] || filepath.Base(dir) == "domain"); err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}

func addLintDirectory(dir string, modules map[string][]string, domains map[string]bool) error {
	for root := dir; ; root = filepath.Dir(root) {
		if _, err := os.Stat(filepath.Join(root, "grail.json")); err == nil {
			p, err := (cli{dir: root}).loadPackages()
			if err != nil {
				return err
			}
			for _, r := range p.Records {
				// A command can own named SQL without defining any records.
				if r.Package == "main" && r.queriesOnly() {
					continue
				}
				domains[filepath.Join(root, filepath.Dir(r.Output))] = true
			}
		}
		if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
			rel, err := filepath.Rel(root, dir)
			if err != nil {
				return err
			}
			modules[root] = append(modules[root], "./"+filepath.ToSlash(rel))
			return nil
		}
		if root == filepath.Dir(root) {
			return nil
		}
	}
}

func loadLintPackages(cfg *gopackages.Config, dirs []string, selected map[string]*lint.Source) []error {
	var problems []error
	pkgs, err := gopackages.Load(cfg, dirs...)
	if err != nil {
		return []error{err}
	}
	for _, pkg := range pkgs {
		problems = append(problems, lintLoadErrors(pkg, cfg.Overlay != nil)...)
		if pkg.TypesInfo == nil || pkg.Fset == nil || slices.ContainsFunc(pkg.Errors, func(e gopackages.Error) bool { return e.Kind == gopackages.ParseError }) {
			continue
		}
		for _, file := range pkg.Syntax {
			name := pkg.Fset.PositionFor(file.Pos(), false).Filename
			if src := selected[canonicalPath(name)]; src != nil {
				src.File, src.Files, src.Info = file, pkg.Fset, pkg.TypesInfo
			}
		}
	}
	if len(pkgs) == 0 {
		problems = append(problems, fmt.Errorf("grail lint: no packages loaded for %v", dirs))
	}
	return problems
}

func lintLoadErrors(pkg *gopackages.Package, overlay bool) []error {
	var problems []error
	if len(pkg.Errors) == 0 && (pkg.TypesInfo == nil || pkg.Fset == nil) {
		problems = append(problems, fmt.Errorf("grail lint: no type information for %s", pkg.PkgPath))
	}
	for _, problem := range pkg.Errors {
		// An unsaved editor buffer may be incomplete. On disk a broken
		// package must never look like a successful typed lint run.
		if !overlay || len(pkg.Syntax) == 0 {
			problems = append(problems, problem)
		}
	}

	return problems
}

func canonicalPath(name string) string {
	if dir, err := filepath.EvalSymlinks(filepath.Dir(name)); err == nil {
		return filepath.Join(dir, filepath.Base(name))
	}
	return name
}
