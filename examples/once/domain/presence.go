package domain

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/record/sqlite"
)

// Each subscription owns its row. A late close cannot disconnect another
// tab, and a removed membership cannot be renewed after the user rejoins.
func Enter(ctx context.Context, db *sql.DB, token string, room int64) (Visit, error) {
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (Visit, error) {
		now := time.Now()
		v := Visit{RoomID: room}
		err := tx.QueryRowContext(ctx, `INSERT INTO visits(room_id,user_id,session_id,present_until)
 SELECT m.room_id,m.user_id,s.id,? FROM sessions s JOIN users u ON u.id=s.user_id
 JOIN memberships m ON m.user_id=u.id WHERE m.room_id=? AND s.token_digest=?
 AND s.expires_at>? AND u.status='active' AND u.role<>'bot'
 RETURNING id,user_id`, now.Add(time.Minute).UnixMicro(), room, tokenDigest(token), now.Unix()).Scan(&v.ID, &v.UserID)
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
 RETURNING id`, []any{now.Add(time.Minute).UnixMicro(), v.ID, v.UserID, v.RoomID, present, now.Unix()}, &id)
}

func (v Visit) Absent(ctx context.Context, db *sql.DB) error {
	_, err := Visits.Where(Visits.ID.Eq(v.ID)).UpdateAll(ctx, db, Visits.PresentUntil.Null())
	return err
}

func (v Visit) Leave(ctx context.Context, db *sql.DB) error {
	_, err := Visits.Where(Visits.ID.Eq(v.ID)).DeleteAll(ctx, db)
	return err
}

// Shared rooms preserve the first unread timestamp. Direct conversations
// refresh the sidebar on every unread post. Notify only changed memberships.
func (m Message) markUnread(ctx context.Context, tx *sqlite.Tx) error {
	rows, err := tx.QueryContext(ctx, `UPDATE memberships SET unread_at=?1
 WHERE room_id=?2 AND user_id<>?3 AND involvement<>'invisible'
 AND (unread_at IS NULL OR (SELECT type FROM rooms WHERE id=?2)='Rooms::Direct')
 AND NOT EXISTS (SELECT 1 FROM visits v JOIN sessions s ON s.id=v.session_id
 WHERE v.room_id=?2 AND v.user_id=memberships.user_id AND v.present_until>=?1 AND s.expires_at>?4)
 RETURNING user_id`, m.CreatedAt, m.RoomID, m.CreatorID, m.CreatedAt/1_000_000)
	if err != nil {
		return err
	}
	defer rows.Close()
	var batch []cable.Broadcast
	for rows.Next() {
		var user int64
		if err := rows.Scan(&user); err != nil {
			return err
		}
		batch = append(batch, cable.Broadcast{Topic: DirectoryTopic(user), Payload: []byte("refresh")})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return (cable.SQLite{DB: tx}).BroadcastBatch(ctx, batch)
}
