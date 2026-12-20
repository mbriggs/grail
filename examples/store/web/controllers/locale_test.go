package controllers

import (
	"errors"
	"io/fs"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

// Build the suffixes once from shop configuration. Within each locale,
// exhaust the requested variants and then the ordinary HTML template.
func localizedHTML(files fs.FS, locales []string, variants ...string) fs.FS {
	source := htmlSource{files: files}
	for _, locale := range append(slices.Clone(locales), "") {
		if locale != "" {
			locale = "." + locale
		}
		for _, variant := range variants {
			source.suffixes = append(source.suffixes, locale+".html+"+variant+".grail")
		}
		if locale != "" {
			source.suffixes = append(source.suffixes, locale+".html.grail")
		}
	}
	return source
}

type htmlSource struct {
	files    fs.FS
	suffixes []string
}

func (f htmlSource) Open(name string) (fs.File, error) {
	base, ok := strings.CutSuffix(name, ".html.grail")
	if !ok || !fs.ValidPath(name) {
		return f.files.Open(name)
	}
	for _, suffix := range f.suffixes {
		file, err := f.files.Open(base + suffix)
		if !errors.Is(err, fs.ErrNotExist) {
			return file, err
		}
	}
	return f.files.Open(name)
}

func regionalSource() fstest.MapFS {
	return fstest.MapFS{
		"products/form.fr.html+phone.grail":        {Data: []byte(`phone{% render "label", data.Version %}`)},
		"products/form.html+phone.grail":           {Data: []byte(`small{% render "label", data.Version %}`)},
		"products/_label.fr.html+phone.grail":      {Data: []byte(`mobile:{{ data }}`)},
		"products/_label.fr.html+tablet.grail":     {Data: []byte(`pad:{{ data }}`)},
		"products/_label.fr-CA.text+phone.grail":   {Data: []byte("wrong format")},
		"layouts/application.en.html+tablet.grail": {Data: []byte(`wide[{{ data }}]`)},
		"products/form.fr-CA.html.grail":           {Data: []byte(`CA{% render "label", data.Version %}`)},
		"products/form.fr.html.grail":              {Data: []byte(`FR{% render "label", data.Version %}`)},
		"products/form.html.grail":                 {Data: []byte(`base{% render "label", data.Version %}`)},
		"products/_label.fr-CA.text.grail":         {Data: []byte("wrong format")},
		"products/_label.fr.html.grail":            {Data: []byte(`fr:{{ data }}`)},
		"products/_label.en.html.grail":            {Data: []byte(`en:{{ data }}`)},
		"products/_label.html.grail":               {Data: []byte("wrong default")},
		"products/_label.de-AT.html.grail":         {Data: []byte(`at:{{ data }}`)},
		"layouts/application.de-AT.html.grail":     {Data: []byte(`AT[{{ data }}]`)},
		"layouts/application.de.html.grail":        {Data: []byte(`DE[{{ data }}]`)},
		"layouts/application.fr-CA.html.jinja":     {Data: []byte("wrong handler")},
		"layouts/application.en.html.grail":        {Data: []byte(`en[{{ data }}]`)},
		"layouts/application.html.grail":           {Data: []byte(`base[{{ data }}]`)},
	}
}

func regionalPages(t *testing.T) string {
	t.Helper()
	var out strings.Builder
	for _, tc := range []struct {
		want              string
		locales, variants []string
	}{
		{locales: []string{"fr-CA", "fr", "en"}, variants: nil, want: "en[CAfr:A&amp;B]"},
		{locales: []string{"fr-FR", "fr", "en"}, variants: nil, want: "en[FRfr:A&amp;B]"},
		{locales: []string{"de-AT", "de", "en"}, variants: nil, want: "AT[baseat:A&amp;B]"},
		{locales: []string{"de-CH", "de", "en"}, variants: nil, want: "DE[baseen:A&amp;B]"},
		{locales: []string{"es", "en"}, variants: nil, want: "en[baseen:A&amp;B]"},
		{locales: []string{"en"}, variants: nil, want: "en[baseen:A&amp;B]"},
		{locales: []string{"fr-CA", "fr", "en"}, variants: []string{"phone", "tablet"}, want: "wide[CAmobile:A&amp;B]"},
		{locales: []string{"fr-CA", "fr", "en"}, variants: []string{"tablet", "phone"}, want: "wide[CApad:A&amp;B]"},
		{locales: []string{"fr", "en"}, variants: []string{"tablet", "phone"}, want: "wide[phonepad:A&amp;B]"},
		{locales: []string{"de-AT", "de", "en"}, variants: []string{"tablet", "phone"}, want: "AT[smallat:A&amp;B]"},
		{locales: []string{"fr", "en"}, variants: []string{"watch"}, want: "en[FRfr:A&amp;B]"},
	} {
		source := localizedHTML(regionalSource(), tc.locales, tc.variants...)
		views, err := web.LoadViews(source, web.WithLayout(editor, "layouts/application"))
		if err != nil {
			t.Fatal(err)
		}
		got, err := editor.Render(views.Snapshot(), &ProductsController{}, &productEditor{Version: "A&B"})
		if err != nil || string(got) != tc.want {
			t.Fatalf("%v %v: %q %v", tc.locales, tc.variants, got, err)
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
 "products/form.fr.html+phone.erb" => 'phone<%= render partial: "products/label", locals: { value: value } %>',
 "products/form.html+phone.erb" => 'small<%= render partial: "products/label", locals: { value: value } %>',
 "products/_label.fr.html+phone.erb" => 'mobile:<%= value %>',
 "products/_label.fr.html+tablet.erb" => 'pad:<%= value %>',
 "products/_label.fr-CA.text+phone.erb" => "wrong format",
 "layouts/application.en.html+tablet.erb" => 'wide[<%= yield %>]',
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
cases = %i[fr-CA fr-FR de-AT de-CH es en].map { |locale| [locale, []] }
cases.concat([[:"fr-CA", %i[phone tablet]], [:"fr-CA", %i[tablet phone]],
              [:fr, %i[tablet phone]], [:"de-AT", %i[tablet phone]], [:fr, [:watch]]])
cases.each do |locale, variants|
 I18n.with_locale(locale) do
  view = klass.with_view_paths([fixtures])
  view.lookup_context.variants = variants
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
	french, err := web.LoadViews(localizedHTML(regionalSource(), fr, "phone"), binding)
	if err != nil {
		t.Fatal(err)
	}
	english, err := web.LoadViews(localizedHTML(regionalSource(), []string{"en"}), binding)
	if err != nil {
		t.Fatal(err)
	}
	check := func(s *web.ViewSnapshot, want string) {
		t.Helper()
		body, err := editor.Render(s, &ProductsController{}, &productEditor{Version: "A&B"})
		if err != nil || string(body) != want {
			t.Errorf("got %q %v, want %q", body, err, want)
		}
	}
	before := french.Snapshot()
	next := regionalSource()
	delete(next, "products/form.fr-CA.html.grail")
	delete(next, "products/form.fr.html+phone.grail")
	next["products/_label.fr.html+phone.grail"].Data = []byte(`new:{{ data }}`)
	next["layouts/application.en.html.grail"].Data = []byte(`changed[{{ data }}]`)
	pause := pausedLayout{next, make(chan struct{}), make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- french.Reload(localizedHTML(pause, fr, "phone")) }()
	select {
	case <-pause.entered:
	case err := <-done:
		t.Fatal("skipped layout", err)
	}
	check(french.Snapshot(), "en[CAmobile:A&amp;B]")
	check(english.Snapshot(), "en[baseen:A&amp;B]")
	close(pause.resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	check(before, "en[CAmobile:A&amp;B]")
	check(english.Snapshot(), "en[baseen:A&amp;B]")
	current := french.Snapshot()
	check(current, "changed[FRnew:A&amp;B]")
	// Only absence allows fallback at either level.
	for _, name := range []string{"products/form.fr-CA.html.grail", "products/form.fr.html+phone.grail"} {
		for _, bad := range []*fstest.MapFile{{Data: []byte("{{ data.Missing }}")}, {Mode: fs.ModeDir}} {
			next[name] = bad
			if err := french.Reload(localizedHTML(next, fr, "phone")); err == nil || french.Snapshot() != current {
				t.Fatalf("bad translation replaced the last good revision: %v", err)
			}
		}
		delete(next, name)
	}
}

func BenchmarkEditorLookup(b *testing.B) {
	files, err := fs.Sub(webtest.Files(b), "views")
	if err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		files fs.FS
		name  string
	}{
		{name: "explicit", files: files}, {name: "regional", files: localizedHTML(files, []string{"fr-CA", "fr", "en"})},
		{name: "variants", files: localizedHTML(files, []string{"fr-CA", "fr", "en"}, "phone", "tablet")},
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
