package chat

import (
	"context"
	"encoding/json/v2"
	"strconv"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/record"
)

func TypingTopic(room int64) string { return "room:" + strconv.FormatInt(room, 10) + ":typing" }

// NotifyTyping derives the author from the live session. Check room access
// in the transaction that publishes the event, even on a long-lived socket.
func NotifyTyping(ctx context.Context, store events.Store, session *accounts.RoomSession, typing bool) error {
	return store.DB.Transaction(ctx, func(tx record.Tx) error {
		name, err := session.Member(ctx, tx)
		if err != nil {
			return err
		}
		action := "stop"
		if typing {
			action = "start"
		}
		payload, err := json.Marshal(map[string]any{"action": action, "user": map[string]any{"id": session.UserID, "name": name}}, json.Deterministic(true))
		if err != nil {
			return err
		}
		_, err = store.In(tx).Log().Broadcast(ctx, TypingTopic(session.RoomID), payload)
		return err
	})
}
