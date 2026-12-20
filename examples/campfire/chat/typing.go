package chat

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"strconv"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/record/sqlite"
)

func TypingTopic(room int64) string { return "room:" + strconv.FormatInt(room, 10) + ":typing" }

// NotifyTyping derives the author from the live session. Check room access
// in the transaction that publishes the event, even on a long-lived socket.
func NotifyTyping(ctx context.Context, db *sql.DB, session *accounts.RoomSession, typing bool) error {
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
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
		_, err = (cable.SQLite{DB: tx}).Broadcast(ctx, TypingTopic(session.RoomID), payload)
		return err
	})
}
