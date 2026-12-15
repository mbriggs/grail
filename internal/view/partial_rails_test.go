package view

import (
	"os"
	"os/exec"
	"testing"
)

// Keep the Go fixture runnable even without the Rails checkout.
func TestRailsPartialScope(t *testing.T) {
	root := os.Getenv("GRAIL_RAILS_ROOT")
	if root == "" {
		t.Skip("set GRAIL_RAILS_ROOT for the Action View comparison")
	}
	const ruby = `
require "action_view"
require "action_view/testing/resolvers"
fixtures = ActionView::FixtureResolver.new(
  "items/_row.html.erb" => '<section title="<%= title %>"><% unless title.empty? %><%= yield %><% end %><%= title %></section>',
  "shared/_label.html.erb" => '<%= text %><%= "<foo>" %>'
)
view = ActionView::Base.with_empty_template_cache.with_view_paths([fixtures])
page = '<% groups.each do |name, items| %><%= render layout: "items/row", locals: { title: name } do %><% items.each do |item| %><%= render partial: "shared/label", locals: { text: item + name } %><% end %><% end %><% end %>'
print view.render(inline: page, locals: { groups: [["A&", ["x","y"]], ["", ["hidden"]]] })
`
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/actionview/lib", "-I"+root+"/activesupport/lib", "-I"+root+"/actionpack/lib", "-e", ruby)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Action View: %v: %s", err, out)
	}
	if got := renderPartialScope(t); string(got) != string(out) {
		t.Fatalf("Grail %q, Rails %q", got, out)
	}
}
