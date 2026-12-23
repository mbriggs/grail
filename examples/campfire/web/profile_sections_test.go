package web_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"golang.org/x/net/html"
)

type radioOption struct {
	name, value string
	checked     bool
}

func appearanceOptions(t *testing.T, body string) []radioOption {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var result []radioOption
	for node := range doc.Descendants() {
		if node.Type != html.ElementNode || node.Data != "input" {
			continue
		}
		attrs := make(map[string]string)
		for _, a := range node.Attr {
			attrs[a.Key] = a.Val
		}
		if attrs["type"] == "radio" {
			_, checked := attrs["checked"]
			result = append(result, radioOption{attrs["name"], attrs["value"], checked})
		}
	}
	return result
}

func TestRailsAppearance(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	const ruby = `
require "action_view"
view = ActionView::Base.empty
%w[auto dark light].each do |choice|
  puts %w[light dark auto].map { |v| view.radio_button_tag(:color_scheme, v, v == choice) }.join
end
`
	cmd := testcases.Ruby(t.Context(), "-I"+root+"/actionview/lib", "-I"+root+"/activesupport/lib", "-I"+root+"/actionpack/lib", "-e", ruby)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	controls := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(controls) != 3 {
		t.Fatalf("unexpected Rails controls %q", out)
	}
	db, token, _ := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	for i, choice := range []string{"auto", "dark", "light"} {
		client.SetCookie(requestCookie("color_scheme", choice))
		page := client.Get("/users/me/profile", 200)
		got, want := appearanceOptions(t, page.Body.String()), appearanceOptions(t, controls[i])
		if len(want) != 3 || !slices.Equal(got, want) {
			t.Errorf("%s controls %v, Rails %v", choice, got, want)
		}
	}
}

func TestProfileSections(t *testing.T) {
	t.Parallel()
	db, token, _ := roomMembers(t, "Grace")
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	if _, err := db.ExecContext(t.Context(), "UPDATE users SET bio=? WHERE id=1", "\nFirst"); err != nil {
		t.Fatal(err)
	}
	check := func(shared, direct bool) {
		t.Helper()
		body := client.Get("/users/me/profile", 200).Body.String()
		if !strings.Contains(body, "<title>Ada</title>") || !strings.Contains(body, "\n\nFirst</textarea>") {
			t.Fatal("missing profile title or leading bio newline")
		}
		_, rest, ok := strings.Cut(body, `aria-label="Room notifications"`)
		menu, _, closed := strings.Cut(rest, "</menu>")
		if !ok || !closed || strings.Contains(menu, "<strong>All Talk</strong>") != shared || strings.Contains(menu, "<strong>Grace</strong>") != direct || strings.Contains(menu, `<hr class="separator full-width"`) != (shared && direct) {
			t.Fatalf("unexpected room sections for shared=%v direct=%v", shared, direct)
		}
		want := []radioOption{{"color_scheme", "light", false}, {"color_scheme", "dark", false}, {"color_scheme", "auto", true}}
		if got := appearanceOptions(t, body); !slices.Equal(got, want) {
			t.Errorf("appearance controls %v", got)
		}
	}
	check(true, false)
	if _, err := (chat.RoomChange{Type: chat.Direct, Users: []int64{2}}).Save(t.Context(), events.Store{DB: records}, 1, 0); err != nil {
		t.Fatal(err)
	}
	check(true, true)
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=1 AND room_id=1"); err != nil {
		t.Fatal(err)
	}
	check(false, true)
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=1"); err != nil {
		t.Fatal(err)
	}
	check(false, false)
}
