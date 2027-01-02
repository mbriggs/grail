package main

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web"
)

func TestLexxyGeneration(t *testing.T) {
	t.Parallel()
	app, root := javascriptApp(t)
	run := func(args ...string) error {
		return app.run(t.Context(), append([]string{"generate", "lexxy"}, args...))
	}
	// An application may keep its import map elsewhere. It gets the editor alone.
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Stat(richTextController); !os.IsNotExist(err) {
		t.Fatal("wrote a controller that nothing loads", err)
	}
	javascriptFile(t, root, "web/assets/lexxy.min.js")
	if err := app.javascript(nil); err != nil {
		t.Fatal(err)
	}
	layout, routes, pins := javascriptFile(t, root, layoutPath), javascriptFile(t, root, routesPath), javascriptFile(t, root, importmapSource)
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if javascriptFile(t, root, layoutPath) != layout || javascriptFile(t, root, routesPath) != routes || javascriptFile(t, root, importmapSource) != pins {
		t.Error("loaded the editor on every page")
	}
	javascriptFile(t, root, richTextController)
	const script, styles = "web/assets/lexxy.min.js", "web/assets/lexxy-content.css"
	bundle := javascriptFile(t, root, script)
	if err := run(); err != nil {
		t.Fatal("second run", err)
	}
	if err := root.WriteFile(richTextController, []byte("// mine"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil || javascriptFile(t, root, richTextController) != "// mine" {
		t.Error("touched the application's controller", err)
	}
	if err := run("--force"); err == nil {
		t.Error("accepted an argument")
	}

	// A changed file is kept, and nothing else is written beside it.
	if err := root.Remove(script); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile(styles, []byte("/* mine */"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(); err == nil || !strings.Contains(err.Error(), styles+" differs") {
		t.Fatal(err)
	}
	if _, err := root.Stat(script); !os.IsNotExist(err) || javascriptFile(t, root, styles) != "/* mine */" {
		t.Fatal("replaced part of an edited editor", err)
	}
	if err := root.Remove(styles); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil || javascriptFile(t, root, script) != bundle {
		t.Fatal("did not install again", err)
	}
}

// Campfire is where the editor gets its daily use.
func TestLexxyMatchesCampfire(t *testing.T) {
	t.Parallel()
	campfire := os.DirFS("../../examples/campfire")
	names, err := fs.Glob(lexxyFiles, "lexxy/*.*")
	if err != nil || len(names) != 5 {
		t.Fatal(names, err)
	}
	for _, name := range names {
		theirs := strings.Replace(name, "lexxy/", "web/assets/", 1)
		if strings.HasSuffix(name, "LICENSE.txt") {
			theirs = "LEXXY-LICENSE"
		}
		want, err := fs.ReadFile(campfire, theirs)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := lexxyFiles.ReadFile(name); err != nil || string(got) != string(want) {
			t.Errorf("generated applications and Campfire need the same %s: %v", name, err)
		}
	}
}

const editorPage = `<!doctype html><title>Letter</title>
{{ ImportmapTags() }}
{{ StylesheetLinkTag("lexxy-editor.css") }}
{{ StylesheetLinkTag("lexxy-content.css") }}
<form><lexxy-editor name="body" value="{{ data }}"></lexxy-editor></form>`

// The field holds HTML that the editor would write differently.
const fieldPage = `<!doctype html><title>Letter</title>
{{ ImportmapTags() }}
{{ StylesheetLinkTag("lexxy-editor.css") }}
<form>
<label for="body">Your letter</label>
<textarea id="body" name="body" required aria-describedby="hint" data-controller="rich-text">{{ data }}</textarea>
<p id="hint">Be kind.</p>
<label for="plain">Note</label><textarea id="plain" name="plain" data-controller="rich-text" data-rich-text-options-value='{"tables":true}'></textarea>
<button>Send</button> <button type="reset">Start again</button>
</form>`

// The script's plain address has to work under an application's own policy, and
// a page must not download the editor before it asks.
func TestBrowsersLexxy(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	t.Parallel()
	app, root := javascriptApp(t)
	for _, name := range []string{"javascript", "lexxy"} {
		if err := app.run(t.Context(), []string{"generate", name}); err != nil {
			t.Fatal(err)
		}
	}
	assets, err := web.LoadAssets(root.FS(), "web/assets")
	if err != nil {
		t.Fatal(err)
	}
	imports, err := web.NewImportmap(assets, web.Pins{"application": "application.js", "live": "live.js", "@hotwired/turbo-rails": "turbo.min.js",
		"@hotwired/stimulus": "stimulus.min.js", "@hotwired/stimulus-loading": "stimulus-loading.js", "controllers": "controllers/"})
	if err != nil {
		t.Fatal(err)
	}
	public := http.NewServeMux()
	public.Handle("GET /assets/{name...}", assets)
	mux := http.NewServeMux()
	letter := web.Page("letters/show", func(*web.Controller, context.Context) (string, error) {
		return `<p>One</p><action-text-attachment sgid="12" content-type="application/vnd.shop.photo" content="<b>Photo 12</b>"></action-text-attachment>`, nil
	})
	field := web.Page("letters/field", func(*web.Controller, context.Context) (string, error) {
		return `<div class="old"><p>Dear <b>Ada</b></p></div>`, nil
	})
	views, err := web.LoadViews(os.DirFS(writeEditorPage(t)), letter, field)
	if err != nil {
		t.Fatal(err)
	}
	controller := web.Controller{Views: views, Importmap: imports, Assets: assets}
	web.NewRoutes(mux).Resource("letter", web.BindActions(controller, web.Methods[*web.Controller]{Show: letter.Run}))
	web.NewRoutes(mux).Resource("field", web.BindActions(controller, web.Methods[*web.Controller]{Show: field.Run}))
	handler, err := web.App{Public: public, Scripts: &web.ScriptPolicy{Scripts: []string{"/assets/"}, Importmap: imports}}.Handler(mux)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	for script, path := range map[string]string{"testdata/lexxy.mjs": "/letter", "testdata/rich_text.mjs": "/field"} {
		if out, err := testcases.Node(ctx, script, server.URL+path).CombinedOutput(); err != nil {
			t.Errorf("%s: %v: %s", script, err, out)
		}
	}
}

func writeEditorPage(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(dir+"/letters", 0700); err != nil {
		t.Fatal(err)
	}
	for name, page := range map[string]string{"show": editorPage, "field": fieldPage} {
		if err := os.WriteFile(dir+"/letters/"+name+".html.grail", []byte(page), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}
