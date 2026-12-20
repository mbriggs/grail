package view_test

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/internal/view"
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
	const page view.Entry[*shop, []shop] = "shop.html.grail"
	files := func(src string) fstest.MapFS {
		return fstest.MapFS{"shop.html.grail": {Data: []byte(src)}}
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
		if err == nil || !strings.Contains(err.Error(), "shop.html.grail:2:") || !strings.Contains(err.Error(), "Brand") {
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
	productLayout      view.Entry[*products, string]      = "layout.html.grail"
	subscriptionLayout view.Entry[*subscriptions, string] = "layout.html.grail"
	badge              view.Entry[*products, string]      = "badge.html.grail"
	standalone         view.Entry[helper, string]         = "badge.html.grail"
	rejection          view.Entry[*products, string]      = "edit.html.grail"
)

func (p *products) Badge(name string) (template.HTML, error) {
	p.wait()
	return badge.Render(p.snapshot, p, name)
}

func files(version string) fstest.MapFS {
	return fstest.MapFS{
		"layout.html.grail": {Data: []byte(version + " {{ view.Brand }} {{ data }}")},
		"badge.html.grail":  {Data: []byte(version + " <b>{{ data }}</b>")},
		"edit.html.grail":   {Data: []byte(version + " {{ view.Badge(data) }}")},
	}
}

func TestEntryContracts(t *testing.T) {
	for _, tc := range []struct {
		name  string
		entry view.Binding
	}{
		{"missing", view.Entry[helper, int]("missing.html.grail")},
		{"receiver", view.Entry[struct{}, int]("layout.html.grail")},
		{"data", view.Entry[*products, int]("edit.html.grail")},
		{"interface", view.Entry[helper, any]("badge.html.grail")},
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
	if _, err := view.Entry[helper, string]("layout.html.grail").Render(old, h, "item"); err == nil {
		t.Fatal("unregistered receiver accepted")
	}
	for _, name := range []string{"badge.html.grail", "edit.html.grail"} {
		bad := files("v2")
		bad[name].Data = []byte("{{ view.Badge(data) }}")
		if name == "edit.html.grail" {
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
		f["edit.html.grail"].Data = []byte(version + ` {{ view.Badge(data) }} {% render "note", data %}`)
		f["_note.html.grail"] = &fstest.MapFile{Data: []byte(version + " {{ data }}")}
		f["shell.html.grail"] = &fstest.MapFile{Data: []byte(version + " [{{ data }}]")}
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
		body, renderErr := rejection.Render(s, p, r.FormValue("name"))
		if renderErr == nil {
			_, renderErr = w.Write([]byte(body))
		}
		done <- renderErr
	})
	go handler.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), "GET", "/edit?name=%3CA%3E", nil))
	select {
	case <-entered:
	case doneErr := <-done:
		t.Fatal("missed helper", doneErr)
	}
	err = set.Reload(tree("new"))
	close(resume)
	if err != nil {
		t.Fatal(err)
	}
	if doneErr := <-done; doneErr != nil || response.Body.String() != "old [old old <b>&lt;A&gt;</b> old &lt;A&gt;]" {
		t.Fatal(response.Body, doneErr)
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

func TestPlainTextNeverBecomesHTML(t *testing.T) {
	const name = "welcome.text.grail"
	plain := view.Text[helper, string](name)
	s, err := view.Load(fstest.MapFS{name: {Data: []byte("{{ data }}")}}, plain)
	if err != nil {
		t.Fatal(err)
	}
	const data = "<script>bad()</script>"
	snapshot := s.Snapshot()
	if got, err := plain.Render(snapshot, helper{}, data); err != nil || got != data {
		t.Fatal(got, err)
	}
	if got, err := view.Entry[helper, string](name).Render(snapshot, helper{}, data); err == nil || got != "" {
		t.Fatal(got, err)
	}
	var out strings.Builder
	if err := snapshot.Execute(&out, name, helper{}, data); err == nil || out.Len() != 0 {
		t.Fatal(out.String(), err)
	}
}
