package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/mbriggs/grail/internal/lint"
)

// lintStyles compares stylesheets with the whole application that each belongs to, even if
// only one file was named.
func lintStyles(sheets []string) error {
	apps := map[string]*lint.Styles{}
	var problems []error
	for _, name := range sheets {
		if installedSheet(name) {
			continue
		}
		file, err := filepath.Abs(name)
		if err != nil {
			return err
		}
		root := applicationRoot(filepath.Dir(file))
		if root == "" {
			continue
		}
		if apps[root] == nil {
			if apps[root], err = readStyleUses(root); err != nil {
				return err
			}
		}
		data, err := os.ReadFile(name) // #nosec G304 -- The caller names the files to check.
		if err != nil {
			return err
		}
		for _, p := range apps[root].Check(data) {
			problems = append(problems, fmt.Errorf("%s:%d:%d: %s", name, p.Line, p.Column, p.Message))
		}
	}
	return errors.Join(problems...)
}

// installedSheet reports a copy of somebody else's stylesheet. Grail refuses to update Lexxy
// over a changed file, so an application can't put a comment in it either.
func installedSheet(name string) bool {
	path := filepath.ToSlash(name)
	base := filepath.Base(name)
	return strings.Contains(path, "/testdata/") || strings.Contains(path, "/vendor/") || strings.HasSuffix(base, ".min.css") ||
		base == "lexxy-content.css" || base == "lexxy-editor.css" || base == "lexxy-variables.css"
}

func applicationRoot(dir string) string {
	for {
		for _, name := range []string{"grail.json", "go.mod"} {
			if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
				return dir
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// addLexxyClasses reads Grail's copy of the editor's stylesheets. An application may have
// its own styles instead, and the script is minified. The sheet for content also has common
// words, such as comment, for the colors of code. Those could hide an application's own.
func addLexxyClasses(uses *lint.Styles) error {
	for name, counts := range map[string]func(string) bool{
		"lexxy/lexxy-editor.css":  func(string) bool { return true },
		"lexxy/lexxy-content.css": func(class string) bool { return strings.ContainsAny(class, "-_") },
	} {
		data, err := lexxyFiles.ReadFile(name)
		if err != nil {
			return err
		}
		uses.AddClasses(data, counts)
	}
	return nil
}

func readStyleUses(dir string) (_ *lint.Styles, result error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer closeResource(root, &result)
	uses := new(lint.Styles)
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if name == "." {
				return nil
			}
			switch entry.Name() {
			case "node_modules", "testdata", "tmp":
				return fs.SkipDir
			}
			_, modErr := root.Stat(filepath.Join(filepath.FromSlash(name), "go.mod"))
			if strings.HasPrefix(entry.Name(), ".") || modErr == nil {
				return fs.SkipDir // Another module is an application of its own.
			}
			return nil
		}
		if entry.Name() == "lexxy.min.js" {
			return addLexxyClasses(uses)
		}
		ext := filepath.Ext(name)
		vendored := strings.Contains("/"+name, "/vendor/")
		switch ext {
		case ".css":
		case ".go", ".grail", ".html", ".js", ".mjs", ".svg":
			if vendored || strings.HasSuffix(name, "_test.go") {
				return nil
			}
		default:
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		data, readErr := root.ReadFile(filepath.FromSlash(name))
		if readErr == nil {
			uses.Add(name, data)
		}
		return readErr
	})
	return uses, err
}
