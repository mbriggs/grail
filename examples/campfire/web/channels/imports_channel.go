package channels

import (
	"context"
	"encoding/json/jsontext"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/chat"
)

// ImportStream subscribes the progress page. Its frame is called import. The
// channel has one topic and checks the reader itself, so the page signs no name.
type ImportStream struct{}

func (ImportStream) SignedStream() (channel, name string, err error) {
	return "ImportsChannel", "", nil
}

// Each administrator loads the frame again, since retry forms and the final
// redirect differ between them.
func (c connection) importsChannel(ctx context.Context, _ jsontext.Value) (actioncable.Channel, error) {
	if err := c.adminAccess(ctx); err != nil {
		return actioncable.Channel{}, err
	}
	sub, err := c.listener.Subscribe(ctx, chat.ImportTopic)
	if err != nil {
		return actioncable.Channel{}, err
	}
	return actioncable.StreamFrom(sub, func(ctx context.Context, _ cable.Message) (any, error) {
		return `<turbo-stream action="reload" target="import"></turbo-stream>`, c.adminAccess(ctx)
	})
}
