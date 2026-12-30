package main

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"go/format"
	"os"
	"slices"
)

//go:embed browser
var browserFiles embed.FS

const browserLauncher = "bin/browser"

// browser installs Playwright tests that run against the real web and worker. Every file
// belongs to the application.
func (c cli) browser(ctx context.Context, _ string, args []string) (result error) {
	lite := slices.Equal(args, []string{"--sqlite"})
	if len(args) > 0 && !lite {
		return errors.New("usage: grail generate browser [--sqlite]")
	}
	if err := c.checkBootDatabase(lite); err != nil {
		return err
	}
	root, err := os.OpenRoot(c.path("."))
	if err != nil {
		return err
	}
	defer closeResource(root, &result)
	files, err := c.browserPlan(root, lite)
	if err != nil {
		return err
	}
	for path := range files {
		if _, statErr := root.Lstat(path); !os.IsNotExist(statErr) {
			return errors.Join(fmt.Errorf("refusing to overwrite %s", path), statErr)
		}
	}
	tidy := func() error { return c.tidyModule(ctx, c.path(".")) }
	if err := writeScaffold(root, "", files, scaffoldUpdate{tidy: tidy}); err != nil {
		return err
	}
	if err := root.Chmod(browserLauncher, 0755); err != nil {
		return err
	}
	c.say("Install Playwright, then run the tests with bin/browser.\n  npm --prefix browser install\n  npm --prefix browser exec playwright install chromium")
	return nil
}

func (c cli) browserPlan(root *os.Root, lite bool) (map[string][]byte, error) {
	files := map[string][]byte{}
	for path, name := range map[string]string{
		browserLauncher: "run", "browser/.gitignore": "gitignore", "browser/package.json": "package.json",
		"browser/playwright.config.ts": "playwright.config.ts", "browser/app.ts": "app.ts",
	} {
		data, err := browserFiles.ReadFile("browser/" + name)
		if err != nil {
			return nil, err
		}
		files[path] = data
	}
	module, err := c.applicationModule()
	if err != nil {
		return nil, err
	}
	app := struct {
		resource
		Worker bool
	}{resource{Module: module, SQLite: lite}, exists(root, workerMain)}
	if exists(root, "web/controllers/sessions_controller.go") {
		if app.resource, err = c.authenticationResource(lite); err != nil {
			return nil, err
		}
	}
	var test, spec bytes.Buffer
	if err = errors.Join(templates.ExecuteTemplate(&test, "browser_test.tmpl", app), templates.ExecuteTemplate(&spec, "browser_spec.tmpl", app)); err != nil {
		return nil, err
	}
	files["browser/start.spec.ts"] = spec.Bytes()
	files["browser/browser_test.go"], err = format.Source(test.Bytes())
	return files, err
}

func exists(root *os.Root, path string) bool {
	_, err := root.Stat(path)
	return err == nil
}
