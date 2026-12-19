package channels

import (
	"context"
	"encoding/json"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
)

func (c connection) importsChannel(ctx context.Context, _ json.RawMessage) (actioncable.Channel, error) {
	return actioncable.Forward[string](ctx, c.listener, chat.ImportTopic, c.adminAccess)
}

func (c connection) adminAccess(ctx context.Context) error {
	viewer, err := accounts.CurrentViewer(ctx, c.db, c.token)
	if err != nil {
		return roomError(err)
	}
	if viewer.UserID != c.user || !viewer.Administrator {
		return actioncable.ErrReject
	}
	return nil
}
