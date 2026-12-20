package view_test

import (
	"errors"
	"html/template"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"
	text "text/template"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/view"
)

type sharedHelper struct{}
type genericLabel[T any] struct{ Value T }

func (sharedHelper) Fail() (string, error) { return "", errors.New("no fragment") }

type countedStore struct {
	*cache.Memory[template.HTML]
	writes int
}

func (s *countedStore) Set(key string, body template.HTML, ttl time.Duration) bool {
	s.writes++
	return s.Memory.Set(key, body, ttl)
}

var label = view.Fragment[sharedHelper, string]{Entry: "items/show.html.grail", Revision: "label/v1"}

func labelFiles() fstest.MapFS {
	return fstest.MapFS{
		"items/show.html.grail":      {Data: []byte(`{% render "row", data %}`)},
		"items/_row.html.grail":      {Data: []byte(`{% if data != "" %}{% render "text", data %}{% end %}`)},
		"items/_text.html.grail":     {Data: []byte(`<b>{{ data }}</b>`)},
		"items/unrelated.html.grail": {Data: []byte("unused")},
	}
}

func TestFragmentDataTypes(t *testing.T) {
	// Both pointer types print as *template.Template and have no package path.
	a := view.Fragment[sharedHelper, *template.Template]{Entry: "name.html.grail", Revision: "v1"}
	b := view.Fragment[sharedHelper, *text.Template]{Entry: "name.html.grail", Revision: "v1"}
	set, err := view.Load(fstest.MapFS{"name.html.grail": {Data: []byte("{{ data.Name() }}")}}, a, b)
	if err != nil {
		t.Fatal(err)
	}
	store := &countedStore{Memory: cache.NewMemory[template.HTML](4096)}
	for range 2 {
		if got, err := a.Cached(set.Snapshot(), store, "1", template.New("html")); err != nil || got != "html" {
			t.Fatal(got, err)
		}
		if got, err := b.Cached(set.Snapshot(), store, "1", text.New("text")); err != nil || got != "text" {
			t.Fatal(got, err)
		}
	}
	if store.writes != 2 {
		t.Fatalf("got %d cache writes, want one per binding", store.writes)
	}
}

func TestFragmentReload(t *testing.T) {
	files := labelFiles()
	set, err := view.Load(files, label)
	if err != nil {
		t.Fatal(err)
	}
	store := &countedStore{Memory: cache.NewMemory[template.HTML](4096)}
	check := func(s *view.Snapshot, f view.Fragment[sharedHelper, string], want template.HTML, writes int) {
		t.Helper()
		got, cachedErr := f.Cached(s, store, "key", "<&")
		if cachedErr != nil || got != want || store.writes != writes {
			t.Fatalf("%q, %d writes, %v", got, store.writes, cachedErr)
		}
	}
	old := set.Snapshot()
	check(old, label, "<b>&lt;&amp;</b>", 1)
	files["items/unrelated.html.grail"].Data = []byte("ignored")
	if reloadErr := set.Reload(files); reloadErr != nil {
		t.Fatal(reloadErr)
	}
	check(set.Snapshot(), label, "<b>&lt;&amp;</b>", 1)
	files["items/_text.html.grail"].Data = []byte(`<i>{{ data }}</i>`)
	if reloadErr := set.Reload(files); reloadErr != nil {
		t.Fatal(reloadErr)
	}
	check(set.Snapshot(), label, "<i>&lt;&amp;</i>", 2)
	check(old, label, "<b>&lt;&amp;</b>", 2)
	newer := label
	newer.Revision = "label/v2"
	if _, cachedErr := newer.Cached(set.Snapshot(), store, "key", "<&"); cachedErr == nil {
		t.Fatal("used undeclared helper revision")
	}
	next, err := view.Load(files, newer)
	if err != nil {
		t.Fatal(err)
	}
	check(next.Snapshot(), newer, "<i>&lt;&amp;</i>", 3)
	files["items/_text.html.grail"].Data = []byte(`bad{{ view.Fail() }}`)
	if err := next.Reload(files); err != nil {
		t.Fatal(err)
	}
	if body, err := newer.Cached(next.Snapshot(), store, "key", "<&"); err == nil || body != "" || store.writes != 3 {
		t.Fatal(body, err, store.writes)
	}
}

