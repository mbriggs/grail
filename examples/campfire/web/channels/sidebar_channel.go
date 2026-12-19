package channels

import (
	"context"
	"encoding/json"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/examples/campfire/chat"
)

// The client never selects the user whose room list it observes.
func (c connection) sidebarChannel(ctx context.Context, _ json.RawMessage) (actioncable.Channel, error) {
	return actioncable.Forward[string](ctx, c.listener, chat.DirectoryTopic(c.user), c.check)
}
