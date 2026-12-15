package web

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"grail/examples/campfire/chat"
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
		if err := c.render(w, profileAction.Entry, profileRooms(*c.user, tc.rooms)); err != nil {
			t.Fatal(err)
		}
		if body := w.Body.String(); !strings.Contains(body, "<title>Profile · Campfire</title>") || !strings.Contains(body, `<body class="settings profile">`) {
			t.Fatalf("missing profile layout: %s", body)
		}
		if !strings.Contains(w.Body.String(), `<textarea name="user[bio]">`+"\n\nFirst</textarea>") {
			t.Fatal("lost leading bio newline")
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
				if err := c.render(httptest.NewRecorder(), profileAction.Entry, profileRooms(*c.user, rooms)); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