func TestFragmentBoundary(t *testing.T) {
	files := labelFiles()
	files["items/show.html.grail"].Data = []byte("constant")
	for _, binding := range []view.Binding{
		view.Fragment[view.Content, string]{Entry: "items/show.html.grail", Revision: "sections"},
		view.Fragment[*sharedHelper, string]{Entry: "items/show.html.grail", Revision: "pointer"},
		view.Fragment[sharedHelper, string]{Entry: "items/show.html.grail"},
		view.Fragment[sharedHelper, []string]{Entry: "items/show.html.grail", Revision: "unnamed"},
		view.Fragment[sharedHelper, genericLabel[string]]{Entry: "items/show.html.grail", Revision: "generic"},
	} {
		if _, err := view.Load(files, binding); err == nil {
			t.Fatalf("accepted %#v", binding)
		}
	}
	files = labelFiles()
	set, err := view.Load(files, label)
	if err != nil {
		t.Fatal(err)
	}
	for _, expr := range []string{`{% view.Append("head") do %}private{% end %}`, `{{ view.Token() }}`, `{{ view.Viewer }}`} {
		files["items/_text.html.grail"].Data = []byte(expr)
		if err := set.Reload(files); err == nil || !strings.Contains(err.Error(), "_text.html.grail") {
			t.Fatalf("%s: %v", expr, err)
		}
	}
	// Eviction or an oversized entry cannot alter the response.
	store := cache.NewMemory[template.HTML](1)
	for range 2 {
		if got, err := label.Cached(set.Snapshot(), store, "key", "x"); err != nil || got != "<b>x</b>" {
			t.Fatal(got, err)
		}
	}
}

func TestRailsFragmentDependencies(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	const ruby = `
require "action_view"
require "action_view/testing/resolvers"
require "action_view/dependency_tracker"
def digest(change)
  ActionView::LookupContext::DetailsKey.clear
  paths = {
    "items/show.html.erb" => '<%= render "items/row" %>',
    "items/_row.html.erb" => '<%= render "items/text" %>',
    "items/_text.html.erb" => "label",
    "items/unrelated.html.erb" => "unused"
  }
  paths[change] += "!" if change
  finder = ActionView::LookupContext.new([ActionView::FixtureResolver.new(paths)])
  ActionView::Digestor.digest(name: "items/show", format: :html, finder: finder)
end
base = digest(nil)
ARGV.each { |file| print digest(file) == base ? "hit " : "miss " }
`
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/actionview/lib", "-I"+root+"/activesupport/lib", "-I"+root+"/actionpack/lib", "-e", ruby)
	store := &countedStore{Memory: cache.NewMemory[template.HTML](8192)}
	var want strings.Builder
	for _, name := range []string{"", "items/show", "items/_row", "items/_text", "items/unrelated"} {
		files := labelFiles()
		if name != "" {
			cmd.Args = append(cmd.Args, name+".html.erb")
			files[name+".html.grail"].Data = append(files[name+".html.grail"].Data, '!')
		}
		set, err := view.Load(files, label)
		if err != nil {
			t.Fatal(err)
		}
		before := store.writes
		if _, err := label.Cached(set.Snapshot(), store, "empty", ""); err != nil {
			t.Fatal(err)
		}
		if name != "" {
			if before == store.writes {
				want.WriteString("hit ")
			} else {
				want.WriteString("miss ")
			}
		}
	}
	out, err := cmd.CombinedOutput()
	if err != nil || string(out) != want.String() || want.String() != "miss miss miss hit " {
		t.Fatalf("Rails %q, Grail %q, %v", out, want.String(), err)
	}
}

// The same application-defined callback can run through an embedded
// page helper and directly on a request-free fragment receiver.
func (sharedHelper) WithLabel(text string, yield func(string) (template.HTML, error)) (template.HTML, error) {
	return yield("label: " + text)
}

type viewer struct {
	sharedHelper
	view.Content
	snapshot    *view.Snapshot
	store       *countedStore
	Name, Token string
	Owner       bool
}

func (v *viewer) Label(data string) (template.HTML, error) {
	if v.store == nil {
		return label.Render(v.snapshot, sharedHelper{}, data)
	}
	return label.Cached(v.snapshot, v.store, data, data)
}

