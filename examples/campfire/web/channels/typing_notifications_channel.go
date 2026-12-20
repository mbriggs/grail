package channels

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/examples/campfire/chat"
)

func (c connection) typingNotificationsChannel(ctx context.Context, room int64) (actioncable.Channel, error) {
	session := c.roomSession(room)
	ch, err := actioncable.Forward[jsontext.Value](ctx, c.listener, chat.TypingTopic(room), c.roomAccess(session))
	if err != nil {
		return actioncable.Channel{}, err
	}
	notify := func(typing bool) actioncable.Action {
		return c.action(func(ctx context.Context, db *sql.DB) error {
			return chat.NotifyTyping(ctx, db, session, typing)
		})
	}
	ch.Actions = map[string]actioncable.Action{"start": notify(true), "stop": notify(false)}
	return ch, nil
}
