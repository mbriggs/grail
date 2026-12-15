package web

import (
	"errors"
	"io/fs"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web"
)

// Locale candidates come from shop configuration. Only a missing source
// allows fallback. Keep the format and handler fixed on every lookup.
type localizedHTML struct {
	files   fs.FS
	locales []string
}

func (f localizedHTML) Open(name string) (fs.File, error) {
	const suffix = ".html.grail"
	if base, ok := strings.CutSuffix(name, suffix); ok && fs.ValidPath(name) {
		for _, locale := range f.locales {
			file, err := f.files.Open(base + "." + locale + suffix)
			if !errors.Is(err, fs.ErrNotExist) {
				return file, err
			}
		}
	}
	return f.files.Open(name)
}

func regionalSource() fstest.MapFS {
	return fstest.MapFS{
		"templates/products/form.fr-CA.html.grail":   {Data: []byte(`CA{% render "label", data.Version %}`)},
		"templates/products/form.fr.html.grail":      {Data: []byte(`FR{% render "label", data.Version %}`)},
		"templates/products/form.html.grail":         {Data: []byte(`base{% render "label", data.Version %}`)},
		"templates/products/_label.fr-CA.text.grail": {Data: []byte("wrong format")},
		"templates/products/_label.fr.html.grail":    {Data: []byte(`fr:{{ data }}`)},
		"templates/products/_label.en.html.grail":    {Data: []byte(`en:{{ data }}`)},
		"templates/products/_label.html.grail":       {Data: []byte("wrong default")},
		"templates/products/_label.de-AT.html.grail": {Data: []byte(`at:{{ data }}`)},
		"layouts/application.de-AT.html.grail":       {Data: []byte(`AT[{{ data }}]`)},
		"layouts/application.de.html.grail":          {Data: []byte(`DE[{{ data }}]`)},
		"layouts/application.fr-CA.html.jinja":       {Data: []byte("wrong handler")},
		"layouts/application.en.html.grail":          {Data: []byte(`en[{{ data }}]`)},
		"layouts/application.html.grail":             {Data: []byte(`base[{{ data }}]`)},
	}
}

func regionalPages(t *testing.T) string {
	t.Helper()
	var out strings.Builder
	for _, tc := range []struct {
		locales []string
		want    string
	}{
		{[]string{"fr-CA", "fr", "en"}, "en[CAfr:A&amp;B]"},
		{[]string{"fr-FR", "fr", "en"}, "en[FRfr:A&amp;B]"},
		{[]string{"de-AT", "de", "en"}, "AT[baseat:A&amp;B]"},
		{[]string{"de-CH", "de", "en"}, "DE[baseen:A&amp;B]"},
		{[]string{"es", "en"}, "en[baseen:A&amp;B]"},
		{[]string{"en"}, "en[baseen:A&amp;B]"},
	} {
		files := regionalSource()
		source := localizedHTML{files, tc.locales}
		views, err := web.LoadViews(source, web.WithLayout(editor, "layouts/application"))
		if err != nil {
			t.Fatal(err)
		}
		got, err := editor.Render(views.Snapshot(), &productsController{}, &productEditor{Version: "A&B"})
		if err != nil || string(got) != tc.want {
			t.Fatalf("%v: %q %v", tc.locales, got, err)
		}
		out.WriteString(string(got) + "\n")
	}
	return out.String()
}

func TestRegionalPages(t *testing.T) { regionalPages(t) }

