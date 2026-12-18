package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"html/template"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/record/sqlite"
)

var ErrBoost = errors.New("enter a boost of up to 16 characters")

type Reaction struct {
	ID, MessageID, BoosterID int64
	Name, Bio, Avatar        string
	CreatedAt                time.Time
	Body                     Body
}

func (r *Reaction) setText(text string) {
	r.Body.Text = text
	r.Body.HTML = template.HTML(template.HTMLEscapeString(text))
}

// Boosts have shallow URLs. Resolve the room through the viewer's membership
// again inside each write transaction.
type BoostTarget struct {
	MessageID, Viewer int64
	bot               *BotMessage
}

func (m BotMessage) Boosts() BoostTarget {
	return BoostTarget{MessageID: m.ID, bot: &m}
}

func (b BoostTarget) room(ctx context.Context, db sqlite.DB) (int64, Reaction, error) {
	if b.bot != nil {
		ref, err := b.bot.resolve(ctx, db)
		if err != nil {
			return 0, Reaction{}, err
		}
		b.Viewer = ref.Viewer.UserID
	}
	var room int64
	var photo accounts.AvatarLink
	r := Reaction{MessageID: b.MessageID, BoosterID: b.Viewer}
	err := sqlite.ScanRow(ctx, db, `SELECT m.room_id,u.name,u.bio,`+accounts.AvatarFields+` FROM messages m
 JOIN memberships a ON a.room_id=m.room_id JOIN users u ON u.id=a.user_id`+accounts.AvatarJoins+`
 WHERE m.id=? AND u.id=? AND u.status='active'`, []any{b.MessageID, b.Viewer}, &room, &r.Name, &r.Bio, &photo.Secret, &photo.Version)
	if err == nil && b.bot != nil && room != b.bot.Room {
		return 0, Reaction{}, sql.ErrNoRows
	}
	if err == nil {
		r.Avatar, err = photo.Path(b.Viewer, r.Name)
	}
	return room, r, err
}

func (b BoostTarget) New(ctx context.Context, db sqlite.DB) (Reaction, error) {
	_, actor, err := b.room(ctx, db)
	return actor, err
}

func (b BoostTarget) List(ctx context.Context, db *sql.DB) (Post, error) {
	return sqlite.Snapshot(ctx, db, func(db sqlite.DB) (Post, error) {
		room, actor, err := b.room(ctx, db)
		if err != nil {
			return Post{}, err
		}
		posts := []Post{{ID: b.MessageID, RoomID: room}}
		err = loadBoostsAndEmoji(ctx, db, actor.BoosterID, posts)
		return posts[0], err
	})
}

// Load authors and avatar versions in the same query as the reactions.
func loadBoostsAndEmoji(ctx context.Context, db sqlite.DB, viewer int64, posts []Post) error {
	if len(posts) == 0 {
		return nil
	}
	ids := make([]int64, len(posts))
	byID := make(map[int64]*Post, len(posts))
	bodies := make([]*Body, len(posts))
	for i, p := range posts {
		bodies[i] = &posts[i].Body
		ids[i] = p.ID
		byID[p.ID] = &posts[i]
	}
	data, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := db.QueryContext(ctx, `SELECT b.id,b.message_id,b.booster_id,u.name,u.bio,b.content,`+accounts.AvatarFields+` FROM boosts b
 JOIN messages m ON m.id=b.message_id JOIN memberships a ON a.room_id=m.room_id
 JOIN users u ON u.id=b.booster_id`+accounts.AvatarJoins+`WHERE a.user_id=? AND b.message_id IN (SELECT value FROM json_each(?))
 ORDER BY b.message_id,b.created_at,b.id`, viewer, string(data))
	if err != nil {
		return err
	}
	defer rows.Close()
	portraits := make(map[int64]string)
	for rows.Next() {
		r := new(Reaction)
		var text string
		var photo accounts.AvatarLink
		if err := rows.Scan(&r.ID, &r.MessageID, &r.BoosterID, &r.Name, &r.Bio, &text, &photo.Secret, &photo.Version); err != nil {
			return err
		}
		r.Avatar = portraits[r.BoosterID]
		if r.Avatar == "" {
			r.Avatar, err = photo.Path(r.BoosterID, r.Name)
			if err != nil {
				return err
			}
			portraits[r.BoosterID] = r.Avatar
		}
		r.setText(text)
		p := byID[r.MessageID]
		p.Boosts = append(p.Boosts, r)
		bodies = append(bodies, &r.Body)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return expandShortcodes(ctx, db, bodies)
}

func (b BoostTarget) Add(ctx context.Context, db *sql.DB, text string, render func(Reaction) ([]byte, error)) (Reaction, error) {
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

func (b BoostTarget) Remove(ctx context.Context, db *sql.DB, id int64, render func(Reaction) ([]byte, error)) error {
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

func (b BoostTarget) change(ctx context.Context, db *sql.DB, render func(Reaction) ([]byte, error), write func(*sqlite.Tx, *Reaction) error) (Reaction, error) {
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (Reaction, error) {
		room, r, err := b.room(ctx, tx)
		if err != nil {
			return Reaction{}, err
		}
		if err := write(tx, &r); err != nil {
			return Reaction{}, err
		}
		payload, err := render(r)
		if err != nil {
			return Reaction{}, err
		}
		_, err = (cable.SQLite{DB: tx}).Broadcast(ctx, Topic(room), payload)
		return r, err
	})
}
