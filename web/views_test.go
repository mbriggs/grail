package web_test

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/helper"
	"github.com/mbriggs/grail/web"
)

type catalogHelper struct{}
type catalogController struct {
	web.Controller
	catalogHelper
	wait func()
}

const itemCard web.View[catalogHelper, string] = "catalog/_card.html.grail"

func (c *catalogController) Card(data string) (template.HTML, error) {
	return itemCard.Render(c, c.catalogHelper, data)
}
func (c *catalogController) Show(ctx context.Context) (string, error) {
	c.wait()
	return "A&B", ctx.Err()
}
func (c *catalogController) New(context.Context) (string, error) {
	return "", errors.New("must not run New on rejection")
}
func catalogFiles(v string) fstest.MapFS {
	return fstest.MapFS{
		"catalog/show.html.grail":        {Data: []byte(v + `{% render "card", data %}{{ view.Card(data) }}`)},
		"catalog/new.html.grail":         {Data: []byte(`<form>{{ data }}</form>`)},
		"catalog/_card.html.grail":       {Data: []byte(v + `<b>{{ data }}</b>`)},
		"layouts/application.html.grail": {Data: []byte(v + `<main>{{ data }}</main>`)},
	}
}
func TestPageSnapshot(t *testing.T) {
	show := web.Page("catalog/show", (*catalogController).Show)
	views, err := web.LoadViews(catalogFiles("a"), show, itemCard)
	if err != nil {
		t.Fatal(err)
	}
	entered, resume := make(chan struct{}), make(chan struct{})
	var c catalogController
	c.Views = views
	c.wait = func() { close(entered); <-resume }
	handler := web.Action(c, show.Run)
	serve := func(h http.Handler) string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
		return w.Body.String()
	}
	result := make(chan string, 1)
	go func() { result <- serve(handler) }()
	select {
	case <-entered:
	case body := <-result:
		t.Fatalf("missed action: %s", body)
	}
	err = views.Reload(catalogFiles("b"))
	close(resume)
	if err != nil {
		t.Fatal(err)
	}
	c.wait = func() {}
	for _, tc := range []struct{ version, got string }{{"a", <-result}, {"b", serve(web.Action(c, show.Run))}} {
		v := tc.version
		want := v + "<main>" + v + strings.Repeat(v+"<b>A&amp;B</b>", 2) + "</main>"
		if tc.got != want {
			t.Fatalf("got %s want %s", tc.got, want)
		}
	}
}
func TestRenderContract(t *testing.T) {
	t.Run("localized page", func(t *testing.T) {
		files := fstest.MapFS{"catalog/new.fr.html.grail": {Data: []byte("nouveau")}}
		page := web.Page("catalog/new.fr", (*catalogController).New)
		if _, err := web.LoadViews(files, page); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("typed entry", func(t *testing.T) {
		const form web.View[*catalogController, string] = "catalog/new"
		if _, err := web.LoadViews(catalogFiles("a"), form, web.View[*catalogController, string]("catalog/new.html.grail")); err == nil || !strings.Contains(err.Error(), "duplicate binding") {
			t.Fatalf("logical and full names should share a binding, got %v", err)
		}
		views, err := web.LoadViews(catalogFiles("a"), form)
		if err != nil {
			t.Fatal(err)
		}
		var c catalogController
		c.Views = views
		w := httptest.NewRecorder()
		err = web.Dispatch(w, httptest.NewRequestWithContext(t.Context(), "POST", "/", nil), c, func(c *catalogController, _ context.Context) (web.Response, error) {
			return web.Render(c, form, "<bad>", 422), nil
		})
		if err != nil || w.Code != 422 || w.Header().Get("Content-Type") != "text/html; charset=utf-8" || w.Body.String() != "a<main><form>&lt;bad&gt;</form></main>" {
			t.Fatal(err, w)
		}
	})
	newPage := web.Page("catalog/new", (*catalogController).New)
	var c catalogController
	views, err := web.LoadViews(catalogFiles("a"), newPage)
	if err != nil {
		t.Fatal(err)
	}
	c.Views = views
	for _, tc := range []struct {
		data  any
		name  string
		valid bool
	}{
		{name: "catalog/new", data: "<bad>", valid: true}, {name: "catalog/missing", data: "a", valid: false}, {name: "catalog/new", data: 42, valid: false}, {name: "catalog/new", data: nil, valid: false},
	} {
		w := httptest.NewRecorder()
		w.Header().Set("Set-Cookie", "outer=1")
		err := web.Dispatch(w, httptest.NewRequestWithContext(t.Context(), "POST", "/", nil), c, func(c *catalogController, _ context.Context) (web.Response, error) {
			return func(w http.ResponseWriter) error {
				w.Header().Add("Set-Cookie", "notice=1")
				w.Header().Set("Location", "/private")
				return web.Render(c, web.View[*catalogController, any](tc.name+".html.grail"), tc.data, 422)(w)
			}, nil
		})
		if tc.valid {
			if err != nil || w.Code != 422 || w.Body.String() != "a<main><form>&lt;bad&gt;</form></main>" {
				t.Fatal(err, w)
			}
		} else {
			w.WriteHeader(500)
			if err == nil || w.Code != 500 || len(w.Header()) != 1 || strings.Join(w.Header().Values("Set-Cookie"), ",") != "outer=1" || w.Body.Len() != 0 {
				t.Fatal(err, w)
			}
		}
	}
	if err := web.Send(t.Context(), httptest.NewRecorder(), newPage.Render(&c, "", 422)); err == nil {
		t.Fatal("rendered outside dispatch")
	}
}

type articlePage struct{ web.ViewContent }

func TestStandaloneLayout(t *testing.T) {
	const page web.View[*articlePage, string] = "post.html.grail"
	files := fstest.MapFS{
		"post.html.grail":         {Data: []byte(`{{ view.Title(data) }}{% view.Append("footer") do %}<b>{{ data }}</b>{% end %}<p>{{ data }}</p>`)},
		"layouts/post.html.grail": {Data: []byte(`<title>{{ view.PageTitle() }}</title>{{ data }}{{ view.Section("footer") }}`)},
	}
	for _, name := range []string{"", ".", "layouts/../layouts/post", "layouts/missing"} {
		if _, err := web.LoadViews(files, page.WithLayout(name)); err == nil {
			t.Fatalf("accepted layout %q", name)
		}
	}
	set, err := web.LoadViews(files, page.WithLayout("post"))
	if err != nil {
		t.Fatal(err)
	}
	delete(files, "layouts/post.html.grail")
	if reloadErr := set.Reload(files); reloadErr == nil {
		t.Fatal("published page without required layout")
	}
	got, err := page.Render(set.Snapshot(), &articlePage{}, "A & B")
	if err != nil || got != `<title>A &amp; B</title><p>A &amp; B</p><b>A &amp; B</b>` {
		t.Fatal(got, err)
	}
}

func TestStandaloneControllerForms(t *testing.T) {
	var c web.Controller
	if c.CSRFToken() != "" || web.Token(nil) != "" {
		t.Fatal("unexpected request token")
	}
	if sub, err := c.Submission("/orders", "GET"); err != nil || sub.Hidden != "" {
		t.Fatal(sub, err)
	}
	if sub, err := c.Submission("/orders", "POST"); err == nil || sub.Hidden != "" {
		t.Fatal(sub, err)
	}
	if button, err := c.ButtonTo("Buy", "/orders", "POST"); err == nil || button != "" {
		t.Fatal(button, err)
	}
}

type ordersController struct{ web.Controller }

func (*ordersController) Receipt(context.Context) (int, error) { return 7, nil }

func TestSharedViewContracts(t *testing.T) {
	files := catalogFiles("")
	files["orders/receipt.html.grail"] = &fstest.MapFile{Data: []byte(`{% render "catalog/card", data %}`)}
	show := web.Page("catalog/show", (*catalogController).Show)
	receipt := web.Page("orders/receipt", (*ordersController).Receipt)
	set, err := web.LoadViews(files, show, receipt, itemCard)
	if err != nil {
		t.Fatal(err)
	}
	var catalog catalogController
	catalog.Views, catalog.wait = set, func() {}
	var orders ordersController
	orders.Views = set
	check := func() {
		t.Helper()
		for _, tc := range []struct {
			handler http.HandlerFunc
			want    string
		}{
			{web.Action(catalog, show.Run), "<main><b>A&amp;B</b><b>A&amp;B</b></main>"},
			{web.Action(orders, receipt.Run), "<main><b>7</b></main>"},
		} {
			w := httptest.NewRecorder()
			tc.handler(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
			if w.Code != 200 || w.Body.String() != tc.want {
				t.Fatalf("got %d %q, want %q", w.Code, w.Body, tc.want)
			}
		}
		got, err := itemCard.Render(set.Snapshot(), catalogHelper{}, "<guest>")
		if err != nil || got != "<b>&lt;guest&gt;</b>" {
			t.Fatalf("standalone card: %q, %v", got, err)
		}
	}
	check()
	// Each change works for the first controller. The other consumers
	// must still be checked before a new snapshot becomes visible.
	for path, source := range map[string]string{
		"layouts/application.html.grail": `{{ view.Card("sale") }}{{ data }}`,
		"catalog/_card.html.grail":       `{{ view.Request.Method }}{{ data }}`,
	} {
		original := files[path].Data
		files[path].Data = []byte(source)
		if err := set.Reload(files); err == nil || !strings.Contains(err.Error(), path) {
			t.Fatalf("%s: %v", path, err)
		}
		files[path].Data = original
		check()
	}
}

func TestViewFindsLayout(t *testing.T) {
	const form web.View[*catalogController, string] = "catalog/new"
	partial := web.View[*catalogController, string](itemCard)
	files := catalogFiles("a")
	files["layouts/guest.html.grail"] = &fstest.MapFile{Data: []byte("guest:{{ data }}")}
	own := catalogFiles("a")
	own["layouts/catalog.html.grail"] = &fstest.MapFile{Data: []byte("catalog:{{ data }}")}
	for _, tc := range []struct {
		files   fstest.MapFS
		binding web.ViewBinding
		entry   web.View[*catalogController, string]
		want    string
	}{
		{files, form, form, "a<main><form>x</form></main>"},
		{own, form, form, "catalog:<form>x</form>"},
		{files, form.WithLayout("guest"), form, "guest:<form>x</form>"},
		{files, form.WithoutLayout(), form, "<form>x</form>"},
		{files, partial, partial, "a<main>a<b>x</b></main>"},
		{files, partial.WithoutLayout(), partial, "a<b>x</b>"},
	} {
		root := t.TempDir()
		if err := os.CopyFS(root, tc.files); err != nil {
			t.Fatal(err)
		}
		embedded := fstest.MapFS{}
		for name, file := range tc.files {
			embedded["views/"+name] = file
		}
		for _, dir := range []string{"", root} {
			c := catalogController{Controller: web.Controller{Views: web.MustLoadApplicationViews(embedded, dir, tc.binding)}}
			w := httptest.NewRecorder()
			if err := web.Dispatch(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil), c, func(c *catalogController, _ context.Context) (web.Response, error) {
				return web.Render(c, tc.entry, "x", 200), nil
			}); err != nil || w.Body.String() != tc.want {
				t.Errorf("got %q and %v, want %q", w.Body.String(), err, tc.want)
			}
		}
	}
	views, err := web.LoadViews(files, itemCard)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := itemCard.Render(views.Snapshot(), catalogHelper{}, "x"); err != nil || got != "a<b>x</b>" {
		t.Errorf("a helper view found a layout: %q, %v", got, err)
	}
	// Finding a layout must not hide these mistakes.
	for _, binding := range []web.ViewBinding{
		web.Fragment[*catalogController, string]{Entry: form, Revision: "controller"},
		(*web.View[*catalogController, string])(nil),
	} {
		if _, err := web.LoadViews(files, binding); err == nil {
			t.Errorf("loaded %T", binding)
		}
	}
}

func TestPageWithoutLayout(t *testing.T) {
	page := web.Page("catalog/show", (*catalogController).Show)
	fragment := page.WithoutLayout()
	files := catalogFiles("a")
	full, err := web.LoadViews(files, page, itemCard)
	if err != nil {
		t.Fatal(err)
	}
	files["layouts/application.html.grail"] = &fstest.MapFile{Data: []byte("{{ broken }}")}
	parts, err := web.LoadViews(files, fragment, itemCard)
	if err != nil {
		t.Fatal(err)
	}
	check := func(views *web.ViewSet, action web.PageAction[*catalogController, string], want string) {
		t.Helper()
		c := catalogController{wait: func() {}}
		c.Views = views
		w := httptest.NewRecorder()
		web.Action(c, action.Run).ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
		if w.Code != 200 || w.Body.String() != want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	body := "a" + strings.Repeat("a<b>A&amp;B</b>", 2)
	check(full, page, "a<main>"+body+"</main>")
	named := page.WithLayout("layouts/guest")
	if _, loadViewsErr := web.LoadViews(files, named, itemCard); loadViewsErr == nil {
		t.Fatal("missing named layout accepted")
	}
	files["layouts/guest.html.grail"] = &fstest.MapFile{Data: []byte("guest:{{ data }}")}
	guests, err := web.LoadViews(files, named, itemCard)
	if err != nil {
		t.Fatal(err)
	}
	check(guests, named, "guest:"+body)
	delete(files, "layouts/guest.html.grail")
	if err := guests.Reload(files); err == nil {
		t.Fatal("lost required layout on reload")
	}
	check(guests, named, "guest:"+body)
	check(parts, fragment, body)
	if err := parts.Reload(catalogFiles("b")); err != nil {
		t.Fatal(err)
	}
	check(parts, fragment, "b"+strings.Repeat("b<b>A&amp;B</b>", 2))
	delete(files, "catalog/_card.html.grail")
	if err := parts.Reload(files); err == nil {
		t.Fatal("accepted missing partial")
	}
}

type renderValue struct{ Fail bool }

func (d renderValue) Text() (string, error) {
	if d.Fail {
		return "", errors.New("unavailable")
	}
	return "A&B", nil
}

func TestBoundRenderer(t *testing.T) {
	const card web.View[catalogHelper, renderValue] = "card.html.grail"
	files := func(prefix string) fstest.MapFS {
		return fstest.MapFS{"card.html.grail": {Data: []byte(prefix + "{{ data.Text() }}")}}
	}
	views, err := web.LoadViews(files("A"), card)
	if err != nil {
		t.Fatal(err)
	}
	render := web.Renderer(views.Snapshot(), card)
	if out, err := web.Renderer(nil, card)(renderValue{}); err == nil || out != nil {
		t.Fatal("rendered without a snapshot", string(out), err)
	}
	if err := views.Reload(files("B")); err != nil {
		t.Fatal(err)
	}
	if b, err := render(renderValue{Fail: true}); err == nil || b != nil {
		t.Fatal(string(b), err)
	}
	for i := 0; i < 8; i++ {
		t.Run("reuse", func(t *testing.T) {
			t.Parallel()
			b, err := render(renderValue{})
			if err != nil || string(b) != "AA&amp;B" {
				t.Fatal(string(b), err)
			}
			b[0] = 'X'
			next, err := web.Renderer(views.Snapshot(), card)(renderValue{})
			if err != nil || string(next) != "BA&amp;B" || b[0] != 'X' {
				t.Fatal(string(next), err)
			}
		})
	}
}

func TestControllerRenderer(t *testing.T) {
	views, err := web.LoadViews(catalogFiles("a"), itemCard)
	if err != nil {
		t.Fatal(err)
	}
	var render func(string) ([]byte, error)
	h := web.Action(web.Controller{Views: views}, func(c *web.Controller, _ context.Context) (web.Response, error) {
		if err := views.Reload(catalogFiles("b")); err != nil {
			return nil, err
		}
		render = web.Renderer(c, itemCard)
		// The callback must own its revision even after the controller is gone.
		*c = web.Controller{}
		return web.Head(204), nil
	})
	w := httptest.NewRecorder()
	h(w, httptest.NewRequestWithContext(t.Context(), "POST", "/", nil))
	if w.Code != 204 || render == nil {
		t.Fatal(w.Code, w.Body)
	}
	if got, err := render("A&B"); err != nil || string(got) != "a<b>A&amp;B</b>" {
		t.Fatalf("lost request revision: %s, %v", got, err)
	}
}

func BenchmarkBoundRenderer(b *testing.B) {
	views, err := web.LoadViews(catalogFiles("a"), itemCard)
	if err != nil {
		b.Fatal(err)
	}
	snapshot := views.Snapshot()
	for _, tc := range []struct {
		render func(string) ([]byte, error)
		name   string
	}{
		{name: "convert", render: func(data string) ([]byte, error) {
			html, err := itemCard.Render(snapshot, catalogHelper{}, data)
			return []byte(html), err
		}},
		{name: "bound", render: web.Renderer(snapshot, itemCard)},
	} {
		for _, sample := range []struct{ name, suffix string }{{"small", ""}, {"message", strings.Repeat("x", 1024)}} {
			b.Run(tc.name+"/"+sample.name, func(b *testing.B) {
				data, want := "A&B"+sample.suffix, "a<b>A&amp;B"+sample.suffix+"</b>"
				b.ReportAllocs()
				for b.Loop() {
					out, err := tc.render(data)
					if err != nil || string(out) != want {
						b.Fatal(string(out), err)
					}
				}
			})
		}
	}
}

func TestPrivateView(t *testing.T) {
	entry := web.View[*catalogController, string]("catalog/price.html.grail")
	views, err := web.LoadViews(fstest.MapFS{
		string(entry): {Data: []byte("Price {{ data }}")},
	}, entry.WithoutLayout())
	if err != nil {
		t.Fatal(err)
	}
	missing := web.View[*catalogController, string]("catalog/missing")
	failed := httptest.NewRecorder()
	err = web.Dispatch(failed, httptest.NewRequestWithContext(t.Context(), "GET", "/price", nil), catalogController{Controller: web.Controller{Views: views}}, func(c *catalogController, _ context.Context) (web.Response, error) {
		return web.RenderPrivate(c, missing, "<private>"), nil
	})
	if err == nil || failed.Header().Get("ETag") != "" || failed.Body.Len() != 0 {
		t.Fatal("failed private render published a representation", err, failed)
	}
	render := func(method, tag, price string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), method, "/price", nil)
		if tag != "" {
			r.Header.Set("If-None-Match", tag)
		}
		w := httptest.NewRecorder()
		err := web.Dispatch(w, r, catalogController{Controller: web.Controller{Views: views}}, func(c *catalogController, _ context.Context) (web.Response, error) {
			return web.RenderPrivate(c, entry, price), nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	first := render("GET", "", "<10")
	tag := first.Header().Get("ETag")
	if first.Code != 200 || first.Header().Get("Content-Type") != "text/html; charset=utf-8" || first.Body.String() != "Price &lt;10" || tag == "" || first.Header().Get("Cache-Control") != "private, no-cache" {
		t.Fatal(first)
	}
	if w := render("HEAD", "", "<10"); w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("ETag") != tag {
		t.Fatal(w)
	}
	if w := render("GET", tag, "<10"); w.Code != 304 || w.Body.Len() != 0 {
		t.Fatal(w)
	}
	if w := render("GET", tag, "20"); w.Code != 200 || w.Body.String() != "Price 20" || w.Header().Get("ETag") == tag {
		t.Fatal(w)
	}
}

func TestPageInFrame(t *testing.T) {
	page := web.Page("catalog/show", (*catalogController).Show).InFrame(func(value string) string {
		if value == "A&B" {
			return "item_1"
		}
		return ""
	})
	views, err := web.LoadViews(catalogFiles("a"), page, itemCard)
	if err != nil {
		t.Fatal(err)
	}
	c := catalogController{wait: func() {}}
	c.Views = views
	check := func(version string, headers []string, layout bool) {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		for _, id := range headers {
			r.Header.Add("Turbo-Frame", id)
		}
		w := httptest.NewRecorder()
		web.HTMLOnly(web.Action(c, page.Run)).ServeHTTP(w, r)
		want := version + strings.Repeat(version+"<b>A&amp;B</b>", 2)
		if layout {
			want = version + "<main>" + want + "</main>"
		}
		if w.Code != 200 || w.Body.String() != want || strings.Join(w.Header().Values("Vary"), ",") != "Accept,Turbo-Frame" {
			t.Fatal(headers, w.Code, w.Header(), w.Body)
		}
	}
	for _, headers := range [][]string{nil, {""}, {"item_01"}, {"../catalog/show"}, {"item_1", "item_1"}} {
		check("a", headers, true)
	}
	check("a", []string{"item_1"}, false)
	if err := views.Reload(catalogFiles("b")); err != nil {
		t.Fatal(err)
	}
	check("b", []string{"item_1"}, false)
	check("b", nil, true)
}

func TestWantsFrame(t *testing.T) {
	handler := web.HTMLOnly(web.Action(catalogController{}, func(c *catalogController, _ context.Context) (web.Response, error) {
		if c.WantsFrame("") {
			t.Error("empty target matched")
		}
		if c.WantsFrame("stock") {
			return web.Head(204), nil
		}
		return web.Head(200), nil
	}))
	for _, headers := range [][]string{nil, {""}, {"Stock"}, {"stock", "stock"}, {"stock, other"}, {"stock"}} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		for _, id := range headers {
			r.Header.Add("Turbo-Frame", id)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		want := 200
		if len(headers) == 1 && headers[0] == "stock" {
			want = 204
		}
		if w.Code != want || strings.Join(w.Header().Values("Vary"), ",") != "Accept,Turbo-Frame" {
			t.Fatal(headers, w.Code, w.Header())
		}
	}
}

func TestTurboResponses(t *testing.T) {
	const entry web.View[catalogHelper, renderValue] = "error.html.grail"
	const prefix = `<turbo-stream action="replace" target="errors"><template>`
	const suffix = `</template></turbo-stream>`
	files := fstest.MapFS{string(entry): {Data: []byte(prefix + "{{ data.Text() }}" + suffix)}}
	views, err := web.LoadViews(files, entry)
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []int{200, 422, 500} {
		w := httptest.NewRecorder()
		w.Header().Set("Content-Length", "1")
		err := web.Dispatch(w, httptest.NewRequestWithContext(t.Context(), "POST", "/", nil), web.Controller{Views: views}, func(c *web.Controller, _ context.Context) (web.Response, error) {
			if status == 200 {
				return web.RenderTurboStream([]byte(prefix+"A&amp;B"+suffix), status), nil
			}
			body, err := web.Renderer(c, entry)(renderValue{Fail: status == 500})
			if err != nil {
				return nil, err
			}
			return web.RenderTurboStream(body, status), nil
		})
		if status == 500 {
			if err == nil || w.Body.Len() != 0 || w.Header().Get("Content-Type") != "" {
				t.Fatal("failed template leaked a response", err, w.Body, w.Header())
			}
			continue
		}
		if err != nil || w.Code != status || w.Header().Get("Content-Type") != "text/vnd.turbo-stream.html; charset=utf-8" ||
			w.Header().Get("Content-Length") == "1" || w.Body.String() != prefix+"A&amp;B"+suffix {
			t.Fatal(err, w.Code, w.Header(), w.Body)
		}
	}
}

type appHelper struct{ helper.Base }

func (appHelper) Shout(s string) string { return strings.ToUpper(s) }

type heldHelper struct{ User *string }

// A broadcast can use the application's helpers but cannot hold a request.
func TestRendererHelper(t *testing.T) {
	const card web.View[appHelper, string] = "card"
	const held web.View[heldHelper, string] = "held"
	views, err := web.LoadViews(fstest.MapFS{
		"card.html.grail": {Data: []byte(`{{ LinkTo(Shout(data), "/x") }}`)},
		"held.html.grail": {Data: []byte(`{{ data }}`)},
	}, card, held)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := web.Renderer(views.Snapshot(), card)("tea"); err != nil || string(out) != `<a href="/x">TEA</a>` {
		t.Fatalf("%s %v", out, err)
	}
	if out, err := web.Renderer(views.Snapshot(), held)("tea"); err == nil {
		t.Fatalf("accepted a helper with fields: %s", out)
	}
}
