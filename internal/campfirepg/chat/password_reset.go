package chat

import (
	"context"
	"crypto/rand"
	"errors"
	"net/mail"
	"strings"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record"
)

var ErrReset = errors.New("invalid or expired password reset")

type resetRequest struct {
	UserID int64
	Email  string
}

const resetMail job.Queue[resetRequest] = "campfire.password_reset"

func resetRecipients() record.Relation[User] {
	return Users.Where(Users.Status.Eq("active"), Users.Role.Ne("bot"))
}

// RequestPasswordReset deliberately returns the same result for an unknown
// recipient. The worker checks the address and eligibility again at delivery.
func RequestPasswordReset(ctx context.Context, db record.DB, email string) error {
	if !validText(email) {
		return nil
	}
	email = normalize(email)
	id, err := record.Pick(ctx, db, Users.ID.SelectFrom(resetRecipients().Where(Users.EmailAddress.Eq(email))))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return (job.Producer[resetRequest]{Queue: resetMail}).Enqueue(ctx, db, resetRequest{id, email})
}

func PasswordResetHandler(origin string) job.Handler {
	return job.Runner[resetRequest]{Queue: resetMail}.HandleTx(func(ctx context.Context, tx pgx.Tx, id int64, req resetRequest) error {
		_, err := resetRecipients().Where(Users.ID.Eq(req.UserID), Users.EmailAddress.Eq(req.Email)).ForShare().First(ctx, tx)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		token := rand.Text()
		_, err = PasswordResets.Create(ctx, tx, PasswordResets.TokenDigest.Set(tokenDigest(token)), PasswordResets.UserID.Set(req.UserID))
		if err != nil {
			return err
		}
		return deliveries.Capture(ctx, tx, id, mailer.Message{
			To: []mail.Address{{Address: req.Email}}, Subject: "Reset your password",
			Body: origin + "/session/password_resets/" + token + "\n\nThis link will work for 15 minutes.",
		})
	})
}

// The preview grants no write authority. Check it before doing expensive
// password work and consume the link only after locking its owner.
func PasswordResetOwner(ctx context.Context, db record.DB, token string) (int64, error) {
	var id int64
	err := db.QueryRow(ctx, `SELECT user_id FROM password_resets
 WHERE token_digest=$1 AND expires_at>clock_timestamp()`, tokenDigest(token)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrReset
	}
	return id, err
}

func ResetPassword(ctx context.Context, db record.DB, token, password string, d Device) (SessionRotation, error) {
	if strings.TrimSpace(password) == "" || len(password) > 72 {
		return SessionRotation{}, errors.New("invalid password length")
	}
	id, err := PasswordResetOwner(ctx, db, token)
	if err != nil {
		return SessionRotation{}, err
	}
	digest, err := bcrypt.GenerateFromPassword([]byte(password), passwordCost())
	if err != nil {
		return SessionRotation{}, err
	}
	return record.Transaction(ctx, db, func(tx pgx.Tx) (SessionRotation, error) {
		user, err := resetRecipients().Where(Users.ID.Eq(id)).ForUpdate().First(ctx, tx)
		if errors.Is(err, pgx.ErrNoRows) {
			return SessionRotation{}, ErrReset
		}
		if err != nil {
			return SessionRotation{}, err
		}
		// A competing reset or profile edit can invalidate the link. Check
		// expiry in RETURNING because WHERE can run before a row lock wait.
		// Rejecting a late deletion rolls it back with the transaction.
		var live bool
		err = tx.QueryRow(ctx, `DELETE FROM password_resets
 WHERE user_id=$1 AND token_digest=$2 RETURNING expires_at>clock_timestamp()`, id, tokenDigest(token)).Scan(&live)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !live {
			return SessionRotation{}, ErrReset
		}
		if err != nil {
			return SessionRotation{}, err
		}
		user.PasswordDigest = string(digest)
		saved, err := Users.Save(ctx, tx, user)
		if err != nil {
			return SessionRotation{}, err
		}
		return rotateSessions(ctx, tx, saved, d)
	})
}
