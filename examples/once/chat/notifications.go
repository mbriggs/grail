package chat

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/webpush"
	"golang.org/x/sync/errgroup"
)

type pushJob struct {
	Message int64 `json:"message,omitempty"`
	Device  int64 `json:"device,omitempty"`
	User    int64 `json:"user,omitempty"`
}

const pushes sqlitejob.Queue[pushJob] = "rooms.push"

func (m Message) enqueuePush(ctx context.Context, tx *sqlite.Tx) error {
	if any, err := accounts.HasDevices(ctx, tx); err != nil || !any {
		return err
	}
	return pushes.Enqueue(ctx, tx, pushJob{Message: m.ID})
}

type notification struct {
	Title   string `json:"title"`
	Options struct {
		Body string `json:"body"`
		Icon string `json:"icon"`
		Data struct {
			Path  string  `json:"path"`
			Badge int     `json:"badge"`
			Room  int64   `json:"room_id"`
			At    float64 `json:"at"`
		} `json:"data"`
	} `json:"options"`
}

type destination struct {
	accounts.PushSubscription
	badge int
}

type pushBatch struct {
	notice  notification
	devices []destination
}

// Select only devices we can send to concurrently. A device waiting behind
// an earlier delivery needs a fresh membership check and mention labels.
const pushConcurrency = 10

type pushCursor struct{ user, device int64 }

// Read the message, signed mentions, access and badges together. Release
// the snapshot before any DNS lookup or provider call.
func (j pushJob) notifications(ctx context.Context, db sqlite.DB, after pushCursor) (pushBatch, error) {
	if j.Device != 0 {
		return j.test(ctx, db)
	}
	var batch pushBatch
	var m Message
	var author, room, kind, filename string
	err := sqlite.ScanRow(ctx, db, `SELECT m.body,m.created_at,m.room_id,m.creator_id,u.name,r.name,r.type,coalesce(f.filename,'')
 FROM messages m LEFT JOIN message_files f ON f.message_id=m.id JOIN users u ON u.id=m.creator_id JOIN rooms r ON r.id=m.room_id WHERE m.id=?`, []any{j.Message},
		&m.Body, &m.CreatedAt, &m.RoomID, &m.CreatorID, &author, &room, &kind, &filename)
	if errors.Is(err, sql.ErrNoRows) {
		return batch, nil
	}
	if err != nil {
		return batch, err
	}
	resolved, err := resolveBody(ctx, db, m.RoomID, m.Body)
	if err != nil {
		return batch, err
	}
	mentions, err := json.Marshal(resolved.doc.References())
	if err != nil {
		return batch, err
	}
	batch.devices, err = m.destinations(ctx, db, after, string(mentions))
	if err != nil || len(batch.devices) == 0 {
		return batch, err
	}
	text, err := resolved.plain("")
	if err != nil {
		return batch, err
	}
	if strings.TrimSpace(text) == "" {
		text = filename
	}
	// Three fields of 200 runes fit one push record even when JSON
	// escapes every rune as six bytes. Keep the limits independent so a
	// long name cannot crowd out the message.
	text = richtext.Truncate(text, 200, "…")
	author = richtext.Truncate(author, 200, "…")
	n := &batch.notice
	n.Title, n.Options.Body = author, text
	if kind != Direct {
		n.Title, n.Options.Body = richtext.Truncate(room, 200, "…"), author+": "+text
	}
	n.Options.Icon = "/account/logo"
	data := &n.Options.Data
	data.Path = "/rooms/" + strconv.FormatInt(m.RoomID, 10)
	data.Room, data.At = m.RoomID, float64(m.CreatedAt)/1e6
	return batch, nil
}

// Seek by room membership first. Ordering by device alone would sort
// the whole room again for every page.
const roomDevices = ` JOIN memberships m ON m.user_id=u.id AND m.room_id=?
 WHERE (m.user_id,p.id)>(?,?) AND u.status='active' AND u.id<>?
 AND (m.involvement='everything' OR (m.involvement='mentions' AND u.id IN (SELECT value FROM json_each(?))))
 AND NOT EXISTS (SELECT 1 FROM room_presences v
 WHERE v.room_id=m.room_id AND v.user_id=u.id AND v.present_until>=? AND v.expires_at>?)
 ORDER BY m.user_id,p.id LIMIT ?`

