package web_test

import (
	"context"
	"fmt"
	"io/fs"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/view"
	"github.com/mbriggs/grail/web"
)

type applicationController struct{ web.Controller }
type CatalogController struct{ applicationController }
type LayoutHelper struct{}
type APIItemsController struct {
	LayoutHelper
	CatalogController
}
type settingsController struct{ web.Controller }

func layoutName(t *testing.T, mask int, controller, override string) string {
	t.Helper()
	files := fstest.MapFS{"item.html.grail": {Data: []byte("body")}}
	for i, name := range []string{"application", "catalog", "api_items", "compact", "print"} {
		if i >= 3 || mask&(1<<i) != 0 {
			files["layouts/"+name+".html.grail"] = &fstest.MapFile{Data: []byte(name + ":{{ data }}")}
		}
	}
	page := web.Page("item", func(*APIItemsController, context.Context) (string, error) { return "", nil })
	for _, choice := range []string{controller, override} {
		switch choice {
		case "":
		case "-":
			page = page.WithoutLayout()
		default:
			page = page.WithLayout("layouts/" + choice)
		}
	}
	var c APIItemsController
	views, err := web.LoadViews(files, page)
	if err != nil {
		t.Fatal(err)
	}
	c.Views = views
	w := httptest.NewRecorder()
	web.Action(c, page.Run).ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
	if w.Code != 200 || !strings.HasSuffix(w.Body.String(), "body") {
		t.Fatal(w.Code, w.Body.String())
	}
	return strings.TrimSuffix(strings.TrimSuffix(w.Body.String(), "body"), ":")
}

func TestLayoutPriority(t *testing.T) {
	run := testcases.Expect(t, 8*3*3)
	for mask, convention := range []string{"", "application", "catalog", "catalog", "api_items", "api_items", "api_items", "api_items"} {
		for _, controller := range []string{"", "compact", "-"} {
			for _, override := range []string{"", "print", "-"} {
				run(fmt.Sprintf("%d/controller=%s/response=%s", mask, controller, override), func(t *testing.T) {
					want := convention
					for _, choice := range []string{controller, override} {
						switch choice {
						case "":
						case "-":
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
	type shared struct{ *CatalogController }
	if _, err := view.ControllerLayout[shared, web.Controller](nil); err == nil {
		t.Fatal("accepted shared request state during binding")
	}
}

func TestAmbiguousLayout(t *testing.T) {
	type ambiguousController struct {
		web.Controller
		CatalogController
	}
	if _, err := view.ControllerLayout[ambiguousController, web.Controller](nil); err == nil {
		t.Fatal("layout selected by field order")
	}
}

func TestLayoutFallback(t *testing.T) {
	l, err := view.ControllerLayout[settingsController, web.Controller](func(name string) error {
		if name == "layouts/application" {
			return nil
		}
		return fs.ErrNotExist
	})
	if err != nil || l != "layouts/application" {
		t.Fatalf("fallback %v %v", l, err)
	}
	files := fstest.MapFS{"item.html.grail": {Data: []byte("body")}}
	page := web.Page("item", func(*settingsController, context.Context) (string, error) { return "", nil }).WithLayout("layouts/absent")
	if _, err := web.LoadViews(files, page); err == nil {
		t.Fatal("accepted missing layout")
	}
}

// Use ActionController's renderer to observe the chosen wrapper, including
// the no-layout case. Each availability mask gets a fresh view resolver.
func TestRailsLayoutSelection(t *testing.T) {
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
	out := testcases.RailsFixture(t, []string{"actionpack", "actionview", "activesupport"}, nil, "-e", ruby)
	var want strings.Builder
	for mask := range 8 {
		for _, controller := range []string{"", "compact", "-"} {
			for _, override := range []string{"", "print", "-"} {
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
