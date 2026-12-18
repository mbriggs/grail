package chat

import (
	"context"
	"database/sql"

	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/record/sqlite"
)

// BotMessage binds the room and message from the URL to the credential
// presented before upload. Resolve the actor again under the writer lock.
type BotMessage struct {
	Room, ID  int64
	Host, Key string
}

func (m BotMessage) resolve(ctx context.Context, tx sqlite.DB) (MessageRef, error) {
	id, err := accounts.AuthenticateBot(ctx, tx, m.Key)
	return MessageRef{Room: m.Room, ID: m.ID, Host: m.Host, Viewer: accounts.Viewer{UserID: id}}, err
}

func (m BotMessage) Update(ctx context.Context, db *sql.DB, d Draft, render func(Post) ([]byte, error)) (BotPost, error) {
	file, err := d.attachment()
	if err != nil {
		return BotPost{}, err
	}
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (BotPost, error) {
		ref, err := m.resolve(ctx, tx)
		if err != nil {
			return BotPost{}, err
		}
		if _, err := ref.update(ctx, tx, d, file, render); err != nil {
			return BotPost{}, err
		}
		rows, err := tx.QueryContext(ctx, botHistoryFields+" AND m.id=?", ref.Viewer.UserID, m.Room, m.ID)
		if err != nil {
			return BotPost{}, err
		}
		page, err := readBotPosts(ctx, tx, m.Room, m.Host, rows)
		if err != nil {
			return BotPost{}, err
		}
		if len(page.Posts) != 1 {
			return BotPost{}, sql.ErrNoRows
		}
		return page.Posts[0], nil
	})
}

func (m BotMessage) Destroy(ctx context.Context, db *sql.DB, render func(Post) ([]byte, error)) error {
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		ref, err := m.resolve(ctx, tx)
		if err != nil {
			return err
		}
		_, err = ref.destroy(ctx, tx, render)
		return err
	})
}
