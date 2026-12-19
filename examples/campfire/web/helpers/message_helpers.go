// Package helpers supplies stateless template helpers for Campfire.
package helpers

import (
	"html/template"
	"strconv"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/internal/rendercache"
	"github.com/mbriggs/grail/web"
)

type MessageHelper struct{}

const (
	AppendPost  = web.View[MessageHelper, chat.Post]("messages/create.html.grail")
	ReplacePost = web.View[MessageHelper, chat.Post]("messages/update.html.grail")
	RemovePost  = web.View[MessageHelper, int64]("messages/destroy.html.grail")
	AppendBoost = web.View[MessageHelper, chat.Reaction]("boosts/create.html.grail")
	RemoveBoost = web.View[MessageHelper, chat.Reaction]("boosts/destroy.html.grail")
)

func (MessageHelper) EditMessageFrame(id int64) string {
	return "edit_message_" + strconv.FormatInt(id, 10)
}

func (MessageHelper) UserTitle(name, bio string) string {
	return accounts.UserTitle(name, bio)
}

func (MessageHelper) Permalink(post chat.Post) string {
	return paths.AtMessage(post.RoomID, post.ID)
}

func (MessageHelper) MessagePath(post chat.Post) string {
	return RoomMessages(post.RoomID).Show(post.ID)
}

func (MessageHelper) EditMessagePath(post chat.Post) string {
	return RoomMessages(post.RoomID).Edit(post.ID)
}

func (h MessageHelper) AttachmentPath(post chat.Post) string {
	return h.MessagePath(post) + "/attachment?file=" + post.FileID
}

func (MessageHelper) UserPath(id int64) string { return UserHelper{}.UserPath(id) }

func (MessageHelper) BoostPaths(message int64) web.Paths {
	return web.Paths("/"+paths.BoostParent).Nested(message, paths.Boosts)
}

func RoomMessages(room int64) web.Paths {
	return web.Paths("/"+paths.Rooms).Nested(room, paths.Messages)
}

var MessageCard = web.Fragment[MessageHelper, chat.Post]{Entry: "messages/_message.html.grail", Revision: "once/message/v1"}
var messageCards = rendercache.New()

func RenderCards(c web.PinnedViews, card web.Fragment[MessageHelper, chat.Post], posts []chat.Post) (template.HTML, error) {
	return card.Collection(c, messageCards, posts, chat.Post.PresentationKey)
}

type editorPrompts struct {
	RoomID   int64
	HasEmoji bool
}

func (MessageHelper) Prompts(roomID int64, hasEmoji bool) editorPrompts {
	return editorPrompts{roomID, hasEmoji}
}

type reaction struct{ Emoji, Name string }

func (MessageHelper) Reactions() []reaction {
	return []reaction{
		{"👍", "Thumbs up"}, {"👏", "Clapping"}, {"👋", "Waving hand"}, {"💪", "Muscle"},
		{"❤️", "Red heart"}, {"😂", "Face with tears of joy"}, {"🎉", "Party popper"}, {"🔥", "Fire"},
	}
}
