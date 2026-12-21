package web_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/view"
	"github.com/mbriggs/grail/web"
)

func TestBrowserDevelopmentViews(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	script, err := filepath.Abs("testdata/development.mjs")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	t.Setenv("GRAIL_RELOAD_VIEWS", "1")
	files := catalogFiles("")
	files["catalog/show.html.grail"].Data = []byte(`<h1>{{ data.Title }}</h1>
{% for item in data.Items %}<article>{% render "card", item %}</article>{% end %}`)
	if err := os.CopyFS("web/views", files); err != nil {
		t.Fatal(err)
	}
	type listing struct {
		Title string
		Items []string
	}
	index := web.Page("catalog/show", func(*catalogController, context.Context) (listing, error) {
		return listing{"A <B>", make([]string, 40)}, nil
	})
	var c catalogController
	c.Views = web.MustLoadApplicationViews(fstest.MapFS{}, index)
	server := httptest.NewServer(web.Action(c, index.Run))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if out, err := testcases.Node(ctx, script, server.URL).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestApplicationViews(t *testing.T) {
	t.Run("repair first template", repairFirstTemplate)
	t.Run("binding errors still fail at startup", func(t *testing.T) {
		t.Chdir(t.TempDir())
		t.Setenv("GRAIL_RELOAD_VIEWS", "1")
		defer func() {
			err, ok := recover().(error)
			if !ok || !strings.Contains(err.Error(), "duplicate binding") {
				t.Fatalf("expected duplicate binding before missing file, got %v", err)
			}
		}()
		web.MustLoadApplicationViews(fstest.MapFS{}, itemCard, itemCard)
	})
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("web/views/catalog", 0700); err != nil {
		t.Fatal(err)
	}
	path := "web/views/" + string(itemCard)
	if err := os.WriteFile(path, []byte("disk"), 0600); err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{"views/" + string(itemCard): {Data: []byte("embedded")}}
	for _, tc := range []struct{ flag, want string }{{"", "embedded"}, {"0", "embedded"}, {"1", "disk"}} {
		t.Setenv("GRAIL_RELOAD_VIEWS", tc.flag)
		set := web.MustLoadApplicationViews(files, itemCard)
		got, err := itemCard.Render(set.Snapshot(), catalogHelper{}, "")
		if err != nil || string(got) != tc.want {
			t.Fatalf("reload %q: got %q, %v", tc.flag, got, err)
		}
		if tc.flag == "1" {
			if err := os.WriteFile(path, []byte("{{ data.Missing }}"), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := itemCard.Render(set.Snapshot(), catalogHelper{}, "")
			if err != nil || string(got) != "disk" {
				t.Fatalf("rejected edit lost the last valid disk template: %q, %v", got, err)
			}
		}
	}
	t.Setenv("GRAIL_RELOAD_VIEWS", "")
	defer func() {
		if recover() == nil {
			t.Fatal("missing embedded template loaded from disk")
		}
	}()
	web.MustLoadApplicationViews(fstest.MapFS{}, itemCard)
}

func repairFirstTemplate(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GRAIL_RELOAD_VIEWS", "1")
	var logs bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	if err := os.MkdirAll("web/views/catalog", 0700); err != nil {
		t.Fatal(err)
	}
	const path = "web/views/catalog/save.html.grail"
	write := func(src string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	save := web.Page("catalog/save", func(*catalogController, context.Context) (string, error) {
		calls++
		return "updated", nil
	})
	write("{{ data.MissingAtBoot }}")
	if _, err := view.LoadDevelopment(os.DirFS("web/views"), func(error) {}, save); err == nil {
		t.Fatal("explicit development load accepted broken source")
	}
	var c catalogController
	c.Views = web.MustLoadApplicationViews(fstest.MapFS{}, save)
	run := web.Action(c, save.Run)
	post := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		run(w, httptest.NewRequestWithContext(t.Context(), "POST", "/catalog", nil))
		return w
	}
	for range 2 {
		w := post()
		if w.Code != 503 || calls != 0 || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "MissingAtBoot") {
			t.Fatalf("broken startup ran a write or revealed the template: %d %d %v %q", calls, w.Code, w.Header(), w.Body.String())
		}
	}
	if strings.Count(logs.String(), "view reload:") != 1 || !strings.Contains(logs.String(), "MissingAtBoot") {
		t.Fatal(logs.String())
	}
	write("saved {{ data }}")
	if w := post(); w.Code != 200 || w.Body.String() != "saved updated" || calls != 1 {
		t.Fatal(w.Code, w.Body.String(), calls)
	}
	write("{{ data.BadAgain }}")
	if w := post(); w.Code != 200 || w.Body.String() != "saved updated" || calls != 2 || !strings.Contains(logs.String(), "BadAgain") {
		t.Fatal(w.Code, w.Body.String(), calls, logs.String())
	}
}

func TestDevelopmentViews(t *testing.T) {
	files := catalogFiles("a")
	show := web.Page("catalog/show", (*catalogController).Show)
	if _, err := view.LoadDevelopment(files, nil, show); err == nil {
		t.Fatal("missing error reporter")
	}
	var reports []string
	report := func(err error) { reports = append(reports, err.Error()) }
	if _, err := view.LoadDevelopment(fstest.MapFS{}, report, show); err == nil || len(reports) != 0 {
		t.Fatal("invalid startup", err, reports)
	}
	views, err := view.LoadDevelopment(files, report, show, itemCard)
	if err != nil {
		t.Fatal(err)
	}
	var c catalogController
	c.Views = views
	c.wait = func() {}
	render := func() string {
		w := httptest.NewRecorder()
		web.Action(c, show.Run).ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
		return w.Body.String()
	}
	first := views.Snapshot()
	files["unrelated.html.grail"] = &fstest.MapFile{Data: []byte("{{ invalid }}")}
	if views.Snapshot() != first {
		t.Fatal("recompiled unchanged inputs")
	}
	const card = "catalog/_card.html.grail"
	const layout = "layouts/catalog.html.grail"
	files[card].Data = []byte("b<b>{{ data }}</b>")
	assert := func(want string) {
		t.Helper()
		if got := render(); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	const body = "ab<b>A&amp;B</b>b<b>A&amp;B</b>"
	assert("a<main>" + body + "</main>")
	files[layout] = &fstest.MapFile{Data: []byte("<div>{{ data }}</div>")}
	assert("<div>" + body + "</div>")
	last := views.Snapshot()
	files[card].Data = []byte("changed\n{{ data.Missing }}")
	files[layout].Data = []byte("<section>{{ data }}</section>")
	for range 2 {
		assert("<div>" + body + "</div>")
		if views.Snapshot() != last {
			t.Fatal("published a partial edit")
		}
	}
	if len(reports) != 1 || !strings.Contains(reports[0], card+":2:") {
		t.Fatal(reports)
	}
	delete(files, card)
	assert("<div>" + body + "</div>")
	assert("<div>" + body + "</div>")
	if len(reports) != 2 || !strings.Contains(reports[1], card) {
		t.Fatal(reports)
	}
	files[card] = &fstest.MapFile{Data: []byte("b<b>{{ data }}</b>")}
	assert("<section>" + body + "</section>")
	delete(files, layout)
	assert("a<main>" + body + "</main>")
	if len(reports) != 2 {
		t.Fatal(reports)
	}
}

func TestDevelopmentSnapshot(t *testing.T) {
	files := catalogFiles("a")
	show := web.Page("catalog/show", (*catalogController).Show)
	views, err := view.LoadDevelopment(files, func(err error) { t.Error(err) }, show, itemCard)
	if err != nil {
		t.Fatal(err)
	}
	var c catalogController
	c.Views = views
	entered, resume := make(chan struct{}), make(chan struct{})
	c.wait = func() { close(entered); <-resume }
	handler := web.Action(c, show.Run)
	done := make(chan string, 1)
	go func() {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
		done <- w.Body.String()
	}()
	select {
	case <-entered:
	case got := <-done:
		t.Fatalf("action skipped: %q", got)
	}
	for name, file := range catalogFiles("b") {
		files[name] = file
	}
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			w := httptest.NewRecorder()
			next := c
			next.wait = func() {}
			web.Action(next, show.Run).ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
			if got := w.Body.String(); got != "b<main>b"+strings.Repeat("b<b>A&amp;B</b>", 2)+"</main>" {
				t.Error(got)
			}
		})
	}
	wg.Wait()
	close(resume)
	if got := <-done; got != "a<main>a"+strings.Repeat("a<b>A&amp;B</b>", 2)+"</main>" {
		t.Fatal(got)
	}
}

