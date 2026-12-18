package chat

import (
	"context"
	"crypto/rand"
	"embed"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
)

type verificationRequest struct{ Code, Email string }

const verifications job.Queue[verificationRequest] = "campfire.verification"

func (i Invitations) Request(ctx context.Context, code, email string) error {
	email, ok := Recipient(email)
	if !ok {
		return errors.New("invalid email address")
	}
	producer := job.Producer[verificationRequest]{Queue: verifications, AroundEnqueue: i.prepareVerification}
	err := producer.Enqueue(ctx, i.DB, verificationRequest{code, email})
	if err == job.ErrAborted {
		return nil
	}
	return err
}

// Lock the policy through enqueue. Repeat requests share one delivery slot
// per normalized recipient and retain their individual messages.
func (i Invitations) prepareVerification(ctx context.Context, tx pgx.Tx, entry *job.Entry[verificationRequest], next job.Next) error {
	a, err := Accounts.Where(Accounts.JoinCode.Eq(entry.Value.Code)).ForShare().First(ctx, tx)
	if err != nil || !i.RequiresEmail(a) {
		return err
	}
	entry.Options.Concurrency.Key = entry.Value.Email
	return next(ctx)
}

// DeliverOne starts the 24-hour clock at delivery. The token and the local
// message commit with the job acknowledgement. A stale invitation sends nothing.
func (i Invitations) DeliverOne(ctx context.Context, origin string) (bool, error) {
	return verifications.WorkOneTx(ctx, i.DB, i.delivery(origin))
}

func (i Invitations) DeliveryHandler(origin string) job.Handler {
	return job.Runner[verificationRequest]{Queue: verifications}.HandleTx(i.delivery(origin))
}

//go:embed invitation_mailer
var invitationFiles embed.FS

type verificationPage struct {
	Existing    bool
	Link, Reset string
}

var verificationViews = sync.OnceValues(func() (*mailer.Views[struct{}, verificationPage], error) {
	return mailer.LoadViews[struct{}, verificationPage](invitationFiles, "invitation_mailer/verification.text.grail")
})

func (i Invitations) delivery(origin string) func(context.Context, pgx.Tx, int64, verificationRequest) error {
	return func(ctx context.Context, tx pgx.Tx, id int64, req verificationRequest) error {
		a, err := Accounts.Where(Accounts.JoinCode.Eq(req.Code)).ForShare().First(ctx, tx)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if !i.RequiresEmail(a) {
			return nil
		}
		user, err := Users.Where(Users.EmailAddress.Eq(req.Email), Users.Status.Eq("active")).First(ctx, tx)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		page := verificationPage{Existing: err == nil && user.Role != "bot"}
		views, err := verificationViews()
		if err != nil {
			return err
		}
		subject := "Finish joining " + a.Name
		if page.Existing {
			subject = "You already have an account on " + a.Name
			page.Link = origin + "/session/new?email_address=" + url.QueryEscape(req.Email)
			page.Reset = origin + "/session/password_resets/new"
		} else {
			token := rand.Text()
			if _, err := EmailVerifications.Create(ctx, tx, EmailVerifications.TokenDigest.Set(verificationKey(req.Code, token)), EmailVerifications.EmailAddress.Set(req.Email)); err != nil {
				return err
			}
			page.Link = fmt.Sprintf("%s/join/%s?verification_token=%s", origin, req.Code, token)
		}
		msg, err := views.Render(struct{}{}, page, mailer.Message{To: []mail.Address{{Address: req.Email}}, Subject: subject})
		if err != nil {
			return err
		}
		return deliveries.Capture(ctx, tx, id, msg)
	}
}

const verificationCleanup job.Queue[struct{}] = "campfire.cleanup_verifications"

func VerificationCleanupTask() (job.Task, error) {
	return job.Recurring("expire_verifications", "every hour at minute 12", verificationCleanup, struct{}{}, job.Options{
		Priority: 10, Concurrency: job.Concurrency{Key: "cleanup", DiscardOnConflict: true},
	})
}

func VerificationCleanupHandler() job.Handler {
	return job.Runner[struct{}]{
		Queue:  verificationCleanup,
		Resume: &job.ResumePolicy[struct{}]{Wait: job.Fixed(0, 0)},
	}.HandleTx(func(ctx context.Context, tx pgx.Tx, _ int64, _ struct{}) error {
		return job.Step{Name: "expire"}.Run(ctx, func() error { return expirePage(ctx, tx) })
	})
}

// The deleted rows are the cursor. Resume the same job so its concurrency
// limit cannot discard the next page while this attempt owns the slot.
func expirePage(ctx context.Context, tx pgx.Tx) error {
	const size = 500
	emails, err := tx.Exec(ctx, `DELETE FROM email_verifications WHERE token_digest IN (
 SELECT token_digest FROM email_verifications WHERE expires_at<=statement_timestamp()
 ORDER BY expires_at LIMIT $1 FOR UPDATE SKIP LOCKED)`, size)
	if err != nil {
		return err
	}
	resets, err := tx.Exec(ctx, `DELETE FROM password_resets WHERE token_digest IN (
 SELECT token_digest FROM password_resets WHERE expires_at<=statement_timestamp()
 ORDER BY expires_at LIMIT $1 FOR UPDATE SKIP LOCKED)`, size)
	if err != nil {
		return err
	}
	history, err := job.ClearRecurring(ctx, tx, time.Now().Add(-7*24*time.Hour), size)
	if err == nil && (emails.RowsAffected() == size || resets.RowsAffected() == size || history == size) {
		return job.Pause(ctx)
	}
	return err
}
