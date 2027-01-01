package chat

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
)

const hooks job.Queue[int64] = "bots.webhook"

type webhookDelivery struct{ ID, BotID int64 }

func (m Message) enqueueWebhooks(ctx context.Context, tx record.Tx, direct bool, refs []string) error {
	var deliveries []webhookDelivery
	var err error
	if direct {
		deliveries, err = directWebhooks(ctx, tx, m.ID, m.RoomID, m.CreatorID)
	} else {
		// IN deduplicates repeated mentions and permits a full membership key lookup.
		deliveries, err = mentionedWebhooks(ctx, tx, m.ID, m.RoomID, m.CreatorID, refs)
	}
	if err != nil {
		return err
	}
	jobs := make([]job.Entry[int64], len(deliveries))
	for i, d := range deliveries {
		// One at a time for each bot, so a slow one can't hold up the others.
		jobs[i] = job.Entry[int64]{Value: d.ID, Options: job.Options{Concurrency: job.Concurrency{Key: "bot-" + strconv.FormatInt(d.BotID, 10)}}}
	}
	return hooks.EnqueueBatch(ctx, tx, jobs)
}

type webhookPayload struct {
	User struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"user"`
	Room struct {
		ID      int64   `json:"id"`
		Name    *string `json:"name"`
		Path    string  `json:"path"`
		APIPath string  `json:"api_path"`
	} `json:"room"`
	Message struct {
		ID   int64 `json:"id"`
		Body struct {
			HTML  string `json:"html"`
			Plain string `json:"plain"`
		} `json:"body"`
		Path string `json:"path"`
	} `json:"message"`
}

type webhookRequest struct {
	asked    time.Time
	endpoint string
	payload  webhookPayload
}

func loadWebhook(ctx context.Context, db record.DB, id int64) (webhookRequest, error) {
	row, err := webhookMessage(ctx, db, id)
	if err != nil {
		return webhookRequest{}, err
	}
	bot := accounts.BotCredential{UserID: row.UserID, Token: row.Token}
	req := webhookRequest{endpoint: row.WebhookURL, asked: time.UnixMicro(row.CreatedAt)}
	p := &req.payload
	p.User.ID, p.User.Name = row.AuthorID, row.Name
	// Direct room names depend on the viewer and are null in webhook payloads.
	p.Room.ID, p.Room.Name = row.RoomID, row.RoomName
	p.Message.ID = row.MessageID
	p.Room.Path = paths.BotMessages(p.Room.ID, bot.Key())
	p.Room.APIPath = paths.BotMessages(p.Room.ID, "bot")
	p.Message.Path = paths.AtMessage(p.Room.ID, p.Message.ID)
	bodies, err := messageBodies(ctx, db, p.Room.ID, []string{row.Body}, "")
	if err != nil {
		return webhookRequest{}, err
	}
	body := bodies[0]
	p.Message.Body.HTML = string(body.content.HTML)
	plain := plainTextBody(body.content.Text, row.Filename)
	if !body.content.ordinary && strings.TrimSpace(body.content.Text) != "" {
		// Remove the recipient's signed slots without deleting ordinary
		// occurrences of their name or another user's identical label.
		recipient := strconv.FormatInt(bot.UserID, 10)
		plain, err = body.plain(recipient)
		if err != nil {
			return webhookRequest{}, err
		}
	}
	p.Message.Body.Plain = strings.TrimSpace(plain)
	return req, nil
}

func Webhooks(db record.DB, limit AttachmentLimit, render AppendPost) (job.Poll, error) {
	return hooks.Handle(func(ctx context.Context, _ int64, id int64) error {
		req, err := sqlite.Snapshot(ctx, db, func(reader record.DB) (webhookRequest, error) { return loadWebhook(ctx, reader, id) })
		if report.IsOnly(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		reply, err := req.post(ctx, limit)
		if err != nil {
			return err
		}
		if reply.File != nil {
			defer func() { report.Send(ctx, reply.File.Close(), report.Options{Source: "campfire.webhook"}) }()
		}
		return finishWebhook(ctx, db, id, reply, render)
	}).Poll(db)
}

// Consume the delivery and publish the reply together. A cancellation
// during HTTP or a redelivery after commit leaves no row to consume.
func finishWebhook(ctx context.Context, db record.DB, id int64, d Draft, render AppendPost) error {
	file, err := d.attachment()
	if err != nil {
		return err
	}
	return db.Transaction(ctx, func(tx record.Tx) error {
		delivery, err := consumeWebhook(ctx, tx, id)
		if report.IsOnly(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if d.File == nil && d.Body == "" {
			return nil
		}
		_, err = d.insert(ctx, events.Write{Tx: tx}, delivery.RoomID, delivery.BotID, file, false, render)
		return err
	})
}
