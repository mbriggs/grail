package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/signed"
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
// membership before sending activity. The message key stays server-side.
type RoomNotice struct {
	MembershipID int64
	RoomID       int64
	At           float64
	MessageID    int64 `json:",omitempty"`
}

func UnreadTopic(user int64) string { return fmt.Sprintf("user:%d:unreads", user) }

func noticeRecipients(q record.Relation[Membership]) record.Relation[Membership] {
	return q.Where(Memberships.UnreadAt.IsNotNull().Or(disconnected().Not()))
}

// Delivery checks the session, membership lifetime, presence, preference and
// current message in one snapshot. Read receipts and legacy unread notices
// without a message key can change the badge but never trigger an alert.
func (n RoomNotice) Delivery(ctx context.Context, db record.DB, s Session, unread bool, links *signed.Verifier[string]) (visible, alert bool, err error) {
	q := s.RoomMembership(n.RoomID).Where(Memberships.ID.Eq(n.MembershipID))
	if !unread {
		visible, err = q.Where(Memberships.UnreadAt.IsNull()).Exists(ctx, db)
		return visible, false, err
	}
	q = noticeRecipients(q)
	if n.MessageID == 0 {
		visible, err = q.Exists(ctx, db)
		return visible, false, err
	}
	other := Messages.Where(Messages.ID.Eq(n.MessageID), Messages.RoomID.Eq(n.RoomID), Messages.CreatorID.Ne(s.UserID))
	body := arel.Scalar[*Membership](Messages.BodyHtml.SelectFrom(other))
	type recipient struct {
		Involvement string
		UnreadAt    *time.Time `db:"unread_at"`
		Away        bool
		Markup      *string
	}
	rows, err := record.Scan[recipient](ctx, db, q.Query().Project(Memberships.Involvement, Memberships.UnreadAt, disconnected().As("away"), body.As("markup")))
	if err != nil || len(rows) == 0 {
		return false, false, err
	}
	r := rows[0]
	// If a read cleared this message, a later unread must not rearm it.
	if !r.Away || r.Markup == nil || r.UnreadAt == nil || float64(r.UnreadAt.UnixMicro())/1e6 > n.At {
		return true, false, nil
	}
	switch r.Involvement {
	case "everything":
		return true, true, nil
	case "mentions":
		return true, mentionsUser(*r.Markup, links, s.UserID), nil
	}
	return true, false, nil
}

func mentionsUser(markup string, links *signed.Verifier[string], user int64) bool {
	if links == nil || !strings.Contains(markup, "<action-text-attachment") {
		return false
	}
	doc, err := richtext.Scan(markup, links.Verify)
	if err != nil {
		return false
	}
	for _, gid := range doc.References() {
		if kind, id := inlineKey(gid); kind == "User" && id == user {
			return true
		}
	}
	return false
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
		data, err := json.Marshal(RoomNotice{MembershipID: m.ID, RoomID: msg.RoomID, At: float64(msg.CreatedAt.UnixMicro()) / 1e6, MessageID: msg.ID})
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
	data, err := json.Marshal(RoomNotice{MembershipID: member, RoomID: room, At: at})
	if err != nil {
		return err
	}
	_, err = (cable.Postgres{DB: tx}).Broadcast(ctx, ReadTopic(user), data)
	return err
}