func (m Message) destinations(ctx context.Context, db sqlite.DB, after pushCursor, mentions string) ([]destination, error) {
	now := time.Now()
	return destinations(ctx, db, roomDevices, m.RoomID, after.user, after.device, m.CreatorID, mentions, now.UnixMicro(), now.Unix(), pushConcurrency)
}

const deviceBadges = `SELECT p.id,p.user_id,p.endpoint,p.p256dh_key,p.auth_key,p.updated_at,
 (SELECT count(*) FROM memberships WHERE user_id=p.user_id AND unread_at IS NOT NULL)
 FROM push_subscriptions p JOIN users u ON u.id=p.user_id
`

func destinations(ctx context.Context, db sqlite.DB, where string, args ...any) ([]destination, error) {
	return sqlite.Collect(ctx, db, deviceBadges+where, args, func(row sqlite.Row) (destination, error) {
		var d destination
		err := row.Scan(&d.ID, &d.UserID, &d.Endpoint, &d.P256dhKey, &d.AuthKey, &d.UpdatedAt, &d.badge)
		return d, err
	})
}

type pushDelivery func(context.Context, accounts.PushSubscription, []byte) error

func PushMessages(db *sql.DB, deliver pushDelivery) job.Poll {
	return pushes.Poll(db, func(ctx context.Context, _ int64, j pushJob) error {
		var after pushCursor
		for {
			batch, err := sqlite.Snapshot(ctx, db, func(db sqlite.DB) (pushBatch, error) { return j.notifications(ctx, db, after) })
			if err != nil {
				return err
			}
			var sends errgroup.Group
			for _, d := range batch.devices {
				sends.Go(func() error { return deliver.attempt(ctx, db, d, batch.notice) })
				after = pushCursor{d.UserID, d.ID}
			}
			if err := sends.Wait(); err != nil {
				return err
			}
			if len(batch.devices) < pushConcurrency {
				return nil
			}
		}
	})
}

// Each device runs outside the queue worker's panic handler. Report its
// failure independently so a retry won't duplicate successful deliveries.
// Only worker cancellation should release the job for another attempt.
func (deliver pushDelivery) attempt(ctx context.Context, db *sql.DB, d destination, n notification) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx = report.Scope(ctx)
	defer func() {
		if recover() != nil {
			// A provider panic may contain the private subscription URL.
			report.Send(ctx, errors.New("push delivery panicked"), report.Options{Source: "campfire.push", Severity: report.Error})
			err = ctx.Err()
		}
	}()
	if err := deliver.send(ctx, db, d, n); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		report.Send(ctx, err, report.Options{Source: "campfire.push"})
	}
	return nil
}

func (deliver pushDelivery) send(ctx context.Context, db *sql.DB, d destination, n notification) error {
	n.Options.Data.Badge = d.badge
	payload, err := json.Marshal(n)
	if err != nil {
		return err
	}
	err = deliver(ctx, d.PushSubscription, payload)
	if errors.Is(err, webpush.ErrExpired) {
		return d.Expire(ctx, db)
	}
	return err
}

// TestNotification restricts both enqueue and delivery to the signed-in
// user's device. Deleting it before the worker runs cancels the test.
func TestNotification(ctx context.Context, db *sql.DB, user, device int64) error {
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		if err := accounts.CheckDevice(ctx, tx, user, device); err != nil {
			return err
		}
		return pushes.Enqueue(ctx, tx, pushJob{Device: device, User: user})
	})
}

func (j pushJob) test(ctx context.Context, db sqlite.DB) (pushBatch, error) {
	var b pushBatch
	devices, err := destinations(ctx, db, `WHERE p.id=? AND p.user_id=? AND u.status='active'`, j.Device, j.User)
	if err != nil {
		return b, err
	}
	b.devices = devices
	b.notice.Title = "Campfire Test"
	b.notice.Options.Body = rand.Text()
	b.notice.Options.Icon = "/account/logo"
	b.notice.Options.Data.Path = "/users/me/push_subscriptions"
	return b, nil
}
