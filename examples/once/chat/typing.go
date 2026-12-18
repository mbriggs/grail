package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/record/sqlite"
)

func TypingTopic(room int64) string { return "room:" + strconv.FormatInt(room, 10) + ":typing" }

// NotifyTyping derives the author from the live session. Check room access
// in the transaction that publishes the event, even on a long-lived socket.
func NotifyTyping(ctx context.Context, db *sql.DB, token string, room int64, typing bool) error {
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		id, err := accounts.Resume(ctx, tx, token)
		if err != nil {
			return err
		}
		var name string
		err = sqlite.ScanRow(ctx, tx, "SELECT u.name"+memberFrom+activeMember, []any{room, id}, &name)
		if err != nil {
			return err
		}
		action := "stop"
		if typing {
			action = "start"
		}
		payload, err := json.Marshal(map[string]any{"action": action, "user": map[string]any{"id": id, "name": name}})
		if err != nil {
			return err
		}
		_, err = (cable.SQLite{DB: tx}).Broadcast(ctx, TypingTopic(room), payload)
		return err
	})
}
