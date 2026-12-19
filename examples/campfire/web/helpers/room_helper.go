package helpers

import (
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/web"
)

type RoomHelper struct{}

func (RoomHelper) DirectRoomsPath() string   { return string(RoomForms(chat.Direct)) }
func (RoomHelper) NewDirectRoomPath() string { return RoomForms(chat.Direct).New() }
func (RoomHelper) NewOpenRoomPath() string   { return RoomForms(chat.Open).New() }

var roomSegments = map[string]string{chat.Open: "opens", chat.Closed: "closeds", chat.Direct: "directs"}

func RoomSegment(kind string) string { return roomSegments[kind] }

func RoomForms(kind string) web.Paths { return web.Paths("/" + paths.Rooms + "/" + RoomSegment(kind)) }

func (RoomHelper) RoomSettings(kind string, id int64) string {
	return RoomForms(kind).Edit(id)
}
