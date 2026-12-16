package domain

import (
	"context"
	"crypto/rand"
	"database/sql"
	"slices"
	"strconv"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/richtext"
)

type Post struct {
	ID, RoomID       int64
	Author, ClientID string
	Body             richtext.Content
}

func Topic(room int64) string { return "room:" + strconv.FormatInt(room, 10) + ":messages" }

// Publish renders once inside the transaction so a failed render or
// broadcast cannot leave a committed message missing from the stream.
func Publish(ctx context.Context, db *sql.DB, room, user int64, body richtext.Content, clientID string, render func(Post) ([]byte, error)) ([]byte, error) {
	if clientID == "" {
		clientID = rand.Text()
	}
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) ([]byte, error) {
		var author string
		err := tx.QueryRowContext(ctx, `SELECT u.name FROM memberships m JOIN users u ON u.id=m.user_id
 WHERE m.room_id=? AND m.user_id=?`, room, user).Scan(&author)
		if err != nil {
			return nil, err
		}
		m, err := Messages.Create(ctx, tx, Messages.RoomID.Set(room), Messages.CreatorID.Set(user),
			Messages.ClientMessageID.Set(clientID), Messages.Body.Set(string(body.HTML)), Messages.CreatedAt.Set(time.Now().UnixMicro()))
		if err != nil {
			return nil, err
		}
		payload, err := render(Post{ID: m.ID, RoomID: room, Author: author, ClientID: clientID, Body: body})
		if err != nil {
			return nil, err
		}
		_, err = (cable.SQLite{DB: tx}).Broadcast(ctx, Topic(room), payload)
		return payload, err
	})
}

// History checks membership in the same statement that reads message bodies.
func History(ctx context.Context, db *sql.DB, room, user int64) ([]Post, error) {
	rows, err := db.QueryContext(ctx, `SELECT m.id,m.body,m.client_message_id,u.name
 FROM messages m JOIN users u ON u.id=m.creator_id
 JOIN memberships a ON a.room_id=m.room_id AND a.user_id=?
 WHERE m.room_id=? ORDER BY m.id DESC LIMIT 40`, user, room)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var posts []Post
	for rows.Next() {
		p := Post{RoomID: room}
		var body string
		if err := rows.Scan(&p.ID, &body, &p.ClientID, &p.Author); err != nil {
			return nil, err
		}
		p.Body, err = richtext.Parse(body)
		if err != nil {
			return nil, err
		}
		posts = append(posts, p)
	}
	slices.Reverse(posts)
	return posts, rows.Err()
}
