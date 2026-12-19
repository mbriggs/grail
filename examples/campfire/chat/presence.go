package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/record/sqlite"
)

const presenceLifetime = time.Minute

// Each subscription owns its row. A late close cannot disconnect another
// tab, and a removed membership cannot be renewed after the user rejoins.
func Enter(ctx context.Context, db *sql.DB, token string, room int64) (Visit, error) {
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (Visit, error) {
		now := time.Now()
		v := Visit{RoomID: room}
		err := tx.QueryRowContext(ctx, `INSERT INTO visits(room_id,user_id,session_id,present_until,retire_at)
 SELECT m.room_id,m.user_id,s.id,?,s.expires_at FROM sessions s JOIN users u ON u.id=s.user_id
 JOIN memberships m ON m.user_id=u.id WHERE m.room_id=? AND s.token_digest=?
 AND s.expires_at>? AND u.status='active' AND u.role<>'bot'
 RETURNING id,user_id`, now.Add(presenceLifetime).UnixMicro(), room, accounts.TokenDigest(token), now.Unix()).Scan(&v.ID, &v.UserID)
		if err != nil {
			return Visit{}, err
		}
		return v, v.read(ctx, tx)
	})
}

func (v Visit) read(ctx context.Context, tx *sqlite.Tx) error {
	n, err := Memberships.Where(Memberships.RoomID.Eq(v.RoomID), Memberships.UserID.Eq(v.UserID), Memberships.UnreadAt.IsNotNull()).UpdateAll(ctx, tx, Memberships.UnreadAt.Null())
	if err != nil {
		return err
	}
	// A notification can arrive even when another tab cleared the badge.
	// Timestamp the read while this transaction still excludes new posts.
	read, err := json.Marshal(struct {
		Room    int64   `json:"room_id"`
		At      float64 `json:"at"`
		Refresh bool    `json:"refresh"`
	}{v.RoomID, float64(time.Now().UnixMicro()) / 1e6, n != 0})
	if err != nil {
		return err
	}
	_, err = (cable.SQLite{DB: tx}).Broadcast(ctx, DirectoryTopic(v.UserID), read)
	return err
}

func (v Visit) Present(ctx context.Context, db *sql.DB) error {
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		if err := v.renew(ctx, tx, true); err != nil {
			return err
		}
		return v.read(ctx, tx)
	})
}

// Heartbeats extend presence without acknowledging unread messages.
// An absent tab must explicitly return before it can renew.
func (v Visit) Refresh(ctx context.Context, db *sql.DB) error {
	return v.renew(ctx, db, false)
}

func (v Visit) renew(ctx context.Context, db sqlite.DB, present bool) error {
	now := time.Now()
	var id int64
	return sqlite.ScanRow(ctx, db, `UPDATE visits SET present_until=? WHERE id=? AND user_id=? AND room_id=?
 AND (? OR present_until IS NOT NULL) AND EXISTS (
 SELECT 1 FROM sessions s JOIN users u ON s.user_id=u.id
 WHERE s.id=visits.session_id AND s.expires_at>? AND u.status='active')
 RETURNING id`, []any{now.Add(presenceLifetime).UnixMicro(), v.ID, v.UserID, v.RoomID, present, now.Unix()}, &id)
}

func (v Visit) Absent(ctx context.Context, db *sql.DB) error {
	_, err := Visits.Where(Visits.ID.Eq(v.ID)).UpdateAll(ctx, db, Visits.PresentUntil.Null())
	return err
}

func (v Visit) Leave(ctx context.Context, db *sql.DB) error {
	_, err := Visits.Where(Visits.ID.Eq(v.ID)).DeleteAll(ctx, db)
	return err
}

// TrimVisits reclaims subscriptions that missed Leave. A missed heartbeat
// alone is reversible, even when the tab is explicitly absent.
func TrimVisits(ctx context.Context, db *sql.DB, limit int) (int64, error) {
	deadline := Visits.RetireAt
	expired := Visits.Where(deadline.Lte(time.Now().Unix()))
	// Leave SQLite's writer available when the sweep is idle.
	if due, err := expired.Exists(ctx, db); err != nil || !due {
		return 0, err
	}
	page := expired.Order(deadline.Asc()).Limit(limit)
	return Visits.Where(Visits.ID.InQuery(Visits.ID.SelectFrom(page))).DeleteAll(ctx, db)
}

// Shared rooms preserve the first unread timestamp. Direct conversations
// also move up the sidebar for live readers, including the sender.
func (m Message) markUnread(ctx context.Context, tx *sqlite.Tx, direct bool) error {
	const visible = ` WHERE room_id=?2 AND involvement<>'invisible'`
	const present = ` EXISTS (SELECT 1 FROM room_presences v
 WHERE v.room_id=?2 AND v.user_id=memberships.user_id AND v.present_until>=?1 AND v.expires_at>?3)`
	args := []any{m.CreatedAt, m.RoomID, m.CreatedAt / 1_000_000}
	refresh := func(row sqlite.Row) (cable.Broadcast, error) {
		var user int64
		err := row.Scan(&user)
		return directoryRefresh(user), err
	}
	batch, err := sqlite.Collect(ctx, tx, `UPDATE memberships SET unread_at=?1`+visible+
		` AND user_id<>?4 AND (unread_at IS NULL OR ?5) AND NOT`+present+` RETURNING user_id`,
		append(args, m.CreatorID, direct), refresh)
	if err != nil {
		return err
	}
	if direct {
		live, err := sqlite.Collect(ctx, tx, `SELECT user_id FROM memberships`+visible+` AND`+present, args, refresh)
		if err != nil {
			return err
		}
		batch = append(batch, live...)
	}
	return (cable.SQLite{DB: tx}).BroadcastBatch(ctx, batch)
}
