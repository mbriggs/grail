package domain

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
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

// MessageRef always resolves through the viewer's active room membership.
type MessageRef struct {
	Room, ID, Viewer int64
}

type MessageDetail struct {
	Post          Post
	CanAdminister bool
}

func (ref MessageRef) Find(ctx context.Context, db sqlite.DB) (MessageDetail, error) {
	rows, err := db.QueryContext(ctx, `SELECT m.body,m.client_message_id,author.name,
 m.creator_id=viewer.id OR viewer.role='administrator'
 FROM messages m JOIN users author ON author.id=m.creator_id
 JOIN memberships a ON a.room_id=m.room_id
 JOIN users viewer ON viewer.id=a.user_id AND viewer.status='active'
 WHERE m.room_id=? AND m.id=? AND viewer.id=?`, ref.Room, ref.ID, ref.Viewer)
	if err != nil {
		return MessageDetail{}, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return MessageDetail{}, err
		}
		return MessageDetail{}, sql.ErrNoRows
	}
	p := Post{ID: ref.ID, RoomID: ref.Room}
	var body string
	var allowed bool
	if err := rows.Scan(&body, &p.ClientID, &p.Author, &allowed); err != nil {
		return MessageDetail{}, err
	}
	p.Body, err = richtext.Parse(body)
	return MessageDetail{p, allowed}, err
}

var ErrForbidden = errors.New("not allowed to administer this message")

func (ref MessageRef) Update(ctx context.Context, db *sql.DB, body richtext.Content, render func(Post) ([]byte, error)) ([]byte, error) {
	return ref.change(ctx, db, func(tx *sqlite.Tx, p Post) ([]byte, error) {
		p.Body = body
		if _, err := Messages.Where(Messages.ID.Eq(p.ID)).UpdateAll(ctx, tx, Messages.Body.Set(string(body.HTML))); err != nil {
			return nil, err
		}
		return render(p)
	})
}

func (ref MessageRef) Destroy(ctx context.Context, db *sql.DB, render func(Post) ([]byte, error)) ([]byte, error) {
	return ref.change(ctx, db, func(tx *sqlite.Tx, p Post) ([]byte, error) {
		if _, err := Messages.Where(Messages.ID.Eq(p.ID)).DeleteAll(ctx, tx); err != nil {
			return nil, err
		}
		return render(p)
	})
}

func (ref MessageRef) change(ctx context.Context, db *sql.DB, write func(*sqlite.Tx, Post) ([]byte, error)) ([]byte, error) {
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) ([]byte, error) {
		detail, err := ref.Find(ctx, tx)
		if err != nil {
			return nil, err
		}
		if !detail.CanAdminister {
			return nil, ErrForbidden
		}
		payload, err := write(tx, detail.Post)
		if err != nil {
			return nil, err
		}
		_, err = (cable.SQLite{DB: tx}).Broadcast(ctx, Topic(ref.Room), payload)
		return payload, err
	})
}