func TestFragmentViewerIsolation(t *testing.T) {
	// Render the layout directly in final order, with no capture or cache.
	plain := template.Must(template.New("layout").Parse(
		`<title>{{if .}}{{"<owner>"}} · {{end}}App</title>` +
			`<meta name="viewer" content="label: {{if .}}{{"private\"&"}}{{else}}member{{end}}">` +
			`<meta name="token" content="{{if .}}secret{{else}}member{{end}}">` +
			`<b>label: {{"a<&"}}</b>{{if .}}<button>Edit</button>{{end}}end`))
	files := labelFiles()
	files["items/_text.html.grail"] = &fstest.MapFile{Data: []byte(`{% view.WithLabel(data) do |text| %}<b>{{ text }}</b>{% end %}`)}
	files["page.html.grail"] = &fstest.MapFile{Data: []byte(`{% view.Append("head") do %}` +
		`{% view.WithLabel(view.Name) do |text| %}<meta name="viewer" content="{{ text }}">{% end %}` +
		`<meta name="token" content="{{ view.Token }}">{% end %}` +
		`{{ view.Label(data) }}` +
		`{% if view.Owner %}{% view.Replace("footer") do %}<button>Edit</button>{% end %}{% end %}` +
		`{% view.Append("footer") do %}end{% end %}`)}
	files["layout.html.grail"] = &fstest.MapFile{Data: []byte(`<title>{% if view.PageTitle() != "" %}{{ view.PageTitle() }} · {% end %}App</title>` +
		`{{ view.Section("head") }}{{ data }}{{ view.Section("footer") }}`)}
	const page view.Entry[*viewer, string] = "page.html.grail"
	set, err := view.Load(files, label, view.WithLayout(page, "", func(lookup func(string) error) (string, error) { return "layout", lookup("layout") }))
	if err != nil {
		t.Fatal(err)
	}
	for _, firstOwner := range []bool{true, false} {
		store := &countedStore{Memory: cache.NewMemory[template.HTML](4096)}
		for _, owner := range []bool{firstOwner, !firstOwner, firstOwner} {
			render := func(s *countedStore) template.HTML {
				v := &viewer{snapshot: set.Snapshot(), Owner: owner, Name: "member", Token: "member", store: s}
				if owner {
					v.Name, v.Token = `private"&`, "secret"
					v.Title("<owner>")
				}
				got, err := page.Render(v.snapshot, v, "a<&")
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			cold, warm := render(nil), render(store)
			if cold != warm || store.writes != 1 {
				t.Fatal(cold, warm, store.writes)
			}
			var want strings.Builder
			if err := plain.Execute(&want, owner); err != nil {
				t.Fatal(err)
			}
			if string(warm) != want.String() {
				t.Fatalf("got %q want %q", warm, want.String())
			}
		}
	}
}

func TestMissingRenderInputs(t *testing.T) {
	set, err := view.Load(labelFiles(), label)
	if err != nil {
		t.Fatal(err)
	}
	const plain view.Text[sharedHelper, string] = "label.text.grail"
	var snapshot *view.Snapshot
	t.Run("HTML", func(t *testing.T) {
		if body, err := label.Entry.Render(snapshot, sharedHelper{}, "secret"); err == nil || body != "" {
			t.Fatal(body, err)
		}
	})
	t.Run("text", func(t *testing.T) {
		if body, err := plain.Render(snapshot, sharedHelper{}, "secret"); err == nil || body != "" {
			t.Fatal(body, err)
		}
	})
	t.Run("dynamic", func(t *testing.T) {
		var out strings.Builder
		if err := snapshot.Execute(&out, string(label.Entry), sharedHelper{}, "secret"); err == nil || out.Len() != 0 {
			t.Fatal(out.String(), err)
		}
	})
	for _, tc := range []struct {
		store view.Store
		s     *view.Snapshot
		name  string
	}{
		{name: "snapshot", s: nil, store: &countedStore{}},
		{name: "store", s: set.Snapshot(), store: nil},
		{name: "typed nil store", s: set.Snapshot(), store: (*countedStore)(nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if body, err := label.Cached(tc.s, tc.store, "key", "secret"); err == nil || body != "" {
				t.Fatal(body, err)
			}
		})
	}
}

func TestFragmentCollection(t *testing.T) {
	files := labelFiles()
	files["items/_row.html.grail"].Data = []byte(`{% if data == "" %}{{ view.Fail() }}{% else %}{% render "text", data %}{% end %}`)
	set, err := view.Load(files, label)
	if err != nil {
		t.Fatal(err)
	}
	s := set.Snapshot()
	store := &countedStore{Memory: cache.NewMemory[template.HTML](4096)}
	key := func(item string) string {
		if strings.HasPrefix(item, "private") {
			return ""
		}
		return "label/" + item
	}
	render := func(items []string, want template.HTML, writes int) {
		t.Helper()
		got, collectionErr := label.Collection(s, store, items, key)
		if collectionErr != nil || want != got || store.writes != writes {
			t.Fatalf("got %q, %v, %d writes", got, collectionErr, store.writes)
		}
	}
	render(nil, "", 0)
	render([]string{"<A>", "private 1", "<A>"}, "<b>&lt;A&gt;</b><b>private 1</b><b>&lt;A&gt;</b>", 1)
	render([]string{"B", "<A>", "private 2"}, "<b>B</b><b>&lt;A&gt;</b><b>private 2</b>", 2)
	for _, k := range []func(string) string{key, func(string) string { return "" }, nil} {
		if got, collectionErr := label.Collection(s, store, []string{"B", ""}, k); collectionErr == nil || got != "" || store.writes != 2 {
			t.Fatal(got, collectionErr, store.writes)
		}
	}
	files["items/_text.html.grail"].Data = []byte(`<i>{{ data }}</i>`)
	if reloadErr := set.Reload(files); reloadErr != nil {
		t.Fatal(reloadErr)
	}
	render([]string{"B"}, "<b>B</b>", 2)
	got, err := label.Collection(set.Snapshot(), store, []string{"B"}, key)
	if err != nil || got != "<i>B</i>" || store.writes != 3 {
		t.Fatal(got, err, store.writes)
	}
}
