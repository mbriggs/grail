package domain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
)

const hooks sqlitejob.Queue[int64] = "bots.webhook"

const webhookRecipients = `INSERT INTO webhook_deliveries(message_id,room_id,bot_id)
 SELECT ?,a.room_id,b.user_id FROM memberships a JOIN bot_credentials b ON b.user_id=a.user_id
 JOIN users u ON u.id=b.user_id
 WHERE a.room_id=? AND b.webhook_url<>'' AND b.user_id<>? AND u.status='active' AND u.role='bot'`

// IN deduplicates repeated mentions. Keep the shared-room query separate
// so SQLite can look up each membership by its complete primary key.
const mentionedBots = webhookRecipients + " AND a.user_id IN (SELECT value FROM json_each(?)) RETURNING id"

func (m Message) enqueueWebhooks(ctx context.Context, tx *sqlite.Tx, direct bool, refs []string) error {
	query := webhookRecipients + " RETURNING id"
	args := []any{m.ID, m.RoomID, m.CreatorID}
	if !direct {
		ids, err := json.Marshal(refs)
		if err != nil {
			return err
		}
		query = mentionedBots
		args = append(args, string(ids))
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var jobs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		jobs = append(jobs, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return hooks.EnqueueAll(ctx, tx, jobs)
}

type webhookPayload struct {
	User struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"user"`
	Room struct {
		ID      int64  `json:"id"`
		Name    string `json:"name"`
		Path    string `json:"path"`
		APIPath string `json:"api_path"`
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
	endpoint string
	payload  webhookPayload
}

func loadWebhook(ctx context.Context, db sqlite.DB, id int64) (webhookRequest, error) {
	var req webhookRequest
	var bot BotCredential
	var filename, source string
	p := &req.payload
	err := sqlite.ScanRow(ctx, db, `SELECT b.user_id,b.token,b.webhook_url,u.id,u.name,r.id,r.name,m.id,m.body,coalesce(f.filename,'')
 FROM webhook_deliveries d JOIN bot_credentials b ON b.user_id=d.bot_id
 JOIN users bot ON bot.id=b.user_id AND bot.role='bot' AND bot.status='active'
 JOIN messages m ON m.id=d.message_id AND m.room_id=d.room_id
 JOIN rooms r ON r.id=m.room_id JOIN users u ON u.id=m.creator_id
 LEFT JOIN message_files f ON f.message_id=m.id WHERE d.id=?`, []any{id}, &bot.UserID, &bot.Token, &req.endpoint, &p.User.ID, &p.User.Name, &p.Room.ID, &p.Room.Name, &p.Message.ID, &source, &filename)
	if err != nil {
		return webhookRequest{}, err
	}
	room := fmt.Sprintf("/rooms/%d", p.Room.ID)
	p.Room.Path = room + "/" + bot.Key() + "/messages"
	p.Room.APIPath = room + "/bot/messages"
	p.Message.Path = fmt.Sprintf("%s/@%d", room, p.Message.ID)
	bodies, err := messageBodies(ctx, db, p.Room.ID, []string{source}, "")
	if err != nil {
		return webhookRequest{}, err
	}
	body := bodies[0]
	p.Message.Body.HTML = string(body.content.HTML)
	p.Message.Body.Plain = filename
	if body.content.Text != "" {
		// Remove the recipient's signed slots without deleting ordinary
		// occurrences of their name or another user's identical label.
		recipient := strconv.FormatInt(bot.UserID, 10)
		content, err := body.doc.WithPlainText(func(id, label string) string {
			if id == recipient || strings.HasPrefix(id, "preview:") {
				return ""
			}
			if !strings.Contains(id, ":") {
				return "@" + label
			}
			return label
		}).Display(body.labels, "@someone")
		if err != nil {
			return webhookRequest{}, err
		}
		p.Message.Body.Plain = strings.TrimSpace(content.Text)
	}
	return req, nil
}

func Webhooks(db *sql.DB, limit AttachmentLimit, render func(Post) ([]byte, error)) job.Poll {
	return hooks.Poll(db, func(ctx context.Context, _ int64, id int64) error {
		req, err := sqlite.Snapshot(ctx, db, func(reader sqlite.DB) (webhookRequest, error) { return loadWebhook(ctx, reader, id) })
		if report.Single(err) && errors.Is(err, sql.ErrNoRows) {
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
			defer reply.File.Close()
		}
		return finishWebhook(ctx, db, id, reply, render)
	})
}

// Consume the delivery and publish the reply together. A cancellation
// during HTTP or a redelivery after commit leaves no row to consume.
func finishWebhook(ctx context.Context, db *sql.DB, id int64, d Draft, render func(Post) ([]byte, error)) error {
	file, err := d.attachment()
	if err != nil {
		return err
	}
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		var room, bot int64
		err := sqlite.ScanRow(ctx, tx, "DELETE FROM webhook_deliveries WHERE id=? RETURNING room_id,bot_id", []any{id}, &room, &bot)
		if report.Single(err) && errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if d.File == nil && d.Body == "" {
			return nil
		}
		_, err = d.insert(ctx, tx, room, bot, file, false, render)
		return err
	})
}
