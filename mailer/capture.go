// Package mailer composes MIME messages and captures local deliveries.
package mailer

import (
	"context"
	"errors"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/record"
)

// Capture records at most one message per job in the PostgreSQL job schema.
// A retry keeps the first committed message.
func Capture(ctx context.Context, tx pgx.Tx, jobID int64, m Message) error {
	if err := m.checkCapture(); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO grail_jobs.deliveries(
 job_id,recipient,subject,body,recipient_name,from_name,reply_to,reply_to_name,sender,message_id,html,attachments,
 to_addresses,cc_addresses,bcc_addresses,in_reply_to,reference_ids,auto_reply)
 VALUES ($1,$2,$3,$4,nullif($5,''),nullif($6,''),nullif($7,''),nullif($8,''),
 nullif($9,''),nullif($10,''),nullif($11,''),$12,$13,$14,$15,nullif($16,''),$17,$18)
 ON CONFLICT(job_id) DO NOTHING`, jobID, m.Recipient, m.Subject, m.Body,
		m.RecipientName, m.FromName, m.ReplyTo, m.ReplyToName, m.From, m.ID, string(m.HTML), optionalList(m.Attachments),
		optionalList(m.To), optionalList(m.Cc), optionalList(m.Bcc), m.InReplyTo, optionalList(m.References), m.AutoReply)
	return err
}

// An empty optional list carries no data that should block a downgrade.
func optionalList[T any](list []T) []T {
	if len(list) == 0 {
		return nil
	}
	return list
}

// All reads captured parts in job order, including private Bcc addresses and attachment bytes.
func All(ctx context.Context, db record.DB) ([]Message, error) {
	rows, err := db.Query(ctx, `SELECT recipient,subject,body,
 coalesce(recipient_name,''),coalesce(from_name,''),coalesce(reply_to,''),coalesce(reply_to_name,''),
 coalesce(sender,''),coalesce(message_id,''),coalesce(html,''),attachments,to_addresses,cc_addresses,bcc_addresses,
 coalesce(in_reply_to,''),reference_ids,auto_reply
 FROM grail_jobs.deliveries ORDER BY job_id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Message, error) {
		var m Message
		err := row.Scan(&m.Recipient, &m.Subject, &m.Body, &m.RecipientName, &m.FromName,
			&m.ReplyTo, &m.ReplyToName, &m.From, &m.ID, &m.HTML, &m.Attachments, &m.To, &m.Cc, &m.Bcc, &m.InReplyTo, &m.References, &m.AutoReply)
		return m, err
	})
}

func (m Message) checkCapture() error {
	if _, err := m.Destinations(); err != nil {
		return err
	}
	if err := m.checkThread(); err != nil {
		return err
	}
	if _, err := m.inlineCount(); err != nil {
		return err
	}
	// JSON would silently replace invalid UTF-8 in attachment metadata.
	for _, a := range m.Attachments {
		if !utf8.ValidString(a.Name) || !utf8.ValidString(a.Type) {
			return errors.New("invalid UTF-8 in attachment metadata")
		}
	}
	return nil
}