// Include real reads of page, partial, layout and missing layout candidate.
// The edit case also pays for writing the changed partial.
func BenchmarkViewSnapshot(b *testing.B) {
	dir := b.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		b.Fatal(err)
	}
	defer testcases.Close(b, root)
	for name, file := range catalogFiles("a") {
		if mkdirErr := root.MkdirAll(filepath.Dir(name), 0700); mkdirErr != nil {
			b.Fatal(mkdirErr)
		}
		if writeErr := root.WriteFile(name, file.Data, 0600); writeErr != nil {
			b.Fatal(writeErr)
		}
	}
	show := web.Page("catalog/show", (*catalogController).Show)
	fixed, err := web.LoadViews(catalogFiles("a"), show, itemCard)
	if err != nil {
		b.Fatal(err)
	}
	dev, err := view.LoadDevelopment(os.DirFS(dir), func(err error) { b.Fatal(err) }, show, itemCard)
	if err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		views *web.ViewSet
		name  string
		edit  bool
	}{
		{name: "fixed", views: fixed, edit: false}, {name: "development", views: dev, edit: false}, {name: "edit", views: dev, edit: true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			const path = "catalog/_card.html.grail"
			prev := tc.views.Snapshot()
			data, err := root.ReadFile(path)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if tc.edit {
					data[0] ^= 1
					if writeErr := root.WriteFile(path, data, 0600); writeErr != nil {
						b.Fatal(writeErr)
					}
				}
				next := tc.views.Snapshot()
				if (next != prev) != tc.edit {
					b.Fatal("unexpected publication")
				}
				prev = next
			}
		})
	}
}
