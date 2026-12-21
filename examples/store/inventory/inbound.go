package inventory

import (
	"context"
	"database/sql"
	"net/mail"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailbox"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/report"
)

func (m RestockMailer) ProcessReply(ctx context.Context, db pg.DB) (bool, error) {
	router := mailbox.Router{Attempts: 2, Wait: job.Fixed(time.Hour, 0)}
	return router.ProcessOne(ctx, db, m.routeStop)
}

// Stockroom accepts one unsubscribe address per reply. The subscription
// token authorizes the change, independent of the sender's From header.
func (m RestockMailer) routeStop(ctx context.Context, tx pgx.Tx, msg *mail.Message) error {
	to, err := msg.Header.AddressList("To")
	if err != nil || len(msg.Header["To"]) != 1 || len(to) != 1 {
		return mailbox.ErrBounce
	}
	local, domain, _ := strings.Cut(to[0].Address, "@")
	token, ok := strings.CutPrefix(local, "stop+")
	sender, err := m.sender()
	if err != nil {
		return err
	}
	if !ok || !strings.EqualFold(domain, sender.Domain()) || token == "" {
		return mailbox.ErrBounce
	}
	_, err = Unsubscribe(ctx, pg.Wrap(tx), token)
	if report.IsOnly(err, sql.ErrNoRows) {
		return mailbox.ErrBounce
	}
	return err
}
