package chat

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

var ErrBoost = errors.New("enter a boost of up to 16 characters")

type Reaction struct {
	CreatedAt                time.Time
	Name, Bio, Avatar        string
	Body                     Body
	ID, MessageID, BoosterID int64
}

func (r *Reaction) setText(text string) {
	r.Body.Text = text
	r.Body.HTML = escapedText(text)
}

// BoostTarget identifies a boost from its shallow URL. Each write transaction
// resolves the room through the viewer's current membership.
type BoostTarget struct {
	bot               *BotMessage
	MessageID, Viewer int64
}

func (m BotMessage) Boosts() BoostTarget {
	return BoostTarget{MessageID: m.ID, bot: &m}
}

func (b BoostTarget) room(ctx context.Context, db record.DB) (int64, Reaction, error) {
	if b.bot != nil {
		ref, err := b.bot.resolve(ctx, db)
		if err != nil {
			return 0, Reaction{}, err
		}
		b.Viewer = ref.Viewer.UserID
	}
	row, err := boostMember(ctx, db, b.MessageID, b.Viewer)
	room := row.RoomID
	photo := accounts.NewAvatarLink(row.Secret, row.Version)
	r := Reaction{MessageID: b.MessageID, BoosterID: b.Viewer, Name: row.Name, Bio: row.Bio}
	if err == nil && b.bot != nil && room != b.bot.Room {
		return 0, Reaction{}, sql.ErrNoRows
	}
	if err == nil {
		r.Avatar, err = photo.Path(b.Viewer, r.Name)
	}
	return room, r, err
}

func (b BoostTarget) New(ctx context.Context, db record.DB) (Reaction, error) {
	_, actor, err := b.room(ctx, db)
	return actor, err
}

func (b BoostTarget) List(ctx context.Context, db *sql.DB) (Post, error) {
	return sqlite.Snapshot(ctx, db, func(db sqlite.DB) (Post, error) {
		records := sqlite.Wrap(db)
		room, actor, err := b.room(ctx, records)
		if err != nil {
			return Post{}, err
		}
		posts := []Post{{ID: b.MessageID, RoomID: room}}
		err = loadBoostsAndEmoji(ctx, records, actor.BoosterID, posts)
		return posts[0], err
	})
}

// Load authors and avatar versions in the same query as the reactions.
func loadBoostsAndEmoji(ctx context.Context, db record.DB, viewer int64, posts []Post) error {
	if len(posts) == 0 {
		return nil
	}
	ids := make([]int64, len(posts))
	byID := make(map[int64]*Post, len(posts))
	bodies := make([]*Body, 0, len(posts))
	for i, p := range posts {
		bodies = append(bodies, &posts[i].Body)
		ids[i] = p.ID
		byID[p.ID] = &posts[i]
	}
	portraits := make(map[int64]string)
	err := pageBoosts(ctx, db, viewer, ids, func(row pageBoostsRow) error {
		r := Reaction{ID: row.ID, MessageID: row.MessageID, BoosterID: row.BoosterID, Name: row.Name, Bio: row.Bio}
		photo := accounts.NewAvatarLink(row.Secret, row.Version)
		r.Avatar = portraits[r.BoosterID]
		if r.Avatar == "" {
			var err error
			r.Avatar, err = photo.Path(r.BoosterID, r.Name)
			if err != nil {
				return err
			}
			portraits[r.BoosterID] = r.Avatar
		}
		r.setText(row.Content)
		p := byID[r.MessageID]
		p.Boosts = append(p.Boosts, &r)
		bodies = append(bodies, &r.Body)
		return nil
	})
	if err != nil {
		return err
	}
	return expandShortcodes(ctx, db, bodies)
}

func (b BoostTarget) Add(ctx context.Context, db sqlite.DB, text string, render func(Reaction) ([]byte, error)) (Reaction, error) {
	if strings.TrimSpace(text) == "" || !utf8.ValidString(text) || strings.ContainsRune(text, 0) || utf8.RuneCountInString(text) > 16 {
		return Reaction{}, ErrBoost
	}
	return b.change(ctx, db, render, func(tx *sqlite.Tx, r *Reaction) error {
		row, err := Boosts.Create(ctx, tx, Boosts.MessageID.Set(b.MessageID), Boosts.BoosterID.Set(r.BoosterID), Boosts.Content.Set(text), Boosts.CreatedAt.Set(time.Now().UnixMicro()))
		if err != nil {
			return err
		}
		r.ID = row.ID
		r.CreatedAt = time.UnixMicro(row.CreatedAt).UTC()
		r.setText(text)
		return expandShortcodes(ctx, tx, []*Body{&r.Body})
	})
}

func (b BoostTarget) Remove(ctx context.Context, db sqlite.DB, id int64, render func(Reaction) ([]byte, error)) error {
	_, err := b.change(ctx, db, render, func(tx *sqlite.Tx, r *Reaction) error {
		n, err := Boosts.Where(Boosts.ID.Eq(id), Boosts.MessageID.Eq(b.MessageID), Boosts.BoosterID.Eq(r.BoosterID)).DeleteAll(ctx, tx)
		if err == nil && n == 0 {
			return sql.ErrNoRows
		}
		r.ID = id
		return err
	})
	return err
}

func (b BoostTarget) change(ctx context.Context, db sqlite.DB, render func(Reaction) ([]byte, error), write func(*sqlite.Tx, *Reaction) error) (Reaction, error) {
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (Reaction, error) {
		room, r, err := b.room(ctx, tx)
		if err != nil {
			return Reaction{}, err
		}
		if writeErr := write(tx, &r); writeErr != nil {
			return Reaction{}, writeErr
		}
		payload, err := render(r)
		if err != nil {
			return Reaction{}, err
		}
		return r, broadcastChange(ctx, tx, room, payload)
	})
}
