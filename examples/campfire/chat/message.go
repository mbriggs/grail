package chat

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/signed"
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
	return u.roomMessages(roomID).Where(Messages.ID.Eq(id)).Preload(Messages.Creator, MessageBoosts()).First(ctx, db)
}

// MessagesPage uses a stable (created_at,id) order even for bulk imports.
func (u User) MessagesPage(ctx context.Context, db record.DB, roomID int64, c Cursor) ([]Message, error) {
	q := u.roomMessages(roomID)
	if c.Search != "" {
		var err error
		q, err = matchingMessages(q, c.Search)
		if err != nil {
			return nil, err
		}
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
		if c.Before != 0 {
			q = q.Where(beforeMessage(anchor, id))
		} else {
			return ascendingPage(q.Where(afterMessage(anchor, id))).Preload(Messages.Creator, MessageBoosts()).All(ctx, db)
		}
	}
	return descendingPage(ctx, db, q.Preload(Messages.Creator, MessageBoosts()))
}

func beforeMessage(at time.Time, id int64) record.Predicate[Message] {
	return Messages.CreatedAt.Lt(at).Or(Messages.CreatedAt.Eq(at).And(Messages.ID.Lt(id)))
}

func afterMessage(at time.Time, id int64) record.Predicate[Message] {
	return Messages.CreatedAt.Gt(at).Or(Messages.CreatedAt.Eq(at).And(Messages.ID.Gt(id)))
}

func ascendingPage(q record.Relation[Message]) record.Relation[Message] {
	return q.Order(Messages.CreatedAt.Asc(), Messages.ID.Asc()).Limit(PageSize)
}

func descendingPage(ctx context.Context, db record.DB, q record.Relation[Message]) ([]Message, error) {
	rows, err := q.Order(Messages.CreatedAt.Desc(), Messages.ID.Desc()).Limit(PageSize).All(ctx, db)
	slices.Reverse(rows)
	return rows, err
}

// MessagesAround reads the authorized anchor, neighbors and presentation
// associations at one snapshot. A concurrent delete cascades to boosts.
func (u User) MessagesAround(ctx context.Context, db record.Beginner, roomID, id int64) ([]Message, error) {
	opts := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	return record.TransactionTx(ctx, db, opts, func(tx pgx.Tx) ([]Message, error) {
		return u.messagesAround(ctx, tx, roomID, id)
	})
}

func (u User) messagesAround(ctx context.Context, db pgx.Tx, roomID, id int64) ([]Message, error) {
	q := u.roomMessages(roomID)
	anchor, err := q.Where(Messages.ID.Eq(id)).First(ctx, db)
	if err != nil {
		return nil, err
	}
	before, err := descendingPage(ctx, db, q.Where(beforeMessage(anchor.CreatedAt, id)))
	if err != nil {
		return nil, err
	}
	after, err := ascendingPage(q.Where(afterMessage(anchor.CreatedAt, id))).All(ctx, db)
	if err != nil {
		return nil, err
	}
	rows := append(append(before, anchor), after...)
	if err := record.Preload(ctx, db, rows, Messages.Creator, MessageBoosts()); err != nil {
		return nil, err
	}
	return rows, nil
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
	Attachables    *signed.Verifier[string]
	Body, ClientID string
	Imported, Rich bool
	File           *Upload
	RemoveFile     bool
}

func (u User) Post(ctx context.Context, db record.DB, roomID int64, p Post) (Message, error) {
	if len(p.ClientID) > 255 || !validText(p.ClientID) {
		return Message{}, ErrBody
	}
	prepared, err := p.prepare()
	if err != nil {
		return Message{}, err
	}
	if p.RemoveFile {
		return Message{}, ErrFile
	}
	return record.Transaction(ctx, db, func(tx pgx.Tx) (Message, error) {
		if _, err := u.lockConversation(ctx, tx, roomID); err != nil {
			return Message{}, err
		}
		fields, err := prepared.fields(ctx, tx, roomID, Message{})
		if err != nil {
			return Message{}, err
		}
		messages := Rooms.Messages.For(Room{ID: roomID})
		assignments := append(fields, Messages.CreatorID.Set(u.ID))
		if p.ClientID != "" {
			assignments = append(assignments, Messages.ClientMessageID.Set(p.ClientID))
		}
		msg, err := messages.Create(ctx, tx, assignments...)
		if err == nil {
			err = prepared.saveFile(ctx, tx, msg.ID)
		}
		if err != nil || p.Imported {
			return msg, err
		}
		direct := Rooms.Where(Rooms.ID.Eq(roomID), Rooms.Kind.Eq("direct"))
		recipients := DisconnectedPeers(roomID, u.ID).Where(Memberships.UnreadAt.IsNull().Or(arel.Exists[*Membership](direct)))
		_, err = recipients.UpdateAll(ctx, tx, Memberships.UnreadAt.Set(msg.CreatedAt), Memberships.UpdatedAt.SetExpr(arel.ClockTimestamp[*Membership]()))
		if err != nil {
			return Message{}, err
		}
		return msg, unreadJobs.Enqueue(ctx, tx, unreadPage{Message: job.Ref[Message](msg.ID)})
	})
}

// DisconnectedPeers scopes unread updates to other visible members away
// from this room. Notification delivery also requires an active account
// and a matching notification preference.
func DisconnectedPeers(roomID, creatorID int64) record.Relation[Membership] {
	return Memberships.Where(Memberships.RoomID.Eq(roomID), Memberships.UserID.Ne(creatorID),
		Memberships.Involvement.Ne("invisible"), disconnected())
}

func (m Message) ManagedBy(u User) bool { return u.Administrator() || m.CreatorID == u.ID }

func (u User) EditMessage(ctx context.Context, db record.DB, roomID, id int64, body string) error {
	return u.ReviseMessage(ctx, db, roomID, id, Post{Body: body})
}

func (u User) ReviseMessage(ctx context.Context, db record.DB, roomID, id int64, p Post) error {
	prepared, err := p.prepare()
	if err != nil {
		return err
	}
	return u.changeMessage(ctx, db, roomID, id, &prepared)
}

func (u User) DeleteMessage(ctx context.Context, db record.DB, roomID, id int64) error {
	return u.changeMessage(ctx, db, roomID, id, nil)
}

func (u User) changeMessage(ctx context.Context, db record.DB, roomID, id int64, edit *preparedPost) error {
	return record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		actor, err := u.lockConversation(ctx, tx, roomID)
		if err != nil {
			return err
		}
		messages := Rooms.Messages.For(Room{ID: roomID})
		msg, err := messages.Where(Messages.ID.Eq(id)).ForUpdate().First(ctx, tx)
		if err != nil {
			return err
		}
		if !msg.ManagedBy(actor) {
			return ErrForbidden
		}
		if edit == nil {
			_, err = Messages.Destroy(ctx, tx, id)
			return err
		}
		fields, err := edit.fields(ctx, tx, roomID, msg)
		if err != nil {
			return err
		}
		if _, err = messages.Update(ctx, tx, msg, fields...); err != nil {
			return err
		}
		return edit.saveFile(ctx, tx, id)
	})
}

// Read clears unread state only if the viewer saw the current tail.
func (u User) Read(ctx context.Context, db record.DB, roomID, last int64) error {
	return record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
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
