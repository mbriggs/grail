package channels

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/examples/campfire/chat"
)

func (c connection) roomMessagesChannel(ctx context.Context, raw jsontext.Value) (actioncable.Channel, error) {
	var params struct {
		Name string `json:"signed_stream_name"`
	}
	if json.Unmarshal(raw, &params) != nil {
		return actioncable.Channel{}, actioncable.ErrReject
	}
	room, err := c.names.Verify(params.Name)
	if err != nil {
		return actioncable.Channel{}, actioncable.ErrReject
	}
	session := c.roomSession(room)
	return actioncable.Forward[string](ctx, c.listener, chat.Topic(room), c.roomAccess(session))
}