func TestRailsRegionalPages(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	const ruby = `
require "action_view"
require "action_view/testing/resolvers"
require "i18n/backend/fallbacks"
I18n.available_locales = %i[en fr fr-CA fr-FR de de-AT de-CH es]
I18n.default_locale = :en
I18n.backend.class.include(I18n::Backend::Fallbacks)
fixtures = ActionView::FixtureResolver.new(
 "products/form.fr-CA.html.erb" => 'CA<%= render partial: "products/label", locals: { value: value } %>',
 "products/form.fr.html.erb" => 'FR<%= render partial: "products/label", locals: { value: value } %>',
 "products/form.html.erb" => 'base<%= render partial: "products/label", locals: { value: value } %>',
 "products/_label.fr-CA.text.erb" => "wrong format",
 "products/_label.fr.html.erb" => 'fr:<%= value %>',
 "products/_label.en.html.erb" => 'en:<%= value %>',
 "products/_label.html.erb" => "wrong default",
 "products/_label.de-AT.html.erb" => 'at:<%= value %>',
 "layouts/application.de-AT.html.erb" => 'AT[<%= yield %>]',
 "layouts/application.de.html.erb" => 'DE[<%= yield %>]',
 "layouts/application.en.html.erb" => 'en[<%= yield %>]',
 "layouts/application.html.erb" => 'base[<%= yield %>]'
)
klass = ActionView::Base.with_empty_template_cache
%i[fr-CA fr-FR de-AT de-CH es en].each do |locale|
 I18n.with_locale(locale) do
  view = klass.with_view_paths([fixtures])
  puts view.render(template: "products/form", layout: "layouts/application", formats: [:html], locals: {value: "A&B"})
 end
end
`
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/actionview/lib", "-I"+root+"/activesupport/lib", "-I"+root+"/actionpack/lib", "-e", ruby)
	out, err := cmd.CombinedOutput()
	if err != nil || string(out) != regionalPages(t) {
		t.Fatalf("Rails: %s %v", out, err)
	}
}

// Hold the French reload at the final file. A request that started
// before publication can still render its original page and partial.
type pausedLayout struct {
	fs.FS
	entered, resume chan struct{}
}

func (p pausedLayout) Open(name string) (fs.File, error) {
	if name == "layouts/application.en.html.grail" {
		close(p.entered)
		<-p.resume
	}
	return p.FS.Open(name)
}

func TestRegionalReload(t *testing.T) {
	binding := web.WithLayout(editor, "layouts/application")
	fr := []string{"fr-CA", "fr", "en"}
	french, err := web.LoadViews(localizedHTML{regionalSource(), fr}, binding)
	if err != nil {
		t.Fatal(err)
	}
	english, err := web.LoadViews(localizedHTML{regionalSource(), []string{"en"}}, binding)
	if err != nil {
		t.Fatal(err)
	}
	check := func(s *web.ViewSnapshot, want string) {
		t.Helper()
		body, err := editor.Render(s, &productsController{}, &productEditor{Version: "A&B"})
		if err != nil || string(body) != want {
			t.Errorf("got %q %v, want %q", body, err, want)
		}
	}
	before := french.Snapshot()
	next := regionalSource()
	delete(next, "templates/products/form.fr-CA.html.grail")
	next["templates/products/_label.fr.html.grail"].Data = []byte(`new:{{ data }}`)
	next["layouts/application.en.html.grail"].Data = []byte(`changed[{{ data }}]`)
	pause := pausedLayout{next, make(chan struct{}), make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- french.Reload(localizedHTML{pause, fr}) }()
	select {
	case <-pause.entered:
	case err := <-done:
		t.Fatal("skipped layout", err)
	}
	check(french.Snapshot(), "en[CAfr:A&amp;B]")
	check(english.Snapshot(), "en[baseen:A&amp;B]")
	close(pause.resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	check(before, "en[CAfr:A&amp;B]")
	check(english.Snapshot(), "en[baseen:A&amp;B]")
	current := french.Snapshot()
	check(current, "changed[FRnew:A&amp;B]")
	// A broken regional file must not silently select the language default.
	for _, bad := range []*fstest.MapFile{{Data: []byte("{{ data.Missing }}")}, {Mode: fs.ModeDir}} {
		next["templates/products/form.fr-CA.html.grail"] = bad
		if err := french.Reload(localizedHTML{next, fr}); err == nil || french.Snapshot() != current {
			t.Fatalf("bad translation replaced the last good revision: %v", err)
		}
	}
}

func BenchmarkEditorLookup(b *testing.B) {
	for _, tc := range []struct {
		name  string
		files fs.FS
	}{
		{"explicit", files}, {"regional", localizedHTML{files, []string{"fr-CA", "fr", "en"}}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := web.LoadViews(tc.files, editor); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
