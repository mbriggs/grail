package web

import (
	"fmt"
	"net/http/httptest"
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
