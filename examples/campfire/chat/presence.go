package chat

import (
	"context"
	"encoding/json/v2"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/record"
)

const presenceLifetime = time.Minute

// Enter gives each subscription its own presence row. A late close cannot
// disconnect another tab, and a removed membership cannot be renewed after
// the user rejoins.
func Enter(ctx context.Context, store events.Store, token string, room int64) (Visit, error) {
	return record.Transaction(ctx, store.DB, func(tx record.Tx) (Visit, error) {
		now := time.Now()
		entry, err := enterRoom(ctx, tx, now.Add(presenceLifetime).UnixMicro(), room, accounts.TokenDigest(token), now.Unix())
		if err != nil {
			return Visit{}, err
		}
		v := Visit{RoomID: room, ID: entry.ID, UserID: entry.UserID}
		return v, v.read(ctx, store.In(tx))
	})
}

func (v Visit) read(ctx context.Context, w events.Write) error {
	tx := w.Tx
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
	_, err = w.Log().Broadcast(ctx, DirectoryTopic(v.UserID), read)
	return err
}

func (v Visit) Present(ctx context.Context, store events.Store) error {
	return store.DB.Transaction(ctx, func(tx record.Tx) error {
		if err := v.renew(ctx, tx, true); err != nil {
			return err
		}
		return v.read(ctx, store.In(tx))
	})
}

// Refresh extends presence without acknowledging unread messages. An absent
// tab must explicitly return before it can renew.
func (v Visit) Refresh(ctx context.Context, db record.DB) error {
	return v.renew(ctx, db, false)
}

func (v Visit) renew(ctx context.Context, db record.DB, present bool) error {
	now := time.Now()
	_, err := renewVisit(ctx, db, now.Add(presenceLifetime).UnixMicro(), v.ID, v.UserID, v.RoomID, present, now.Unix())
	return err
}

func (v Visit) Absent(ctx context.Context, db record.DB) error {
	_, err := Visits.Where(Visits.ID.Eq(v.ID)).UpdateAll(ctx, db, Visits.PresentUntil.Null())
	return err
}

func (v Visit) Leave(ctx context.Context, db record.DB) error {
	_, err := Visits.Where(Visits.ID.Eq(v.ID)).DeleteAll(ctx, db)
	return err
}

// TrimVisits reclaims subscriptions that missed Leave. A missed heartbeat
// alone is reversible, even when the tab is explicitly absent.
func TrimVisits(ctx context.Context, db record.DB, limit int) (int64, error) {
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
func (m Message) markUnread(ctx context.Context, w events.Write, direct bool) error {
	tx := w.Tx
	var batch []cable.Broadcast
	refresh := func(user int64) error {
		batch = append(batch, directoryRefresh(user))
		return nil
	}
	seconds := m.CreatedAt / 1_000_000
	if err := markReadersUnread(ctx, tx, m.CreatedAt, m.RoomID, seconds, m.CreatorID, direct, refresh); err != nil {
		return err
	}
	if direct {
		if err := liveReaders(ctx, tx, m.CreatedAt, m.RoomID, seconds, refresh); err != nil {
			return err
		}
	}
	return w.Log().BroadcastBatch(ctx, batch)
}
