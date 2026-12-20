package web_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/view"
	"github.com/mbriggs/grail/web"
)

type storiesController struct {
	web.Controller
	view.Content
	wait func()
}

func (c *storiesController) Pause() string         { c.wait(); return "" }
func (c *storiesController) Fail() (string, error) { return "", errors.New("layout failed") }

type contribution struct {
	Name, Text string
	Flush      bool
}

var story = Page[storiesController, []contribution]{Entry: "views/story.html.grail"}

func storyFiles() fstest.MapFS {
	return fstest.MapFS{
		"views/story.html.grail":               {Data: []byte(`<main>{% for item in data %}{% render "slot", item %}{% end %}story</main>`)},
		"views/_slot.html.grail":               {Data: []byte(`{% if data.Flush %}{% view.Replace(data.Name) do %}<b>{{ data.Text }}</b>{% end %}{% else %}{% view.Append(data.Name) do %}<b>{{ data.Text }}</b>{% end %}{% end %}`)},
		"views/layouts/application.html.grail": {Data: []byte(`<title>{% if view.PageTitle() != "" %}{{ view.PageTitle() }} · {% end %}App</title>{{ view.Section("head") }}{{ data }}{{ view.Section("footer") }}`)},
	}
}

func TestContentHistories(t *testing.T) {
	set, err := view.Load(storyFiles(), HTML(story, "views", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	run := testcases.Expect(t, 256)
	for mask := range 256 {
		run(fmt.Sprintf("%04o", mask), func(t *testing.T) {
			var input []contribution
			for i := range 4 {
				op := mask >> (2 * i)
				input = append(input, contribution{[]string{"head", "footer"}[op&1], string(rune('a'+i)) + "<&", op&2 != 0})
			}
			// Walk backwards until each slot's most recent replacement.
			section := func(name string) string {
				var out string
				for i := len(input) - 1; i >= 0; i-- {
					if input[i].Name == name {
						out = fmt.Sprintf("<b>%c&lt;&amp;</b>", 'a'+i) + out
						if input[i].Flush {
							break
						}
					}
				}
				return out
			}
			want := "<title>App</title>" + section("head") + "<main>story</main>" + section("footer")
			body, err := story.Render(set.Snapshot(), &storiesController{}, input)
			if err != nil || string(body) != want {
				t.Fatalf("got %q %v want %q", body, err, want)
			}
		})
	}
}

func nestedContent(t *testing.T) string {
	t.Helper()
	files := storyFiles()
	files["views/story.html.grail"].Data = []byte(`{{ view.Title("</title>&") }}{% view.Append("footer") do %}outer{% render "slot", data.Name %}{% end %}<main>{{ data.Text }}</main>`)
	files["views/_slot.html.grail"].Data = []byte(`{% view.Append("footer") do %}<i>{{ data }}</i>{% end %}`)
	entry := Page[storiesController, contribution]{Entry: "views/story.html.grail"}
	set, err := view.Load(files, HTML(entry, "views", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	c := new(storiesController)
	c.Title("earlier")
	got, err := entry.Render(set.Snapshot(), c, contribution{Name: "<&", Text: "<script>"})
	if err != nil {
		t.Fatal(err)
	}
	return string(got)
}

func TestNestedContent(t *testing.T) {
	if got := nestedContent(t); got != "<title>&lt;/title&gt;&amp; · App</title><main>&lt;script&gt;</main><i>&lt;&amp;</i>outer" {
		t.Fatal(got)
	}
}

func TestRailsNamedContent(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	const ruby = `
require "action_view"
require "action_view/testing/resolvers"
fixtures = ActionView::FixtureResolver.new(
 "layouts/application.html.erb" => '<title><%= yield :title %> · App</title><%= yield %><%= yield :footer %>',
 "stories/_slot.html.erb" => '<% content_for :footer do %><i><%= "<&" %></i><% end %>',
 "stories/show.html.erb" => '<% content_for :title, "earlier" %><% content_for :title, flush: true do %><%= "</title>&" %><% end %><% content_for :footer do %>outer<%= render "stories/slot" %><% end %><main><%= "<script>" %></main>'
)
view = ActionView::Base.with_empty_template_cache.with_view_paths([fixtures])
print view.render(template: "stories/show", layout: "layouts/application")
view.content_for(:title, "</title>&", flush: true)
print "|", view.content_for(:title)
`
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/actionview/lib", "-I"+root+"/activesupport/lib", "-I"+root+"/actionpack/lib", "-e", ruby)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	// Direct string replacement preserves raw HTML in this Rails checkout.
	// Grail title values always follow the escaped ERB block above.
	if got := nestedContent(t); string(out) != got+"|</title>&" {
		t.Fatalf("Rails %q Grail %q", out, got)
	}
}

func TestLayoutReload(t *testing.T) {
	files := storyFiles()
	files["views/story.html.grail"].Data = []byte(`{% render "slot", data %}{{ view.Pause() }}old`)
	files["views/_slot.html.grail"].Data = []byte(`{% view.Append("head") do %}old{% end %}`)
	set, err := view.Load(files, HTML(story, "views", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	entered, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	result := make(chan string, 1)
	go func() {
		c := &storiesController{wait: func() { close(entered); <-resume }}
		body, renderErr := story.Render(set.Snapshot(), c, nil)
		if renderErr != nil {
			result <- renderErr.Error()
			return
		}
		result <- string(body)
	}()
	select {
	case <-entered:
	case got := <-result:
		t.Fatal(got)
	}
	files["views/story.html.grail"].Data = []byte(`{% render "slot", data %}new`)
	files["views/_slot.html.grail"].Data = []byte(`{% view.Append("head") do %}new{% end %}`)
	const path = "views/layouts/stories.html.grail"
	files[path] = &fstest.MapFile{Data: []byte(`{{ view.Section("head") }}:{{ data }}`)}
	// A failed read during replacement must leave the whole tree intact.
	old := set.Snapshot()
	if reloadErr := set.Reload(faultyLayout{files}); !errors.Is(reloadErr, fs.ErrPermission) || set.Snapshot() != old {
		t.Fatalf("failed layout read published a replacement or lost the cause: %v", reloadErr)
	}
	if reloadErr := set.Reload(files); reloadErr != nil {
		t.Fatal(reloadErr)
	}
	// Complete a new request while the old request still owns its head slot.
	body, err := story.Render(set.Snapshot(), &storiesController{}, nil)
	if err != nil || body != "new:new" {
		t.Fatal(body, err)
	}
	release()
	if got := <-result; got != "<title>App</title>oldold" {
		t.Fatal(got)
	}
	last := set.Snapshot()
	for _, broken := range []string{`{{ view.Missing }}`, `{% if %}`, `<a href="`} {
		files[path].Data = []byte(broken)
		if reloadErr := set.Reload(files); reloadErr == nil || set.Snapshot() != last {
			t.Fatalf("accepted %q", broken)
		}
	}
	body, err = story.Render(set.Snapshot(), &storiesController{}, nil)
	if err != nil || body != "new:new" {
		t.Fatal(body, err)
	}
	delete(files, path)
	if reloadErr := set.Reload(files); reloadErr != nil {
		t.Fatal(reloadErr)
	}
	body, err = story.Render(set.Snapshot(), &storiesController{}, nil)
	if err != nil || body != "<title>App</title>newnew" {
		t.Fatal(body, err)
	}
}

type faultyLayout struct{ fs.FS }

func (f faultyLayout) Open(name string) (fs.File, error) {
	if name == "views/layouts/stories.html.grail" {
		return nil, fs.ErrPermission
	}
	return f.FS.Open(name)
}

func TestLayoutFailure(t *testing.T) {
	files := storyFiles()
	if _, err := view.Load(faultyLayout{files}, HTML(story, "views", "", "")); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("layout read: %v", err)
	}
	if _, err := view.Load(files, HTML(story, "views", "absent", "")); err == nil {
		t.Fatal("missing explicit layout")
	}
	files["views/layouts/application.html.grail"].Data = []byte(`<p>{{ data }}{{ view.Section("head") }}</p>{% if view.PageTitle() != "" %}{{ view.Fail() }}{% end %}`)
	set, err := view.Load(files, HTML(story, "views", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	for _, direct := range []bool{false, true} {
		t.Run(fmt.Sprintf("direct=%t", direct), func(t *testing.T) {
			for _, fail := range []bool{true, false} {
				w := httptest.NewRecorder()
				req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
				err := web.Dispatch(w, req, storiesController{}, func(c *storiesController, _ context.Context) (web.Response, error) {
					var input []contribution
					if fail {
						c.Title("private")
						input = []contribution{{Text: "private", Name: "head"}}
					}
					return func(w http.ResponseWriter) error {
						if fail {
							w.Header().Set("Set-Cookie", "flash=x")
							w.Header().Set("Location", "/next")
							w.WriteHeader(303)
						}
						if direct {
							return story.Execute(w, set.Snapshot(), c, input)
						}
						body, err := story.Render(set.Snapshot(), c, input)
						if err != nil && body != "" {
							t.Error("partial body", body)
						}
						_, _ = w.Write([]byte(body))
						return err
					}, nil
				})
				if fail {
					if err == nil || !strings.Contains(err.Error(), "layout failed") || w.Body.Len() != 0 || w.Flushed || w.Code == 303 || len(w.Header()) != 0 {
						t.Fatalf("%v %#v", err, w)
					}
				} else if err != nil || w.Body.String() != "<p><main>story</main></p>" {
					t.Fatal(err, w.Body)
				}
			}
		})
	}
}

func TestPageBindings(t *testing.T) {
	files := storyFiles()
	if _, err := view.Load(files, story, HTML(story, "views", "", "")); err == nil {
		t.Fatal("ambiguous page binding")
	}
	for _, override := range []string{NoLayout, ""} {
		if override == "" {
			delete(files, "views/layouts/application.html.grail")
		}
		set, err := view.Load(files, HTML(story, "views", "", override))
		if err != nil {
			t.Fatal(err)
		}
		body, err := story.Render(set.Snapshot(), &storiesController{}, nil)
		if err != nil || body != "<main>story</main>" {
			t.Fatal(body, err)
		}
	}
}

func TestLayoutReceivers(t *testing.T) {
	files := storyFiles()
	// A second controller sharing the layout must also support section access.
	other := Page[settingsController, string]{Entry: "views/settings.html.grail"}
	files["views/settings.html.grail"] = &fstest.MapFile{Data: []byte("plain")}
	if _, err := view.Load(files, HTML(story, "views", "", ""), HTML(other, "views", "", "")); err == nil || !strings.Contains(err.Error(), "application.html.grail") {
		t.Fatalf("missing section helpers: %v", err)
	}
	files["views/settings.html.grail"].Data = []byte(`{% view.Append("head") do %}unsafe{% end %}`)
	if _, err := view.Load(files, view.Entry[struct{}, string]("views/settings.html.grail")); err == nil || !strings.Contains(err.Error(), "Append") {
		t.Fatalf("standalone capture: %v", err)
	}
}
