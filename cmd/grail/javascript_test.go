package main

import (
	"bytes"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"strings"
	"testing"
)

func javascriptApp(t *testing.T) (cli, *os.Root) {
	t.Helper()
	app := cli{dir: t.TempDir()}
	root := sourceRoot(t, app.dir)
	if err := writeGoMod(root, "example.org/shop", "../.."); err != nil {
		t.Fatal(err)
	}
	if err := writeSkeleton(root, resource{Module: "example.org/shop", SQLite: true}); err != nil {
		t.Fatal(err)
	}
	return app, root
}

func javascriptFile(t *testing.T, root *os.Root, path string) string {
	t.Helper()
	data, err := root.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

const (
	layoutPath = "web/views/layouts/application.html.grail"
	routesPath = "web/routes.go"
)

func TestJavascriptGeneration(t *testing.T) {
	t.Parallel()
	app, root := javascriptApp(t)
	run := func() error { return app.run(t.Context(), []string{"g", "javascript"}) }
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if got := javascriptFile(t, root, layoutPath); strings.Count(got, "\n\t"+javascriptPlace+"\n\t"+importmapTag+"\n") != 1 {
		t.Fatal(got)
	}
	if got := javascriptFile(t, root, routesPath); strings.Count(got, `web.ScriptPolicy{Scripts: []string{"/assets/"}, Importmap: app.Importmap}`) != 1 || strings.Count(got, "web.NewImportmap(assets, pins)") != 1 {
		t.Fatal(got)
	}
	// Running it again keeps the developer's edits and adds nothing.
	const edited = "import {Turbo} from \"./turbo.min.js\"\nTurbo.session.drive = true\n"
	if err := root.WriteFile(applicationJS, []byte(edited), 0600); err != nil {
		t.Fatal(err)
	}
	layout, routes := javascriptFile(t, root, layoutPath), javascriptFile(t, root, routesPath)
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if javascriptFile(t, root, applicationJS) != edited || javascriptFile(t, root, layoutPath) != layout || javascriptFile(t, root, routesPath) != routes {
		t.Fatal("second run changed the application")
	}
	// Replacing the bundle is the developer's decision.
	bundle := javascriptFile(t, root, turboAsset)
	if err := root.WriteFile(turboAsset, []byte("another version"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(); err == nil || !strings.Contains(err.Error(), "delete web/assets/turbo.min.js") {
		t.Fatal(err)
	}
	for _, path := range []string{turboAsset, "web/assets/turbo.LICENSE.txt"} {
		if err := root.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := run(); err != nil || javascriptFile(t, root, turboAsset) != bundle || javascriptFile(t, root, applicationJS) != edited {
		t.Fatal("bundle was not replaced alone", err)
	}
}

// Leave customized files alone, and write nothing when the source is invalid.
func TestJavascriptCustomizedApp(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ name, path, from, to string }{
		{"layout", layoutPath, `StylesheetLinkTag("app.css")`, `StylesheetLinkTag("app.css", media: "all")`},
		{"policy", routesPath, "web.ScriptPolicy{}", `web.ScriptPolicy{Scripts: []string{"/scripts/"}}`},
		{"layout without a head", layoutPath, `{{ StylesheetLinkTag("app.css") }}`, `<link rel="stylesheet" href="/assets/app.css">`},
		{"removed policy", routesPath, ", Scripts: &web.ScriptPolicy{}", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			app, root := javascriptApp(t)
			src := javascriptFile(t, root, test.path)
			custom := strings.Replace(src, test.from, test.to, 1)
			if custom == src {
				t.Fatal("fixture did not change", src)
			}
			if err := root.WriteFile(test.path, []byte(custom), 0600); err != nil {
				t.Fatal(err)
			}
			if err := app.javascript(nil); err != nil {
				t.Fatal(err)
			}
			if got := javascriptFile(t, root, test.path); got != custom {
				t.Fatal("changed customized source", got)
			}
			// A layout that needs a map the routes never set would break every page.
			if strings.Contains(javascriptFile(t, root, layoutPath), importmapTag) || strings.Contains(javascriptFile(t, root, routesPath), "NewImportmap") {
				t.Fatal("wired one file without the other")
			}
			if _, manual, err := wirePages(root, javascriptPages); err != nil || len(manual) != 2 {
				t.Fatal("manual steps", manual, err)
			}
			javascriptFile(t, root, turboAsset)
		})
	}
	t.Run("commented policy", func(t *testing.T) {
		t.Parallel()
		app, root := javascriptApp(t)
		src := javascriptFile(t, root, routesPath)
		custom := strings.Replace(src, "web.ScriptPolicy{}", "web.ScriptPolicy{\n\t\t// No scripts yet.\n\t}", 1)
		if err := root.WriteFile(routesPath, []byte(custom), 0600); err != nil {
			t.Fatal(err)
		}
		if err := app.javascript(nil); err != nil {
			t.Fatal(err)
		}
		got := javascriptFile(t, root, routesPath)
		if _, err := parser.ParseFile(token.NewFileSet(), routesPath, got, 0); err != nil || !strings.Contains(got, `"/assets/"`) || !strings.Contains(got, "// No scripts yet.") {
			t.Fatal(err, got)
		}
	})
	t.Run("own script", func(t *testing.T) {
		t.Parallel()
		app, root := javascriptApp(t)
		const own = "console.log('shop')\n"
		if err := root.WriteFile(applicationJS, []byte(own), 0600); err != nil {
			t.Fatal(err)
		}
		_, notes, err := javascriptPlan(root)
		if err != nil || len(notes) != 1 || !strings.Contains(notes[0], "Turbo.session.drive = false") {
			t.Fatal(notes, err)
		}
		if err := app.javascript(nil); err != nil || javascriptFile(t, root, applicationJS) != own {
			t.Fatal("changed the developer's script", err)
		}
	})
	t.Run("missing layout", func(t *testing.T) {
		t.Parallel()
		app, root := javascriptApp(t)
		if err := root.Remove(layoutPath); err != nil {
			t.Fatal(err)
		}
		if err := app.javascript(nil); err != nil {
			t.Fatal(err)
		}
		javascriptFile(t, root, turboAsset)
	})
	t.Run("concurrent edit", func(t *testing.T) {
		t.Parallel()
		_, root := javascriptApp(t)
		layout := []byte(javascriptFile(t, root, layoutPath))
		err := writeScaffold(root, "", map[string][]byte{turboAsset: []byte("bundle")}, scaffoldUpdate{edits: []sourceEdit{
			{path: layoutPath, before: layout, after: []byte("changed")},
			{path: routesPath, before: []byte("stale"), after: []byte("changed")},
		}})
		if err == nil || javascriptFile(t, root, layoutPath) != string(layout) {
			t.Fatal("layout was not restored", err)
		}
		if _, err := root.Stat(turboAsset); !os.IsNotExist(err) {
			t.Fatal("left the bundle behind", err)
		}
	})
	t.Run("invalid routes", func(t *testing.T) {
		t.Parallel()
		app, root := javascriptApp(t)
		if err := root.WriteFile(routesPath, []byte("package web\nfunc {"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := app.javascript(nil); err == nil {
			t.Fatal("accepted invalid routes")
		}
		if _, err := root.Stat(turboAsset); !os.IsNotExist(err) {
			t.Fatal("left files behind", err)
		}
		if strings.Contains(javascriptFile(t, root, layoutPath), "<script") {
			t.Fatal("left the layout changed")
		}
	})
}

// wasInstalled gives the app what earlier versions of the generator wrote.
func wasInstalled(t *testing.T, root *os.Root, script string) {
	t.Helper()
	for path, edit := range map[string][2]string{
		layoutPath: {javascriptPlace, stylesheetTag + "\n\t" + javascriptTag},
		routesPath: {"web.ScriptPolicy{}", `web.ScriptPolicy{Scripts: []string{"/assets/"}}`},
	} {
		src := strings.Replace(javascriptFile(t, root, path), edit[0], edit[1], 1)
		src = strings.Replace(src, "/assets/{name...}", "/assets/{name}", 1)
		if err := root.WriteFile(path, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := root.WriteFile(applicationJS, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestJavascriptUpgrade(t *testing.T) {
	t.Parallel()
	previous, err := javascriptFiles.ReadFile("javascript/application.v1.js")
	if err != nil {
		t.Fatal(err)
	}
	current, err := javascriptFiles.ReadFile("javascript/application.js")
	if err != nil {
		t.Fatal(err)
	}
	const edited = "import {Turbo} from \"./turbo.min.js\"\nTurbo.session.drive = false\nconsole.log('shop')\n"
	for _, test := range []struct{ name, before, after string }{
		{"untouched", string(previous), string(current)},
		{"edited", edited, edited},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			app, root := javascriptApp(t)
			wasInstalled(t, root, test.before)
			for range 2 {
				if err := app.javascript(nil); err != nil {
					t.Fatal(err)
				}
				layout, routes := javascriptFile(t, root, layoutPath), javascriptFile(t, root, routesPath)
				if strings.Contains(layout, "application.js") || strings.Count(layout, importmapTag) != 1 {
					t.Fatal(layout)
				}
				if strings.Count(routes, "Importmap: app.Importmap") != 1 || !strings.Contains(routes, "GET /assets/{name...}") {
					t.Fatal(routes)
				}
				if got := javascriptFile(t, root, applicationJS); got != test.after {
					t.Fatal(got)
				}
			}
		})
	}
	// Bare imports need the map, so an unwired page keeps its working script.
	app, root := javascriptApp(t)
	wasInstalled(t, root, string(previous))
	layout := strings.Replace(javascriptFile(t, root, layoutPath), javascriptTag, `<script defer type="module" src="/assets/application.js"></script>`, 1)
	if err := root.WriteFile(layoutPath, []byte(layout), 0600); err != nil {
		t.Fatal(err)
	}
	if err := app.javascript(nil); err != nil || javascriptFile(t, root, applicationJS) != string(previous) || javascriptFile(t, root, layoutPath) != layout {
		t.Fatal("broke a customized app", err)
	}
}

func TestStimulusGeneration(t *testing.T) {
	t.Parallel()
	app, root := javascriptApp(t)
	run := func(args ...string) error {
		return app.run(t.Context(), append([]string{"generate", "stimulus"}, args...))
	}
	if err := run("menu"); err == nil || !strings.Contains(err.Error(), "generate javascript first") {
		t.Fatal(err)
	}
	if err := app.javascript(nil); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][2]string{
		"menu":            {"menu", "menu"},
		"admin/line-item": {"admin/line_item", "admin--line-item"},
		"cart_controller": {"cart", "cart"},
	} {
		if err := run(name); err != nil {
			t.Fatal(err)
		}
		if got := javascriptFile(t, root, "web/assets/controllers/"+want[0]+"_controller.js"); !strings.Contains(got, `data-controller="`+want[1]+`"`) {
			t.Error(got)
		}
	}
	for _, args := range [][]string{{}, {"a", "b"}, {"menu"}, {"../x"}, {"/x"}, {"Menu"}, {"a//b"}, {"a__b"}, {"x\"y"}} {
		if err := run(args...); err == nil {
			t.Error("accepted", args)
		}
	}
}

// A comment about the import map is not an import map.
func TestJavascriptPartialWiring(t *testing.T) {
	t.Parallel()
	previous, err := javascriptFiles.ReadFile("javascript/application.v1.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, path, from, to string
		upgraded             bool
	}{
		{"commented route", routesPath, "func Routes(", "// TODO: app.Importmap = web.NewImportmap(assets, pins)\nfunc Routes(", true},
		{"commented tag", layoutPath, "<title>", "<!-- TODO: {{ ImportmapTags() }} -->\n\t<title>", true},
		{"unused map", routesPath, "app.Assets = assets\n", "app.Assets = assets\n\tif _, err := web.NewImportmap(assets, nil); err != nil {\n\t\treturn nil, err\n\t}\n", false},
		{"map built elsewhere", routesPath, `Scripts: []string{"/assets/"}`, `Scripts: []string{"/assets/"}, Importmap: shared`, false},
		{"second layout", "web/views/layouts/products.html.grail", "", "<!doctype html>\n" + javascriptTag + "\n{{ data }}\n", false},
		{"commented stylesheet", layoutPath, stylesheetTag + "\n\t" + javascriptTag, "<!-- " + stylesheetTag + " -->", false},
		{"own importmap.go", importmapSource, "", "package web\n\n// This application keeps its pins elsewhere.\n", false},
		{"own pins", "web/pins.go", "", "package web\n\nvar pins = 3\n", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			app, root := javascriptApp(t)
			wasInstalled(t, root, string(previous))
			src := test.to
			if test.from != "" {
				before := javascriptFile(t, root, test.path)
				if src = strings.Replace(before, test.from, test.to, 1); src == before {
					t.Fatal("fixture did not change")
				}
			}
			if err := root.WriteFile(test.path, []byte(src), 0600); err != nil {
				t.Fatal(err)
			}
			layout, routes := javascriptFile(t, root, layoutPath), javascriptFile(t, root, routesPath)
			if err := app.javascript(nil); err != nil {
				t.Fatal(err)
			}
			afterLayout, afterRoutes, script := javascriptFile(t, root, layoutPath), javascriptFile(t, root, routesPath), javascriptFile(t, root, applicationJS)
			if test.name == "second layout" {
				// The main page moves on. The other still needs the old script.
				if !strings.Contains(afterLayout, importmapTag) || script != string(previous) {
					t.Fatal("broke the second layout", afterLayout, script)
				}
				return
			}
			if !test.upgraded {
				if afterLayout != layout || afterRoutes != routes || script != string(previous) {
					t.Fatal("changed a working app that needs manual steps")
				}
				if _, err := root.Stat(importmapSource); test.name == "own pins" && !os.IsNotExist(err) {
					t.Fatal("declared pins twice", err)
				}
				return
			}
			if strings.Contains(afterLayout, javascriptTag) || !strings.Contains(afterRoutes, "app.Importmap, err = web.NewImportmap(assets, pins)") || script == string(previous) {
				t.Fatal("left the app half upgraded", afterLayout, afterRoutes)
			}
		})
	}
}

// Campfire is where these files get their large application. It has no import map.
func TestJavascriptMatchesCampfire(t *testing.T) {
	t.Parallel()
	campfire := os.DirFS("../../examples/campfire/web/assets")
	for _, name := range []string{"turbo.min.js", "live.js"} {
		want, err := fs.ReadFile(campfire, name)
		if err != nil {
			t.Fatal(err)
		}
		got, err := javascriptFiles.ReadFile("javascript/" + name)
		if err != nil {
			t.Fatal(err)
		}
		got = bytes.Replace(got, []byte(`from "@hotwired/turbo-rails"`), []byte(`from "./frames.js"`), 1)
		if !bytes.Equal(got, want) {
			t.Errorf("generated applications and Campfire need the same %s", name)
		}
	}
}
