package view_test

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"grail/internal/view"
)

type helper struct{ Brand string }
type products struct {
	helper
	snapshot *view.Snapshot
	wait     func()
}
type subscriptions struct{ helper }

type ApplicationHelper struct{ Brand string }
type shop struct{ ApplicationHelper }

func (*shop) Brand() string { return "method" }

func TestHiddenViewField(t *testing.T) {
	const page view.Entry[*shop, []shop] = "shop.view"
	files := func(src string) fstest.MapFS {
		return fstest.MapFS{"shop.view": {Data: []byte(src)}}
	}
	set, err := view.Load(files(`{{ view.Brand() }} {{ view.ApplicationHelper.Brand }}`), page)
	if err != nil {
		t.Fatal(err)
	}
	original := set.Snapshot()
	rows := []shop{{ApplicationHelper{"field"}}}
	for _, src := range []string{
		`{{ view.Brand }}`,
		`{% for row in data %}{{ row.Brand }}{% end %}`,
	} {
		err := set.Reload(files("prefix\n" + src))
		if err == nil || !strings.Contains(err.Error(), "shop.view:2:") || !strings.Contains(err.Error(), "Brand") {
			t.Fatal(src, err)
		}
		if set.Snapshot() != original {
			t.Fatal("failed reload replaced the working view")
		}
	}
	if got, err := page.Render(set.Snapshot(), &rows[0], rows); err != nil || got != "method field" {
		t.Fatal(got, err)
	}
}

const (
	productLayout      view.Entry[*products, string]      = "layout"
	subscriptionLayout view.Entry[*subscriptions, string] = "layout"
	badge              view.Entry[*products, string]      = "badge"
	standalone         view.Entry[helper, string]         = "badge"
	rejection          view.Entry[*products, string]      = "edit"
)

func (p *products) Badge(name string) (template.HTML, error) {
	p.wait()
	return badge.Render(p.snapshot, p, name)
}

func files(version string) fstest.MapFS {
	return fstest.MapFS{
		"layout": {Data: []byte(version + " {{ view.Brand }} {{ data }}")},
		"badge":  {Data: []byte(version + " <b>{{ data }}</b>")},
		"edit":   {Data: []byte(version + " {{ view.Badge(data) }}")},
	}
}

func TestEntryContracts(t *testing.T) {
	for _, tc := range []struct {
		name  string
		entry view.Binding
	}{
		{"missing", view.Entry[helper, int]("missing")},
		{"receiver", view.Entry[struct{}, int]("layout")},
		{"data", view.Entry[*products, int]("edit")},
		{"interface", view.Entry[helper, any]("badge")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := view.Load(files("v1"), productLayout, tc.entry); err == nil {
				t.Fatal("invalid binding accepted")
			}
		})
	}
	set, err := view.Load(files("v1"), productLayout, subscriptionLayout, badge, standalone, rejection)
	if err != nil {
		t.Fatal(err)
	}
	old := set.Snapshot()
	h := helper{"Shop"}
	a, err := productLayout.Render(old, &products{helper: h}, "item")
	if err != nil || a != "v1 Shop item" {
		t.Fatal(a, err)
	}
	b, err := subscriptionLayout.Render(old, &subscriptions{h}, "item")
	if err != nil || b != a {
		t.Fatal(b, err)
	}
	if _, err := view.Entry[helper, string]("layout").Render(old, h, "item"); err == nil {
		t.Fatal("unregistered receiver accepted")
	}
	for _, name := range []string{"badge", "edit"} {
		bad := files("v2")
		bad[name].Data = []byte("{{ view.Badge(data) }}")
		if name == "edit" {
			bad[name].Data = []byte("{{ view.Badge(view) }}")
		}
		if err := set.Reload(bad); err == nil || !strings.Contains(err.Error(), name) || set.Snapshot() != old {
			t.Fatal(name, err)
		}
	}
}

func TestPinnedEntryTree(t *testing.T) {
	tree := func(version string) fstest.MapFS {
		f := files(version)
		f["edit"].Data = []byte(version + ` {{ view.Badge(data) }} {% render "note", data %}`)
		f["_note.view"] = &fstest.MapFile{Data: []byte(version + " {{ data }}")}
		f["shell.view"] = &fstest.MapFile{Data: []byte(version + " [{{ data }}]")}
		return f
	}
	page := view.WithLayout(rejection, ".", func(lookup func(string) error) (string, error) {
		return "shell", lookup("shell")
	})
	set, err := view.Load(tree("old"), page, badge, standalone)
	if err != nil {
		t.Fatal(err)
	}
	entered, resume := make(chan struct{}), make(chan struct{})
	response := httptest.NewRecorder()
	done := make(chan error, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := set.Snapshot()
		p := &products{snapshot: s, wait: func() { close(entered); <-resume }}
		body, err := rejection.Render(s, p, r.FormValue("name"))
		if err == nil {
			_, err = w.Write([]byte(body))
		}
		done <- err
	})
	go handler.ServeHTTP(response, httptest.NewRequest("GET", "/edit?name=%3CA%3E", nil))
	select {
	case <-entered:
	case err := <-done:
		t.Fatal("missed helper", err)
	}
	err = set.Reload(tree("new"))
	close(resume)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || response.Body.String() != "old [old old <b>&lt;A&gt;</b> old &lt;A&gt;]" {
		t.Fatal(response.Body, err)
	}
	next := set.Snapshot()
	got, err := rejection.Render(next, &products{snapshot: next, wait: func() {}}, "<A>")
	if err != nil || got != "new [new new <b>&lt;A&gt;</b> new &lt;A&gt;]" {
		t.Fatal(got, err)
	}
	got, err = standalone.Render(next, helper{}, "<A>")
	if err != nil || got != "new <b>&lt;A&gt;</b>" {
		t.Fatal(got, err)
	}
}
