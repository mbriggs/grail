package deliveries

import (
	"context"
	"database/sql/driver"
	"encoding/json/v2"
	"errors"
	"io"
	"net/mail"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/wirejson"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/record/sqlite"
)

// CaptureSQLite records one local message in the SQLite job transaction.
// Use inside a HandleTx callback. A retry keeps the first committed message.
func CaptureSQLite(ctx context.Context, tx *sqlite.Tx, jobID int64, m mailer.Message) error {
	if err := m.CheckCapture(); err != nil {
		return err
	}
	single, to := captureTo(m.To)
	_, err := tx.ExecContext(ctx, `INSERT INTO grail_jobs_deliveries(
 job_id,recipient,subject,body,recipient_name,from_name,reply_to,reply_to_name,sender,message_id,html,attachments,
 to_addresses,cc_addresses,bcc_addresses,in_reply_to,reference_ids,auto_reply,headers)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(job_id) DO NOTHING`, jobID, single.Address, m.Subject, m.Body,
		single.Name, m.From.Name, m.ReplyTo.Address, m.ReplyTo.Name, m.From.Address, m.ID, string(m.HTML), jsonList[mailer.Attachment](m.Attachments),
		jsonList[mail.Address](to), jsonList[mail.Address](m.Cc), jsonList[mail.Address](m.Bcc), m.InReplyTo, jsonList[string](m.References), m.AutoReply, jsonList[mailer.Header](m.Headers))
	return err
}

// AllSQLite reads local deliveries in job order, including private Bcc addresses and attachment bytes.
func AllSQLite(ctx context.Context, db sqlite.DB) (messages []mailer.Message, failure error) {
	rows, err := db.QueryContext(ctx, `SELECT recipient,subject,body,recipient_name,from_name,reply_to,reply_to_name,
 sender,message_id,html,attachments,to_addresses,cc_addresses,bcc_addresses,in_reply_to,reference_ids,auto_reply,headers
 FROM grail_jobs_deliveries ORDER BY job_id`)
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	messages = []mailer.Message{}
	for rows.Next() {
		var single mail.Address
		var m mailer.Message
		if err := rows.Scan(&single.Address, &m.Subject, &m.Body, &single.Name, &m.From.Name, &m.ReplyTo.Address, &m.ReplyTo.Name,
			&m.From.Address, &m.ID, &m.HTML, (*jsonList[mailer.Attachment])(&m.Attachments), (*jsonList[mail.Address])(&m.To), (*jsonList[mail.Address])(&m.Cc),
			(*jsonList[mail.Address])(&m.Bcc), &m.InReplyTo, (*jsonList[string])(&m.References), &m.AutoReply, (*jsonList[mailer.Header])(&m.Headers)); err != nil {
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

// WriteMailboxSQLite streams visible recipients, subjects and text alternatives in job order.
func WriteMailboxSQLite(ctx context.Context, db sqlite.DB, out io.Writer) (failure error) {
	rows, err := db.QueryContext(ctx, `SELECT recipient,to_addresses,cc_addresses,subject,
 CASE WHEN body='' AND html<>'' THEN '[HTML only]' ELSE body END
 FROM grail_jobs_deliveries ORDER BY job_id`)
	if err != nil {
		return err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	for rows.Next() {
		var recipient, subject, body string
		var to, cc jsonList[mail.Address]
		if err := rows.Scan(&recipient, &to, &cc, &subject, &body); err != nil {
			return err
		}
		if err := writePreview(out, recipient, to, cc, subject, body); err != nil {
			return err
		}
	}
	return rows.Err()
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
