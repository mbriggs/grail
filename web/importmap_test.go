package web_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/v2"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web"
)

func scriptAssets(t *testing.T, files map[string]string) *web.Assets {
	t.Helper()
	source := fstest.MapFS{}
	for name, body := range files {
		source["assets/"+name] = &fstest.MapFile{Data: []byte(body)}
	}
	assets, err := web.LoadAssets(source, "assets")
	if err != nil {
		t.Fatal(err)
	}
	return assets
}

type scriptController struct{ web.Controller }

const scriptView web.View[*scriptController, struct{}] = "page"

func (c *scriptController) Show(context.Context) (web.Response, error) {
	return web.Render(c, scriptView, struct{}{}, 200), nil
}

func scriptApp(t *testing.T, assets *web.Assets, imports *web.Importmap, source string) http.Handler {
	t.Helper()
	views, err := web.LoadViews(fstest.MapFS{"page.html.grail": {Data: []byte(source)}}, scriptView)
	if err != nil {
		t.Fatal(err)
	}
	public := http.NewServeMux()
	public.Handle("GET /assets/{name...}", assets)
	mux := http.NewServeMux()
	web.NewRoutes(mux).Resource("page", web.BindActions(scriptController{web.Controller{Views: views, Importmap: imports}}, web.Methods[*scriptController]{Show: (*scriptController).Show}))
	handler, err := web.App{Public: public, Scripts: &web.ScriptPolicy{Scripts: []string{"/assets/"}, Importmap: imports}}.Handler(mux)
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func TestImportmap(t *testing.T) {
	t.Parallel()
	assets := scriptAssets(t, map[string]string{
		"application.js": "a", "vendor/tool.min.js": "b", "controllers/index.js": "c", "controllers/admin/menu_controller.js": "d", "</script><b>.js": "e", "part#one.js": "g", "app.css": "f",
	})
	pins := web.Pins{"application": "application.js", "tool": "vendor/tool.min.js", "controllers": "controllers/", "cdn": "https://cdn.example/x.js"}
	imports, err := web.NewImportmap(assets, pins)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	scriptApp(t, assets, imports, "{{ ImportmapTags() }}").ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "http://shop.example/page", nil))
	page := w.Body.String()
	inline := regexp.MustCompile(`(?s)^<script type="importmap">(.*?)</script>\n`).FindStringSubmatch(page)
	if w.Code != 200 || inline == nil {
		t.Fatal(w.Code, page)
	}
	var got struct {
		Imports map[string]string `json:"imports"`
	}
	if err := json.Unmarshal([]byte(inline[1]), &got); err != nil {
		t.Fatal(err)
	}
	for name, file := range map[string]string{
		"application": "application.js", "tool": "vendor/tool.min.js", "controllers": "controllers/index.js", "controllers/index": "controllers/index.js",
		"/assets/part%23one.js":             "part#one.js",
		"controllers/admin/menu_controller": "controllers/admin/menu_controller.js", "/assets/vendor/tool.min.js": "vendor/tool.min.js",
	} {
		want, err := assets.Path(file)
		if err != nil || got.Imports[name] != want {
			t.Errorf("%s: %q, want %q %v", name, got.Imports[name], want, err)
		}
	}
	if got.Imports["cdn"] != "https://cdn.example/x.js" || got.Imports["/assets/app.css"] != "" || len(got.Imports) != 12 {
		t.Error(got.Imports)
	}
	sum := sha256.Sum256([]byte(inline[1]))
	policy := w.Header().Get("Content-Security-Policy")
	if want := "script-src shop.example/assets/ 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "';"; !strings.Contains(policy, want) || strings.Contains(policy, "unsafe") {
		t.Error(policy, want)
	}
	entry, _ := assets.Path("application.js")
	if !strings.HasSuffix(page, "\n<script type=\"module\" src=\""+entry+"\"></script>") || strings.Count(page, `rel="modulepreload"`) != 3 || strings.Contains(page, `href="https://cdn`) {
		t.Error(page)
	}
}

