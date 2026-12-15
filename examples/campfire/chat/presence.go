package chat

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/record"
)

// A Visit belongs to one subscription and the membership it authorized.
// Rejoining a room never restores a previously revoked visit.
type Visit struct {
	key                             string
	session, membership, room, user int64
}

func (s Session) RoomMembership(room int64) record.Relation[Membership] {
	sessions := Sessions.Where(Sessions.ID.Eq(s.ID), Sessions.UserID.Eq(s.UserID))
	active := Users.Where(Users.Status.Eq("active"), Users.ID.InQuery(Sessions.UserID.SelectFrom(sessions)))
	return Memberships.Where(Memberships.RoomID.Eq(room), Memberships.UserID.InQuery(Users.ID.SelectFrom(active)))
}

func (s Session) Visit(ctx context.Context, db record.DB, room int64) (Visit, error) {
	m, err := s.RoomMembership(room).First(ctx, db)
	if err != nil {
		return Visit{}, err
	}
	return Visit{key: rand.Text(), session: s.ID, membership: m.ID, room: room, user: s.UserID}, nil
}

func (v Visit) Allowed(ctx context.Context, db record.DB) (bool, error) {
	s := Session{ID: v.session, UserID: v.user}
	return s.RoomMembership(v.room).Where(Memberships.ID.Eq(v.membership)).Exists(ctx, db)
}

func disconnected() record.Predicate[Membership] {
	active := RoomConnections.Where(RoomConnections.Activity.Eq("present"), RoomConnections.ExpiresAt.Expr().GtExpr(arel.ClockTimestamp[*RoomConnection]()))
	return Memberships.ID.NotInQuery(RoomConnections.MembershipID.SelectFrom(active))
}

func ReadTopic(user int64) string   { return fmt.Sprintf("user:%d:reads", user) }
func (v Visit) TypingTopic() string { return fmt.Sprintf("room:%d:typing", v.room) }

// Renew only while the original session and membership are still active.
// Overlapping tabs have separate keys. Repeated actions on one tab are idempotent.
func (v Visit) renew(ctx context.Context, tx pgx.Tx, activity string) error {
	tag, err := tx.Exec(ctx, `INSERT INTO room_connections(id,membership_id,session_id,activity,expires_at)
 SELECT $1,m.id,s.id,$4::text,clock_timestamp()+CASE WHEN $4='typing' THEN interval '5 seconds' ELSE interval '60 seconds' END
 FROM memberships m JOIN users u ON u.id=m.user_id JOIN sessions s ON s.user_id=u.id
 WHERE m.id=$2 AND s.id=$3 AND u.status='active'
 ON CONFLICT(id) DO UPDATE SET expires_at=excluded.expires_at WHERE room_connections.activity=excluded.activity`, v.key, v.membership, v.session, activity)
	if err == nil && tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return err
}

// Present clears the unread marker and tells the user's other tabs after commit.
// Refresh only extends a lease and does not acknowledge new messages.
func (v Visit) Present(ctx context.Context, db record.DB) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := (User{ID: v.user}).lockConversation(ctx, tx, v.room); err != nil {
			return err
		}
		if err := v.renew(ctx, tx, "present"); err != nil {
			return err
		}
		_, err := Memberships.Where(Memberships.ID.Eq(v.membership), Memberships.UnreadAt.IsNotNull()).UpdateAll(ctx, tx, Memberships.UnreadAt.Null())
		if err != nil {
			return err
		}
		return broadcastRead(ctx, tx, v.user, v.room, v.membership)
	})
}

func (v Visit) Refresh(ctx context.Context, db record.DB) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return v.renew(ctx, tx, "present") })
}

func (v Visit) Typing(ctx context.Context, db record.DB) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if err := v.renew(ctx, tx, "typing"); err != nil {
			return err
		}
		return cable.Publish(ctx, tx, v.TypingTopic())
	})
}

func (v Visit) Leave(ctx context.Context, db record.DB) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var activity string
		err := tx.QueryRow(ctx, "DELETE FROM room_connections WHERE id=$1 RETURNING activity", v.key).Scan(&activity)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil || activity != "typing" {
			return err
		}
		return cable.Publish(ctx, tx, v.TypingTopic())
	})
}

type Typist struct {
	ID      int64     `json:"id"`
	Name    string    `json:"name"`
	Expires time.Time `json:"-"`
}

// Typists folds multiple editors for a user into one indicator.
func (v Visit) Typists(ctx context.Context, db record.DB) ([]Typist, error) {
	rows, err := db.Query(ctx, `SELECT u.id,u.name,max(c.expires_at) FROM memberships m
 JOIN users u ON u.id=m.user_id JOIN room_connections c ON c.membership_id=m.id
 WHERE m.room_id=$1 AND u.status='active' AND c.activity='typing' AND c.expires_at>statement_timestamp()
 AND EXISTS (SELECT 1 FROM memberships viewer JOIN users actor ON actor.id=viewer.user_id
 JOIN sessions s ON s.user_id=actor.id WHERE viewer.id=$2 AND actor.status='active' AND s.id=$3)
 GROUP BY u.id ORDER BY u.id`, v.room, v.membership, v.session)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Typist])
}

// AllowedVisits returns one decision per input, including repeated visits.
// Check the original membership and session even if the user has rejoined.
func AllowedVisits(ctx context.Context, db record.DB, visits []Visit) ([]bool, error) {
	sessions, users := make([]int64, len(visits)), make([]int64, len(visits))
	rooms, memberships := make([]int64, len(visits)), make([]int64, len(visits))
	for i, v := range visits {
		sessions[i], users[i], rooms[i], memberships[i] = v.session, v.user, v.room, v.membership
	}
	rows, err := db.Query(ctx, `SELECT v.ord FROM
 unnest($1::bigint[], $2::bigint[], $3::bigint[], $4::bigint[])
 WITH ORDINALITY v(session_id,user_id,room_id,membership_id,ord)
 JOIN sessions s ON s.id=v.session_id AND s.user_id=v.user_id
 JOIN users u ON u.id=v.user_id AND u.status='active'
 JOIN memberships m ON m.id=v.membership_id AND m.room_id=v.room_id AND m.user_id=v.user_id`, sessions, users, rooms, memberships)
	if err != nil {
		return nil, err
	}
	allowed := make([]bool, len(visits))
	var ord int64
	_, err = pgx.ForEachRow(rows, []any{&ord}, func() error {
		allowed[ord-1] = true
		return nil
	})
	return allowed, err
}
