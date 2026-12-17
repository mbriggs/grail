package view

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/internal/testcases"
)

// Keep the Go fixture runnable even without the Rails checkout.
func actionView(t *testing.T, ruby string) string {
	t.Helper()
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/actionview/lib", "-I"+root+"/activesupport/lib", "-I"+root+"/actionpack/lib", "-e", ruby)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Action View: %v: %s", err, out)
	}
	return string(out)
}

func TestRailsPartialScope(t *testing.T) {
	const ruby = `
require "action_view"
require "action_view/testing/resolvers"
fixtures = ActionView::FixtureResolver.new(
  "items/_frame.html.erb" => '<%= render "items/icon" %><b><%= yield %></b>',
  "items/_icon.html.erb" => '<i></i>',
  "items/_row.html.erb" => '<section title="<%= title %>"><% unless title.empty? %><%= yield %><% end %><%= title %></section>',
  "shared/_label.html.erb" => '<%= text %><%= "<foo>" %>'
)
view = ActionView::Base.with_empty_template_cache.with_view_paths([fixtures])
page = '<% groups.each do |name, items| %><%= render layout: "items/row", locals: { title: name } do %><% items.each do |item| %><%= render partial: "shared/label", locals: { text: item + name } %><% end %><% end %><% end %>'
print view.render(inline: page, locals: { groups: [["A&", ["x","y"]], ["", ["hidden"]]] })
print view.render(inline: '<%= render layout: "items/frame" do %><%= name %><% end %>', locals: {name: "<A>"})
`
	out := actionView(t, ruby)
	if got := string(renderPartialScope(t)) + string(renderWithoutInput(t)); got != out {
		t.Fatalf("Grail %q, Rails %q", got, out)
	}
}

type renderProbe struct {
	stop  string
	trace []string
}

func (p *renderProbe) Visit(site string) (string, error) {
	p.trace = append(p.trace, site)
	if site == p.stop {
		return "", failed
	}
	return site, nil
}

// Fail on either side of yield and inside its nested partial. Reuse the
// receiver and compiled templates to expose leftover output or block state.
func partialFailures(t *testing.T) string {
	t.Helper()
	const page Entry[*renderProbe, string] = "items/show.html.grail"
	files := partialFiles(`prefix{% render "row", data do %}{% render "label", data %}{% end %}suffix`,
		`[{{ view.Visit("before") }}{% yield %}{{ view.Visit("after") }}]`)
	files["items/_label.html.grail"] = &fstest.MapFile{Data: []byte(`{{ view.Visit("inside") }}`)}
	set, err := Load(files, page)
	if err != nil {
		t.Fatal(err)
	}
	p := &renderProbe{}
	var results []string
	for _, stop := range []string{"before", "inside", "after"} {
		p.stop, p.trace = stop, nil
		got, err := page.Render(set.Snapshot(), p, "")
		if !errors.Is(err, failed) || got != "" {
			t.Fatalf("%s: %q, %v", stop, got, err)
		}
		trace := strings.Join(p.trace, ",")
		p.stop = ""
		got, err = page.Render(set.Snapshot(), p, "")
		if err != nil {
			t.Fatal(err)
		}
		results = append(results, trace+"="+string(got))
	}
	return strings.Join(results, "\n")
}

func TestPartialFailures(t *testing.T) {
	const want = `before=prefix[beforeinsideafter]suffix
before,inside=prefix[beforeinsideafter]suffix
before,inside,after=prefix[beforeinsideafter]suffix`
	if got := partialFailures(t); got != want {
		t.Fatal(got)
	}
}

func TestRailsPartialFailures(t *testing.T) {
	const ruby = `
require "action_view"
require "action_view/testing/resolvers"
fixtures = ActionView::FixtureResolver.new(
  "items/_row.html.erb" => '[<%= visit("before") %><%= yield %><%= visit("after") %>]',
  "items/_label.html.erb" => '<%= visit("inside") %>'
)
view = ActionView::Base.with_empty_template_cache.with_view_paths([fixtures])
page = 'prefix<%= render layout: "items/row" do %><%= render partial: "items/label" %><% end %>suffix'
trace = []
failure = RuntimeError.new("failed")
stop = nil
view.define_singleton_method(:visit) do |site|
  trace << site
  raise failure if site == stop
  site
end
print %w[before inside after].map { |site|
  trace.clear
  stop = site
  begin
    view.render(inline: page)
    raise "expected a rendering error"
  rescue ActionView::Template::Error => e
    raise unless e.cause.equal?(failure)
  end
  stop = nil
  trace.join(",") + "=" + view.render(inline: page)
}.join("\n")
`
	got, want := partialFailures(t), actionView(t, ruby)
	if got != want {
		t.Fatalf("Grail %q, Rails %q", got, want)
	}
}