func TestImportmapRejected(t *testing.T) {
	t.Parallel()
	assets := scriptAssets(t, map[string]string{"a.js": "a", "lib/a.js": "b", "menu/index.js": "c"})
	for name, pins := range map[string]web.Pins{
		"missing":   {"a": "b.js"},
		"path":      {"/a": "a.js"},
		"relative":  {"./a": "a.js"},
		"empty":     {"": "a.js"},
		"directory": {"a/": "a.js"},
		"insecure":  {"a": "http://cdn.example/a.js"},
		"conflict":  {"x": "lib/", "x/a": "a.js"},
		"typo":      {"x": "lob/"},
		"no host":   {"x": "https://"},
		"bad host":  {"x": "https:///a.js"},
		"remote":    {"x": "https://cdn.example/lib/"},
		"index":     {"x": "menu/", "x/index": "a.js"},
		"folder":    {"menu": "menu/", "menu/index": "a.js"},
	} {
		if _, err := web.NewImportmap(assets, pins); err == nil {
			t.Error("accepted", name)
		}
	}
	imports, err := web.NewImportmap(assets, web.Pins{"a": "a.js"})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		imports *web.Importmap
		source  string
		status  int
	}{{nil, `{{ ImportmapTags() }}`, 500}, {imports, `{{ ImportmapTags() }}`, 500}, {imports, `{{ ImportmapTags("a") }}`, 200}, {imports, `{{ ImportmapTags("a", "b") }}`, 500}} {
		w := httptest.NewRecorder()
		scriptApp(t, assets, test.imports, test.source).ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "http://shop.example/page", nil))
		if w.Code != test.status {
			t.Error(test.source, w.Code)
		}
	}
}

// grail:cross checks the policy, the map and Stimulus in all three engines.
func TestBrowserImportmap(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	t.Parallel()
	files := map[string]string{
		"application.js": `import {shared} from "./shared.js"
import "controllers"
window.started = (window.started || 0) + 1
window.shared = shared`,
		"shared.js": `import {shared as pinned} from "shared"
export const shared = {}
window.loaded = (window.loaded || 0) + 1
queueMicrotask(() => { window.same = pinned === shared })`,
		"controllers/admin_controller/menu_controller.js": `import {Controller} from "@hotwired/stimulus"
export default class extends Controller { connect() { this.element.textContent = "menu" } }`,
		"controllers/admin/line_item_controller.js": `import {Controller} from "@hotwired/stimulus"
export default class extends Controller {
  static targets = ["name"]
  static values = {limit: Number, tags: Array}
  greet() { this.nameTarget.textContent = this.limitValue + this.tagsValue[0] }
}`,
	}
	for _, name := range []string{"stimulus.min.js", "stimulus-loading.js", "controllers/application.js", "controllers/index.js"} {
		body, err := readJavascript(name)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = body
	}
	assets := scriptAssets(t, files)
	imports, err := web.NewImportmap(assets, web.Pins{"application": "application.js", "shared": "shared.js", "@hotwired/stimulus": "stimulus.min.js", "@hotwired/stimulus-loading": "stimulus-loading.js", "controllers": "controllers/"})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(scriptApp(t, assets, imports, `<!doctype html><title>x</title>{{ ImportmapTags() }}
<script>window.injected = true</script>
{% ContentTag("div", data: {controller: "admin--line-item", admin__line_item_limit_value: 3, admin__line_item_tags_value: ["<a>"]}) do %}
<button data-action="admin--line-item#greet">Go</button><b data-admin--line-item-target="name"></b>{% end %}<i data-controller="admin-controller--menu"></i>`))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if out, err := testcases.Node(ctx, "testdata/importmap.mjs", server.URL+"/page").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

// Test the files a generated application receives.
func readJavascript(name string) (string, error) {
	data, err := fs.ReadFile(os.DirFS("../cmd/grail/javascript"), name)
	return string(data), err
}

func TestMissingAssets(t *testing.T) {
	t.Parallel()
	if _, err := web.NewImportmap(nil, web.Pins{}); err == nil {
		t.Error("accepted missing assets")
	}
	if _, err := (web.App{Scripts: &web.ScriptPolicy{Importmap: &web.Importmap{}}}).Handler(http.NewServeMux()); err == nil {
		t.Error("accepted an import map that was never built")
	}
}
