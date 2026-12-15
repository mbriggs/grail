package dispatch

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"testing"

	"grail/internal/testcases"
	"grail/web"
)

type applicationController struct{ web.Controller }
type catalogController struct{ applicationController }
type layoutHelper struct{}
type APIItemsController struct {
	layoutHelper
	catalogController
}
type settingsController struct{ web.Controller }

func available(mask int) func(string) error {
	return func(name string) error {
		if name == "layouts/print" || name == "layouts/compact" {
			return nil
		}
		for i, base := range []string{"application", "catalog", "api_items"} {
			if mask&(1<<i) != 0 && name == "layouts/"+base {
				return nil
			}
		}
		return fs.ErrNotExist
	}
}

func layoutName(t *testing.T, mask int, controller, override string) string {
	t.Helper()
	picked, err := layout[APIItemsController](available(mask), controller, override)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimPrefix(picked, "layouts/")
}

func TestLayoutPriority(t *testing.T) {
	run := testcases.Expect(t, 8*3*3)
	for mask, convention := range []string{"", "application", "catalog", "catalog", "api_items", "api_items", "api_items", "api_items"} {
		for _, controller := range []string{"", "compact", NoLayout} {
			for _, override := range []string{"", "print", NoLayout} {
				run(fmt.Sprintf("%d/controller=%s/response=%s", mask, controller, override), func(t *testing.T) {
					want := convention
					for _, choice := range []string{controller, override} {
						switch choice {
						case "":
						case NoLayout:
							want = ""
						default:
							want = choice
						}
					}
					if got := layoutName(t, mask, controller, override); got != want {
						t.Errorf("got %q, want %q", got, want)
					}
				})
			}
		}
	}
}

func TestSharedLayoutParent(t *testing.T) {
	type shared struct{ *catalogController }
	if _, err := layout[shared](available(7), "", NoLayout); err == nil {
		t.Fatal("accepted shared request state during binding")
	}
}

func TestAmbiguousLayout(t *testing.T) {
	type ambiguousController struct {
		web.Controller
		catalogController
	}
	if _, err := layout[ambiguousController](available(7), "", ""); err == nil {
		t.Fatal("layout selected by field order")
	}
}

func TestLayoutFallback(t *testing.T) {
	l, err := layout[settingsController](available(1), "", "")
	if err != nil || l != "layouts/application" {
		t.Fatalf("fallback %v %v", l, err)
	}
	for _, pair := range [][2]string{{"absent", ""}, {"compact", "absent"}} {
		if _, err := layout[settingsController](available(1), pair[0], pair[1]); err == nil {
			t.Fatalf("accepted %q", pair)
		}
	}
}

// Use ActionController's renderer to observe the chosen wrapper, including
// the no-layout case. Each availability mask gets a fresh view resolver.
func TestRailsLayoutSelection(t *testing.T) {
	root := os.Getenv("GRAIL_RAILS_ROOT")
	if root == "" {
		t.Skip("set GRAIL_RAILS_ROOT for Action View layout selection")
	}
	const ruby = `
require "action_controller"
require "action_view"
require "action_view/testing/resolvers"
class ApplicationController < ActionController::Base; end
class CatalogController < ApplicationController; end
class APIItemsController < CatalogController; end
8.times do |mask|
  paths = { "item.html.erb" => "body", "layouts/print.html.erb" => "print:<%= yield %>", "layouts/compact.html.erb" => "compact:<%= yield %>" }
  %w[application catalog api_items].each_with_index do |name,i|
    paths["layouts/#{name}.html.erb"] = "#{name}:<%= yield %>" if mask[i] == 1
  end
  APIItemsController.view_paths = [ActionView::FixtureResolver.new(paths)]
  [nil,"compact",false].each do |choice|
    APIItemsController.layout choice
    [{}, {layout: "print"}, {layout: false}].each do |option|
      puts APIItemsController.render(template: "item", **option)
    end
  end
end
`
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/actionpack/lib", "-I"+root+"/actionview/lib", "-I"+root+"/activesupport/lib", "-e", ruby)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var want strings.Builder
	for mask := range 8 {
		for _, controller := range []string{"", "compact", NoLayout} {
			for _, override := range []string{"", "print", NoLayout} {
				if name := layoutName(t, mask, controller, override); name != "" {
					want.WriteString(name + ":")
				}
				want.WriteString("body\n")
			}
		}
	}
	if string(out) != want.String() {
		t.Fatalf("Rails %q, Grail %q", out, want.String())
	}
}
