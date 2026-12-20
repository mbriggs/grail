//go:build !grail_sqlite

package deliveries

import (
	"context"
	"io"
	"net/mail"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/record"
)

// Capture records at most one message per job in the PostgreSQL job schema.
// A retry keeps the first committed message.
func Capture(ctx context.Context, tx pgx.Tx, jobID int64, m mailer.Message) error {
	if err := m.CheckCapture(); err != nil {
		return err
	}
	single, to := captureTo(m.To)
	_, err := tx.Exec(ctx, `INSERT INTO grail_jobs.deliveries(
 job_id,recipient,subject,body,recipient_name,from_name,reply_to,reply_to_name,sender,message_id,html,attachments,
 to_addresses,cc_addresses,bcc_addresses,in_reply_to,reference_ids,auto_reply,headers)
 VALUES ($1,$2,$3,$4,nullif($5,''),nullif($6,''),nullif($7,''),nullif($8,''),
 nullif($9,''),nullif($10,''),nullif($11,''),$12,$13,$14,$15,nullif($16,''),$17,$18,$19)
 ON CONFLICT(job_id) DO NOTHING`, jobID, single.Address, m.Subject, m.Body,
		single.Name, m.From.Name, m.ReplyTo.Address, m.ReplyTo.Name, m.From.Address, m.ID, string(m.HTML), optionalList(m.Attachments),
		optionalList(to), optionalList(m.Cc), optionalList(m.Bcc), m.InReplyTo, optionalList(m.References), m.AutoReply, optionalList(m.Headers))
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
func All(ctx context.Context, db record.DB) ([]mailer.Message, error) {
	rows, err := db.Query(ctx, `SELECT recipient,subject,body,
 coalesce(recipient_name,''),coalesce(from_name,''),coalesce(reply_to,''),coalesce(reply_to_name,''),
 coalesce(sender,''),coalesce(message_id,''),coalesce(html,''),attachments,to_addresses,cc_addresses,bcc_addresses,
 coalesce(in_reply_to,''),reference_ids,auto_reply,headers
 FROM grail_jobs.deliveries ORDER BY job_id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (mailer.Message, error) {
		var single mail.Address
		var m mailer.Message
		err := row.Scan(&single.Address, &m.Subject, &m.Body, &single.Name, &m.From.Name,
			&m.ReplyTo.Address, &m.ReplyTo.Name, &m.From.Address, &m.ID, &m.HTML, &m.Attachments, &m.To, &m.Cc, &m.Bcc, &m.InReplyTo, &m.References, &m.AutoReply, &m.Headers)
		if err == nil {
			err = restoreTo(&m, single)
		}
		return m, err
	})
}

// WriteMailbox prints local deliveries in job order. HTML-only messages
// show a marker so the terminal never needs to interpret HTML.
func WriteMailbox(ctx context.Context, db record.DB, out io.Writer) error {
	rows, err := db.Query(ctx, `SELECT recipient,to_addresses,cc_addresses,subject,
 CASE WHEN body='' AND html<>'' THEN '[HTML only]' ELSE body END
 FROM grail_jobs.deliveries ORDER BY job_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var recipient, subject, body string
		var to, cc []mail.Address
		if err := rows.Scan(&recipient, &to, &cc, &subject, &body); err != nil {
			return err
		}
		if err := writePreview(out, recipient, to, cc, subject, body); err != nil {
			return err
		}
	}
	return rows.Err()
}
