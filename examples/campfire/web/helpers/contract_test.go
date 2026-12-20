package helpers

import (
	"testing"

	"github.com/mbriggs/grail/examples/campfire/chat"
)

func TestPostPermalink(t *testing.T) {
	if got := (MessageHelper{}).Permalink(chat.Post{RoomID: 7, ID: 13}); got != "/rooms/7/@13" {
		t.Fatal(got)
	}
}
