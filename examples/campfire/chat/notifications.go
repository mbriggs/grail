package chat

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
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

const pushes job.Queue[pushJob] = "rooms.push"

// After an outage, nobody wants a phone full of messages they have long read.
const pushWithin = time.Hour

func (m Message) enqueuePush(ctx context.Context, tx record.Tx) error {
	if any, err := accounts.HasDevices(ctx, tx); err != nil || !any {
		return err
	}
	return pushes.EnqueueWith(ctx, tx, pushJob{Message: m.ID}, job.Options{StartWithin: pushWithin})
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

type pushDevice struct {
	Endpoint, P256dhKey, AuthKey string
	ID, UserID, UpdatedAt        int64
	Badge                        int
}

func (d pushDevice) subscription() accounts.PushSubscription {
	return accounts.PushSubscription{ID: d.ID, UserID: d.UserID, Endpoint: d.Endpoint, P256dhKey: d.P256dhKey, AuthKey: d.AuthKey, UpdatedAt: d.UpdatedAt}
}

type pushBatch struct {
	devices []pushDevice
	notice  notification
}

// Select only devices we can send to concurrently. A device waiting behind
// an earlier delivery needs a fresh membership check and mention labels.
const pushConcurrency = 10

type pushCursor struct{ user, device int64 }

// Read the message, signed mentions, access and badges together. Release
// the snapshot before any DNS lookup or provider call.
func (j pushJob) notifications(ctx context.Context, db record.DB, after pushCursor) (pushBatch, error) {
	if j.Device != 0 {
		return j.test(ctx, db)
	}
	var batch pushBatch
	row, err := pushMessage(ctx, db, j.Message)
	if errors.Is(err, sql.ErrNoRows) {
		return batch, nil
	}
	if err != nil {
		return batch, err
	}
	m := Message{RoomID: row.RoomID, CreatorID: row.CreatorID, CreatedAt: row.CreatedAt, Body: row.Body}
	resolved, err := resolveBody(ctx, db, m.RoomID, m.Body)
	if err != nil {
		return batch, err
	}
	batch.devices, err = m.destinations(ctx, db, after, resolved.doc.References())
	if err != nil || len(batch.devices) == 0 {
		return batch, err
	}
	text, err := resolved.plain("")
	if err != nil {
		return batch, err
	}
	// Three fields of 200 runes fit one push record even when JSON
	// escapes every rune as six bytes. Keep the limits independent so a
	// long name cannot crowd out the message.
	text = richtext.Truncate(plainTextBody(text, row.Filename), 200, "…")
	author := richtext.Truncate(row.Author, 200, "…")
	n := &batch.notice
	n.Title, n.Options.Body = author, text
	if row.Kind != Direct {
		n.Title, n.Options.Body = richtext.Truncate(row.Room, 200, "…"), author+": "+text
	}
	n.Options.Icon = paths.LogoPath
	data := &n.Options.Data
	data.Path = paths.Room(m.RoomID)
	data.Room, data.At = m.RoomID, float64(m.CreatedAt)/1e6
	return batch, nil
}

// Seek by room membership first. Ordering by device alone would sort
// the whole room again for every page.
func (m Message) destinations(ctx context.Context, db record.DB, after pushCursor, mentions []string) ([]pushDevice, error) {
	now := time.Now()
	return roomDevices(ctx, db, m.RoomID, after.user, after.device, m.CreatorID, mentions, now.UnixMicro(), now.Unix(), pushConcurrency)
}

type pushDelivery func(context.Context, accounts.PushSubscription, []byte) error

func PushMessages(db record.DB, deliver pushDelivery) (job.Poll, error) {
	return pushes.Handle(func(ctx context.Context, _ int64, j pushJob) error {
		var after pushCursor
		for {
			batch, err := sqlite.Snapshot(ctx, db, func(db record.DB) (pushBatch, error) { return j.notifications(ctx, db, after) })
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
	}).Poll(db)
}

// Each device runs outside the queue worker's panic handler. Report its
// failure independently so a retry won't duplicate successful deliveries.
// Only worker cancellation should release the job for another attempt.
func (deliver pushDelivery) attempt(ctx context.Context, db record.DB, d pushDevice, n notification) (err error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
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

func (deliver pushDelivery) send(ctx context.Context, db record.DB, d pushDevice, n notification) error {
	n.Options.Data.Badge = d.Badge
	payload, err := json.Marshal(n)
	if err != nil {
		return err
	}
	err = deliver(ctx, d.subscription(), payload)
	if errors.Is(err, webpush.ErrExpired) {
		return d.subscription().Expire(ctx, db)
	}
	return err
}

// TestNotification restricts both enqueue and delivery to the signed-in
// user's device. Deleting it before the worker runs cancels the test.
func TestNotification(ctx context.Context, db record.DB, user, device int64) error {
	return db.Transaction(ctx, func(tx record.Tx) error {
		if _, err := accounts.Device(user, device).Take(ctx, tx); err != nil {
			return err
		}
		return pushes.Enqueue(ctx, tx, pushJob{Device: device, User: user})
	})
}

func (j pushJob) test(ctx context.Context, db record.DB) (pushBatch, error) {
	var b pushBatch
	devices, err := testDevices(ctx, db, j.Device, j.User)
	if err != nil {
		return b, err
	}
	b.devices = devices
	b.notice.Title = "Campfire Test"
	b.notice.Options.Body = rand.Text()
	b.notice.Options.Icon = paths.LogoPath
	b.notice.Options.Data.Path = paths.SubscriptionsPath
	return b, nil
}
