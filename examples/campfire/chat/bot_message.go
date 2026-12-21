package chat

import (
	"context"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/record"
)

// BotMessage binds the room and message from the URL to the credential
// presented before upload. Resolve the actor again under the writer lock.
type BotMessage struct {
	Host, Key string
	Room, ID  int64
}

func (m BotMessage) resolve(ctx context.Context, tx record.DB) (MessageRef, error) {
	id, err := accounts.AuthenticateBot(ctx, tx, m.Key)
	return MessageRef{Room: m.Room, ID: m.ID, Host: m.Host, Viewer: accounts.Viewer{UserID: id}}, err
}

func (m BotMessage) Create(ctx context.Context, store events.Store, d Draft, render AppendPost) (int64, error) {
	file, err := d.attachment()
	if err != nil {
		return 0, err
	}
	return record.Transaction(ctx, store.DB, func(tx record.Tx) (int64, error) {
		ref, err := m.resolve(ctx, tx)
		if err != nil {
			return 0, err
		}
		d.Host = ref.Host
		change, err := d.insert(ctx, store.In(tx), ref.Room, ref.Viewer.UserID, file, true, render)
		return change.post.ID, err
	})
}

func (m BotMessage) Update(ctx context.Context, store events.Store, d Draft, render ReplacePost) (BotPost, error) {
	file, err := d.attachment()
	if err != nil {
		return BotPost{}, err
	}
	return record.Transaction(ctx, store.DB, func(tx record.Tx) (BotPost, error) {
		ref, err := m.resolve(ctx, tx)
		if err != nil {
			return BotPost{}, err
		}
		edit, err := ref.update(ctx, store.In(tx), d, file, render)
		if err != nil {
			return BotPost{}, err
		}
		// Only the authenticated bot can edit its own post.
		p := edit.post
		return BotPost{
			ID: p.ID, CreatorID: p.CreatorID, Name: p.Author, Role: "bot", Avatar: p.Avatar,
			CreatedAt: time.UnixMicro(p.CreatedAt).UTC(), Body: botBody(p.Body, p.Filename),
		}, nil
	})
}

func (m BotMessage) Destroy(ctx context.Context, store events.Store, render RemovePost) error {
	return store.DB.Transaction(ctx, func(tx record.Tx) error {
		ref, err := m.resolve(ctx, tx)
		if err != nil {
			return err
		}
		_, err = ref.destroy(ctx, store.In(tx), render)
		return err
	})
}
