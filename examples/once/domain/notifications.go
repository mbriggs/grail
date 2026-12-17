package domain

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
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
	if any, err := PushSubscriptions.Exists(ctx, tx); err != nil || !any {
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
	PushSubscription
	badge int
}

type pushBatch struct {
	notice  notification
	devices []destination
}

const batchSize = 100

// Read the message, signed mentions, access and badges together. Release
// the snapshot before any DNS lookup or provider call.
func (j pushJob) notifications(ctx context.Context, db sqlite.DB, after int64) (pushBatch, error) {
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
	a := attachments{previews{}, make(map[string]string)}
	docs, labels, err := a.resolve(ctx, db, m.RoomID, []string{m.Body}, "")
	if err != nil {
		return batch, err
	}
	mentions, err := json.Marshal(docs[0].References())
	if err != nil {
		return batch, err
	}
	batch.devices, err = m.destinations(ctx, db, after, string(mentions))
	if err != nil || len(batch.devices) == 0 {
		return batch, err
	}
	text, err := plainMessage(docs[0], labels, "")
	if err != nil {
		return batch, err
	}
	if strings.TrimSpace(text) == "" {
		text = filename
	}
	if utf8.RuneCountInString(text) > 200 {
		text = string([]rune(text)[:199]) + "…"
	}
	n := &batch.notice
	n.Title, n.Options.Body = author, text
	if kind != Direct {
		n.Title, n.Options.Body = room, author+": "+text
	}
	n.Options.Icon = "/account/logo"
	data := &n.Options.Data
	data.Path = "/rooms/" + strconv.FormatInt(m.RoomID, 10)
	data.Room, data.At = m.RoomID, float64(m.CreatedAt)/1e6
	return batch, nil
}

func (m Message) destinations(ctx context.Context, db sqlite.DB, after int64, mentions string) ([]destination, error) {
	now := time.Now()
	return destinations(ctx, db, ` JOIN memberships m ON m.user_id=u.id AND m.room_id=?
 WHERE p.id>? AND u.status='active' AND u.id<>?
 AND (m.involvement='everything' OR (m.involvement='mentions' AND u.id IN (SELECT value FROM json_each(?))))
 AND NOT EXISTS (SELECT 1 FROM visits v JOIN sessions s ON s.id=v.session_id
 WHERE v.room_id=m.room_id AND v.user_id=u.id AND v.present_until>=? AND s.expires_at>?)
 ORDER BY p.id LIMIT ?`, m.RoomID, after, m.CreatorID, mentions, now.UnixMicro(), now.Unix(), batchSize)
}

func destinations(ctx context.Context, db sqlite.DB, where string, args ...any) ([]destination, error) {
	rows, err := db.QueryContext(ctx, `SELECT p.id,p.user_id,p.endpoint,p.p256dh_key,p.auth_key,p.updated_at,
 (SELECT count(*) FROM memberships WHERE user_id=p.user_id AND unread_at IS NOT NULL)
 FROM push_subscriptions p JOIN users u ON u.id=p.user_id
`+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var devices []destination
	for rows.Next() {
		var d destination
		if err := rows.Scan(&d.ID, &d.UserID, &d.Endpoint, &d.P256dhKey, &d.AuthKey, &d.UpdatedAt, &d.badge); err != nil {
			return nil, err
		}
		devices = append(devices, d)
	}
	return devices, rows.Err()
}

type pushDelivery func(context.Context, PushSubscription, []byte) error

func PushMessages(db *sql.DB, deliver pushDelivery) job.Poll {
	return pushes.Poll(db, func(ctx context.Context, _ int64, j pushJob) error {
		var after int64
		for {
			batch, err := sqlite.Snapshot(ctx, db, func(db sqlite.DB) (pushBatch, error) { return j.notifications(ctx, db, after) })
			if err != nil {
				return err
			}
			var sends errgroup.Group
			sends.SetLimit(10)
			for _, d := range batch.devices {
				sends.Go(func() error {
					if err := ctx.Err(); err != nil {
						return err
					}
					if err := deliver.send(ctx, db, d, batch.notice); err != nil {
						// One rejected device must not replay the room's other notifications.
						report.Send(ctx, err, report.Options{Source: "campfire.push"})
					}
					return nil
				})
				after = d.ID
			}
			if err := sends.Wait(); err != nil {
				return err
			}
			if len(batch.devices) < batchSize {
				return nil
			}
		}
	})
}

func (deliver pushDelivery) send(ctx context.Context, db *sql.DB, d destination, n notification) error {
	n.Options.Data.Badge = d.badge
	payload, err := json.Marshal(n)
	if err != nil {
		return err
	}
	err = deliver(ctx, d.PushSubscription, payload)
	if errors.Is(err, webpush.ErrExpired) {
		_, err = PushSubscriptions.Where(PushSubscriptions.ID.Eq(d.ID), PushSubscriptions.UpdatedAt.Eq(d.UpdatedAt)).DeleteAll(ctx, db)
	}
	return err
}

// TestNotification restricts both enqueue and delivery to the signed-in
// user's device. Deleting it before the worker runs cancels the test.
func TestNotification(ctx context.Context, db *sql.DB, user, device int64) error {
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		if _, err := PushSubscriptions.Where(PushSubscriptions.UserID.Eq(user), PushSubscriptions.ID.Eq(device)).First(ctx, tx); err != nil {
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
