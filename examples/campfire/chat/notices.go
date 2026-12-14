package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"grail/cable"
	"grail/job"
	"grail/record"
)

type unreadPage struct {
	Message job.Reference[Message, int64] `json:"MessageID"`
	After   int64                         `json:"After,omitempty"` // Starting point for pages queued before migration 18.
}

const unreadJobs job.Queue[unreadPage] = "campfire.broadcast_unread"

func UnreadHandler() job.Handler {
	return job.Runner[unreadPage]{
		Queue:  unreadJobs,
		Resume: &job.ResumePolicy[unreadPage]{Wait: job.Fixed(0, 0)},
		Resolve: func(ctx context.Context, tx pgx.Tx, page *unreadPage) error {
			return page.Message.Load(ctx, tx, Messages.Find)
		},
		Rules: []job.Rule[unreadPage]{{Discard: true, Match: func(err error) bool { return errors.Is(err, job.ErrRecordNotFound) }}},
	}.HandleTx(broadcastUnread)
}

// RoomNotice is internal to the retained log. The socket verifies the original
// membership and sends only the room and timestamp to the browser.
type RoomNotice struct {
	MembershipID int64
	RoomID       int64
	At           float64
}

func UnreadTopic(user int64) string { return fmt.Sprintf("user:%d:unreads", user) }

func noticeRecipients(q record.Relation[Membership]) record.Relation[Membership] {
	return q.Where(Memberships.UnreadAt.IsNotNull().Or(disconnected().Not()))
}

func (n RoomNotice) Visible(ctx context.Context, db record.DB, s Session, unread bool) (bool, error) {
	q := s.RoomMembership(n.RoomID).Where(Memberships.ID.Eq(n.MembershipID))
	if unread {
		q = noticeRecipients(q)
	} else {
		q = q.Where(Memberships.UnreadAt.IsNull())
	}
	return q.Exists(ctx, db)
}

// Commit each page and its cursor together, then release the transaction.
func broadcastUnread(ctx context.Context, tx pgx.Tx, _ int64, page unreadPage) error {
	return job.RunCursor(ctx, job.Step{Name: "recipients"}, page.After, func(cursor *job.Cursor[int64]) error {
		return broadcastPage(ctx, tx, page.Message.Record, cursor)
	})
}

func broadcastPage(ctx context.Context, tx pgx.Tx, msg *Message, cursor *job.Cursor[int64]) error {
	const size = 256
	recipients := noticeRecipients(Memberships.Where(Memberships.RoomID.Eq(msg.RoomID),
		Memberships.CreatedAt.Lte(msg.CreatedAt), Memberships.ID.Gt(cursor.Value())))
	members, err := recipients.Order(Memberships.ID.Asc()).Limit(size+1).All(ctx, tx)
	if err != nil {
		return err
	}
	batch := make([]cable.Broadcast, 0, min(size, len(members)))
	for _, m := range members[:min(size, len(members))] {
		data, err := json.Marshal(RoomNotice{m.ID, msg.RoomID, float64(msg.CreatedAt.UnixMicro()) / 1e6})
		if err != nil {
			return err
		}
		batch = append(batch, cable.Broadcast{Topic: UnreadTopic(m.UserID), Payload: data})
	}
	if err := (cable.Postgres{DB: tx}).BroadcastBatch(ctx, batch); err != nil {
		return err
	}
	if len(members) > size {
		return cursor.Pause(members[size-1].ID)
	}
	return nil
}

func broadcastRead(ctx context.Context, tx pgx.Tx, user, room, member int64) error {
	// Use the same clock as messages.created_at across all application servers.
	var at float64
	if err := tx.QueryRow(ctx, "SELECT extract(epoch FROM clock_timestamp())::float8").Scan(&at); err != nil {
		return err
	}
	data, err := json.Marshal(RoomNotice{member, room, at})
	if err != nil {
		return err
	}
	_, err = (cable.Postgres{DB: tx}).Broadcast(ctx, ReadTopic(user), data)
	return err
}
