package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web"
	"golang.org/x/net/html"
)

func profileFixture(n int) (*profileController, []chat.Room) {
	c := &profileController{user: &chat.User{Name: "A & B", Bio: "<script>"}}
	c.Request = httptest.NewRequest("GET", profilePath, nil)
	rooms := make([]chat.Room, n)
	for i := range rooms {
		rooms[i] = chat.Room{ID: int64(i + 1), Kind: "open", Name: fmt.Sprintf("Tea & <%d>", i)}
		if i%3 == 0 {
			rooms[i].Kind = "direct"
		}
	}
	return c, rooms
}

func (c profileController) render(w http.ResponseWriter, data profileData) error {
	c.Alert = profileAlert.take(w, c.Request)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	return profileViews.Snapshot().Execute(w, "profile.html.grail", &c, data)
}

type radioOption struct {
	name, value string
	checked     bool
}

// Compare successful controls, excluding Rails-generated IDs. Labels
// wrap the controls in Campfire and are exercised by name in Chromium.
func radioOptions(t *testing.T, body string) []radioOption {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var options []radioOption
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode || n.Data != "input" {
			continue
		}
		attrs := make(map[string]string)
		for _, attr := range n.Attr {
			attrs[attr.Key] = attr.Val
		}
		if attrs["type"] == "radio" {
			_, checked := attrs["checked"]
			options = append(options, radioOption{attrs["name"], attrs["value"], checked})
		}
	}
	return options
}

func TestRailsAppearance(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	const ruby = `
require "action_view"
view = ActionView::Base.empty
%w[light dark auto].each { |v| puts view.radio_button_tag(:color_scheme, v, v == "auto") }
`
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/actionview/lib", "-I"+root+"/activesupport/lib", "-I"+root+"/actionpack/lib", "-e", ruby)
	body, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(body))
	}
	c, rooms := profileFixture(0)
	w := httptest.NewRecorder()
	if err := c.render(w, profileRooms(*c.user, rooms)); err != nil {
		t.Fatal(err)
	}
	if got, want := radioOptions(t, w.Body.String()), radioOptions(t, string(body)); !slices.Equal(got, want) {
		t.Fatalf("got %v, Rails %v", got, want)
	}
}

func TestProfileSections(t *testing.T) {
	c, rooms := profileFixture(2)
	c.user.Bio = "\nFirst"
	for _, tc := range []struct {
		rooms          []chat.Room
		shared, direct bool
	}{
		{nil, false, false},
		{rooms[:1], false, true},
		{rooms[1:], true, false},
		{rooms, true, true},
	} {
		w := httptest.NewRecorder()
		if err := c.render(w, profileRooms(*c.user, tc.rooms)); err != nil {
			t.Fatal(err)
		}
		if body := w.Body.String(); !strings.Contains(body, "<title>Profile · Campfire</title>") || !strings.Contains(body, `<body class="settings profile">`) {
			t.Fatalf("missing profile layout: %s", body)
		}
		if !strings.Contains(w.Body.String(), `<textarea name="user[bio]">`+"\n\nFirst</textarea>") {
			t.Fatal("lost leading bio newline")
		}
		want := []radioOption{{"color_scheme", "light", false}, {"color_scheme", "dark", false}, {"color_scheme", "auto", true}}
		if got := radioOptions(t, w.Body.String()); !slices.Equal(got, want) {
			t.Fatalf("appearance controls %v", got)
		}
		_, nav, ok := strings.Cut(w.Body.String(), `aria-label="Your rooms">`)
		if !ok || strings.Contains(nav, "<h2>Rooms</h2>") != tc.shared || strings.Contains(nav, "<h2>Direct conversations</h2>") != tc.direct || strings.Contains(nav, "<hr>") != (tc.shared && tc.direct) {
			t.Errorf("shared=%v direct=%v: %s", tc.shared, tc.direct, nav)
		}
	}
}

func BenchmarkProfileRender(b *testing.B) {
	for _, n := range []int{0, 50} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			c, rooms := profileFixture(n)
			b.ReportAllocs()
			for b.Loop() {
				if err := c.render(httptest.NewRecorder(), profileRooms(*c.user, rooms)); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkProfileResponse(b *testing.B) {
	for _, n := range []int{0, 50} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			c, rooms := profileFixture(n)
			b.ReportAllocs()
			var w *httptest.ResponseRecorder
			for b.Loop() {
				w = httptest.NewRecorder()
				err := web.Send(c.Request.Context(), w, func(out http.ResponseWriter) error {
					return c.render(out, profileRooms(*c.user, rooms))
				})
				if err != nil {
					b.Fatal(err)
				}
			}
			if w.Code != http.StatusOK || !strings.HasSuffix(w.Body.String(), "</html>") {
				b.Fatal(w.Code, w.Body.String())
			}
		})
	}
}
