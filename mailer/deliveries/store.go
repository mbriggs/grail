package deliveries

import (
	"context"
	"database/sql/driver"
	"encoding/json/v2"
	"errors"
	"io"
	"net/mail"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/wirejson"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/record"
)

// Capture records one local message in the job transaction.
// Use inside a HandleTx callback. A retry keeps the first committed message.
func Capture(ctx context.Context, tx record.Tx, jobID int64, m mailer.Message) error {
	if err := m.CheckCapture(); err != nil {
		return err
	}
	single, to := captureTo(m.To)
	dialect := tx.Dialect()
	query := `INSERT INTO grail_jobs.deliveries(
 job_id,recipient,subject,body,recipient_name,from_name,reply_to,reply_to_name,sender,message_id,html,attachments,
 to_addresses,cc_addresses,bcc_addresses,in_reply_to,reference_ids,auto_reply,headers)
 VALUES ($1,$2,$3,$4,nullif($5,''),nullif($6,''),nullif($7,''),nullif($8,''),
 nullif($9,''),nullif($10,''),nullif($11,''),$12,$13,$14,$15,nullif($16,''),$17,$18,$19)
 ON CONFLICT(job_id) DO NOTHING`
	if dialect == arel.SQLite {
		query = `INSERT INTO grail_jobs_deliveries(
 job_id,recipient,subject,body,recipient_name,from_name,reply_to,reply_to_name,sender,message_id,html,attachments,
 to_addresses,cc_addresses,bcc_addresses,in_reply_to,reference_ids,auto_reply,headers)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(job_id) DO NOTHING`
	}
	_, err := tx.Exec(ctx, query, jobID, single.Address, m.Subject, m.Body,
		single.Name, m.From.Name, m.ReplyTo.Address, m.ReplyTo.Name, m.From.Address, m.ID, string(m.HTML), listValue(dialect, m.Attachments),
		listValue(dialect, to), listValue(dialect, m.Cc), listValue(dialect, m.Bcc), m.InReplyTo, listValue(dialect, m.References), m.AutoReply, listValue(dialect, m.Headers))
	return err
}

// All reads local deliveries in job order, including private Bcc addresses and attachment bytes.
func All(ctx context.Context, db record.DB) (messages []mailer.Message, failure error) {
	dialect := db.Dialect()
	query := `SELECT recipient,subject,body,
 coalesce(recipient_name,''),coalesce(from_name,''),coalesce(reply_to,''),coalesce(reply_to_name,''),
 coalesce(sender,''),coalesce(message_id,''),coalesce(html,''),attachments,to_addresses,cc_addresses,bcc_addresses,
 coalesce(in_reply_to,''),reference_ids,auto_reply,headers
 FROM grail_jobs.deliveries ORDER BY job_id`
	if dialect == arel.SQLite {
		query = `SELECT recipient,subject,body,recipient_name,from_name,reply_to,reply_to_name,
 sender,message_id,html,attachments,to_addresses,cc_addresses,bcc_addresses,in_reply_to,reference_ids,auto_reply,headers
 FROM grail_jobs_deliveries ORDER BY job_id`
	}
	rows, err := db.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	messages = []mailer.Message{}
	for rows.Next() {
		var single mail.Address
		var m mailer.Message
		if err := rows.Scan(&single.Address, &m.Subject, &m.Body, &single.Name, &m.From.Name, &m.ReplyTo.Address, &m.ReplyTo.Name,
			&m.From.Address, &m.ID, &m.HTML, listDest(dialect, &m.Attachments), listDest(dialect, &m.To), listDest(dialect, &m.Cc),
			listDest(dialect, &m.Bcc), &m.InReplyTo, listDest(dialect, &m.References), &m.AutoReply, listDest(dialect, &m.Headers)); err != nil {
			return nil, err
		}
		if err := restoreTo(&m, single); err != nil {
			return nil, err
		}
		messages = append(messages, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return messages, nil
}

// WriteMailbox streams visible recipients, subjects and text alternatives in job order.
func WriteMailbox(ctx context.Context, db record.DB, out io.Writer) (failure error) {
	dialect := db.Dialect()
	query := `SELECT recipient,to_addresses,cc_addresses,subject,
 CASE WHEN body='' AND html<>'' THEN '[HTML only]' ELSE body END
 FROM grail_jobs.deliveries ORDER BY job_id`
	if dialect == arel.SQLite {
		query = `SELECT recipient,to_addresses,cc_addresses,subject,
 CASE WHEN body='' AND html<>'' THEN '[HTML only]' ELSE body END
 FROM grail_jobs_deliveries ORDER BY job_id`
	}
	rows, err := db.Query(ctx, query)
	if err != nil {
		return err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	for rows.Next() {
		var recipient, subject, body string
		var to, cc []mail.Address
		if err := rows.Scan(&recipient, listDest(dialect, &to), listDest(dialect, &cc), &subject, &body); err != nil {
			return err
		}
		if err := writePreview(out, recipient, to, cc, subject, body); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Preserve PostgreSQL native lists and SQLite text without changing either
// storage format. Empty optional fields must remain SQL NULL across upgrades.
func listValue[T any](d arel.Dialect, list []T) any {
	if len(list) == 0 {
		return nil
	}
	if d == arel.SQLite {
		return jsonList[T](list)
	}
	return list
}

func listDest[T any](d arel.Dialect, list *[]T) any {
	if d == arel.SQLite {
		return (*jsonList[T])(list)
	}
	return list
}

// Match pgx's list conversion while storing JSON as SQLite TEXT.
type jsonList[T any] []T

func (list jsonList[T]) Value() (driver.Value, error) {
	if len(list) == 0 {
		return nil, nil //nolint:nilnil // driver.Value(nil) encodes SQL NULL.
	}
	data, err := json.Marshal(list, wirejson.Stored())
	return string(data), err
}

func (list *jsonList[T]) Scan(src any) error {
	if src == nil {
		*list = nil
		return nil
	}
	text, ok := src.(string)
	if !ok {
		return errors.New("mailer: expected JSON text")
	}
	return json.Unmarshal([]byte(text), list)
}
