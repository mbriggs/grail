package chat

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"grail/arel"
	"grail/job"
	"grail/record"
)

const PageSize = 40

type Cursor struct {
	Before, After int64
	Search        string
}

func (u User) reachableMessages() record.Relation[Message] {
	rooms := Memberships.Where(Memberships.UserID.Eq(u.ID))
	return Messages.Where(Messages.RoomID.InQuery(Memberships.RoomID.SelectFrom(rooms)))
}

func (u User) roomMessages(roomID int64) record.Relation[Message] {
	return u.reachableMessages().Where(Messages.RoomID.Eq(roomID))
}

func (u User) MessageIn(ctx context.Context, db record.DB, roomID, id int64) (Message, error) {
	return u.roomMessages(roomID).Where(Messages.ID.Eq(id)).Preload(Messages.Creator).First(ctx, db)
}

// MessagesPage uses a stable (created_at,id) order even for bulk imports.
func (u User) MessagesPage(ctx context.Context, db record.DB, roomID int64, c Cursor) ([]Message, error) {
	q := u.roomMessages(roomID)
	if c.Search != "" {
		q = q.Where(Messages.SearchDocument.PlainSearch("simple", c.Search))
	}
	if c.Before != 0 || c.After != 0 {
		id := c.Before
		if id == 0 {
			id = c.After
		}
		anchor, err := record.Pick(ctx, db, Messages.CreatedAt.SelectFrom(q.Where(Messages.ID.Eq(id))))
		if err != nil {
			return nil, err
		}
		same := Messages.CreatedAt.Eq(anchor)
		if c.Before != 0 {
			q = q.Where(Messages.CreatedAt.Lt(anchor).Or(same.And(Messages.ID.Lt(id))))
		} else {
			q = q.Where(Messages.CreatedAt.Gt(anchor).Or(same.And(Messages.ID.Gt(id))))
		}
	}
	q = q.Preload(Messages.Creator).Limit(PageSize)
	if c.After != 0 && c.Before == 0 {
		return q.Order(Messages.CreatedAt.Asc(), Messages.ID.Asc()).All(ctx, db)
	}
	rows, err := q.Order(Messages.CreatedAt.Desc(), Messages.ID.Desc()).All(ctx, db)
	slices.Reverse(rows)
	return rows, err
}

var ErrBody = errors.New("Enter a message of up to 32 KiB or attach a file.")

// Room lock precedes the membership check, as in membership revision.
// Recheck the actor under lock so stale administrator rights cannot be used.
func (u User) lockConversation(ctx context.Context, tx pgx.Tx, id int64) (User, error) {
	actor, err := activeActor(ctx, tx, u.ID)
	if err != nil {
		return User{}, err
	}
	room := Rooms.Where(Rooms.ID.Eq(id)).ForUpdate()
	if _, err = record.Pick(ctx, tx, Rooms.ID.SelectFrom(room)); err != nil {
		return User{}, err
	}
	member := Memberships.Where(Memberships.UserID.Eq(u.ID), Memberships.RoomID.Eq(id))
	_, err = record.Pick(ctx, tx, Memberships.ID.SelectFrom(member))
	return actor, err
}

type Post struct {
	Body, ClientID string
	Imported, Rich bool
	File           *Upload
	RemoveFile     bool
}

func (u User) Post(ctx context.Context, db record.Database, roomID int64, p Post) (Message, error) {
	prepared, err := p.prepare()
	if err != nil {
		return Message{}, err
	}
	if p.RemoveFile {
		return Message{}, ErrFile
	}
	fields, err := prepared.fields(Message{})
	if err != nil {
		return Message{}, err
	}
	return record.Transaction(ctx, db, func(tx pgx.Tx) (Message, error) {
		if _, err := u.lockConversation(ctx, tx, roomID); err != nil {
			return Message{}, err
		}
		if len(p.ClientID) > 255 || strings.ContainsRune(p.ClientID, 0) {
			return Message{}, ErrBody
		}
		assignments := append(fields, Messages.RoomID.Set(roomID), Messages.CreatorID.Set(u.ID))
		if p.ClientID != "" {
			assignments = append(assignments, Messages.ClientMessageID.Set(p.ClientID))
		}
		msg, err := CreateMessage(ctx, tx, assignments...)
		if err == nil {
			err = prepared.saveFile(ctx, tx, msg.ID)
		}
		if err != nil || p.Imported {
			return msg, err
		}
		direct := Rooms.Where(Rooms.ID.Eq(roomID), Rooms.Kind.Eq("direct"))
		recipients := Memberships.Where(Memberships.RoomID.Eq(roomID), Memberships.UserID.Ne(u.ID), Memberships.Involvement.Ne("invisible"), disconnected(), Memberships.UnreadAt.IsNull().Or(arel.Exists[Membership](direct)))
		_, err = recipients.UpdateAll(ctx, tx, Memberships.UnreadAt.Set(msg.CreatedAt), Memberships.UpdatedAt.SetExpr(arel.ClockTimestamp[Membership]()))
		if err != nil {
			return Message{}, err
		}
		return msg, unreadJobs.Enqueue(ctx, tx, unreadPage{Message: job.Ref[Message](msg.ID)})
	})
}

func (m Message) ManagedBy(u User) bool { return u.Administrator() || m.CreatorID == u.ID }

func (u User) EditMessage(ctx context.Context, db record.Database, roomID, id int64, body string) error {
	return u.ReviseMessage(ctx, db, roomID, id, Post{Body: body})
}

func (u User) ReviseMessage(ctx context.Context, db record.Database, roomID, id int64, p Post) error {
	prepared, err := p.prepare()
	if err != nil {
		return err
	}
	return u.changeMessage(ctx, db, roomID, id, &prepared)
}

func (u User) DeleteMessage(ctx context.Context, db record.Database, roomID, id int64) error {
	return u.changeMessage(ctx, db, roomID, id, nil)
}

func (u User) changeMessage(ctx context.Context, db record.Database, roomID, id int64, edit *preparedPost) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		actor, err := u.lockConversation(ctx, tx, roomID)
		if err != nil {
			return err
		}
		msg, err := Messages.Where(Messages.RoomID.Eq(roomID), Messages.ID.Eq(id)).ForUpdate().First(ctx, tx)
		if err != nil {
			return err
		}
		if !msg.ManagedBy(actor) {
			return ErrForbidden
		}
		if edit == nil {
			_, err = DestroyMessage(ctx, tx, id)
			return err
		}
		fields, err := edit.fields(msg)
		if err != nil {
			return err
		}
		if _, err = UpdateMessage(ctx, tx, id, fields...); err != nil {
			return err
		}
		return edit.saveFile(ctx, tx, id)
	})
}

// Read clears unread state only if the viewer saw the current tail.
func (u User) Read(ctx context.Context, db record.Database, roomID, last int64) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := u.lockConversation(ctx, tx, roomID); err != nil {
			return err
		}
		var member int64
		err := tx.QueryRow(ctx, `UPDATE memberships SET unread_at=NULL,updated_at=clock_timestamp()
   WHERE user_id=$1 AND room_id=$2 AND unread_at IS NOT NULL AND $3::bigint=coalesce(
    (SELECT id FROM messages WHERE room_id=$2 ORDER BY created_at DESC,id DESC LIMIT 1),0) RETURNING id`, u.ID, roomID, last).Scan(&member)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return broadcastRead(ctx, tx, u.ID, roomID, member)
	})
}
