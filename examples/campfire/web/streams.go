package web

import (
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/web"
)

// MessageStreams binds the three room events to one template revision.
type MessageStreams struct {
	Append  chat.AppendPost
	Replace chat.ReplacePost
	Remove  chat.RemovePost
}

// LoadMessageStreams loads the same templates for jobs without a request.
func LoadMessageStreams() MessageStreams {
	snapshot := web.MustLoadApplicationViews(files, developmentViews(), helpers.AppendPost, helpers.ReplacePost, helpers.RemovePost).Snapshot()
	return MessageStreams{
		Append:  web.Renderer(snapshot, helpers.AppendPost),
		Replace: web.Renderer(snapshot, helpers.ReplacePost),
		Remove:  web.Renderer(snapshot, helpers.RemovePost),
	}
}
