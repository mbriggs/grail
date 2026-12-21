package accounts

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"

	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
	"golang.org/x/crypto/bcrypt"
)

type resetRequest struct {
	Revision string
	UserID   int64
}

func resetFor(user User) resetRequest {
	return resetRequest{UserID: user.ID, Revision: TokenDigest(user.Email() + "\x00" + user.PasswordDigest)}
}

type resetDelivery struct {
	MessageID string
	resetRequest
}

const resets sqlitejob.Queue[resetDelivery] = "passwords.reset"

func resetAddress(raw string) (string, bool) {
	address, err := NormalizeEmail(raw)
	return address, err == nil && address != ""
}

// RequestReset gives the same response for unknown and invalid addresses.
func RequestReset(ctx context.Context, db record.DB, email string) error {
	address, ok := resetAddress(email)
	if !ok {
		return nil
	}
	user, err := activePeople().Where(Users.EmailAddress.Eq(address)).First(ctx, db)
	if report.IsOnly(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return resets.Submit(ctx, db, resetDelivery{resetRequest: resetFor(*user), MessageID: rand.Text()})
}

func (req resetRequest) owner(ctx context.Context, db record.DB) (User, error) {
	user, err := activePeople().Where(Users.ID.Eq(req.UserID)).First(ctx, db)
	if report.IsOnly(err, sql.ErrNoRows) || err == nil && (user.Email() == "" || req != resetFor(*user)) {
		return User{}, signed.ErrInvalid
	}
	if err != nil {
		return User{}, err
	}
	return *user, nil
}

func (m MailLinks) owner(ctx context.Context, db record.DB, token string) (User, error) {
	req, err := m.resets.Decrypt(token)
	if err != nil {
		return User{}, err
	}
	return req.owner(ctx, db)
}

// ResetEmail supplies the username for password managers. Reset always
// resolves the token again, independently of submitted form fields.
func (m MailLinks) ResetEmail(ctx context.Context, db record.DB, token string) (string, error) {
	user, err := m.owner(ctx, db, token)
	return user.Email(), err
}

var ErrPassword = errors.New("enter a nonblank password of at most 72 bytes")

func passwordDigest(password string) ([]byte, error) {
	if strings.TrimSpace(password) == "" || len(password) > 72 {
		return nil, ErrPassword
	}
	return bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
}

func (m MailLinks) Reset(ctx context.Context, store events.Store, token, password string) (string, error) {
	user, err := m.owner(ctx, store.DB, token)
	if err != nil {
		return "", err
	}
	hash, err := passwordDigest(password)
	if err != nil {
		return "", err
	}
	return m.replace(ctx, store, user, token, string(hash))
}

// AdminResetPassword is for operators with direct database access only.
// It never creates a login session or requires a working mail service.
func AdminResetPassword(ctx context.Context, db record.DB, email, password string) error {
	address, ok := resetAddress(email)
	if !ok {
		return ErrUnauthorized
	}
	user, err := activePeople().Where(Users.EmailAddress.Eq(address)).First(ctx, db)
	if report.IsOnly(err, sql.ErrNoRows) {
		return errors.New("active user not found")
	}
	if err != nil {
		return err
	}
	hash, err := passwordDigest(password)
	if err != nil {
		return err
	}
	return db.Transaction(ctx, func(tx record.Tx) error {
		return changePassword(ctx, events.Store{DB: db}, tx, *user, string(hash))
	})
}

func changePassword(ctx context.Context, store events.Store, tx record.Tx, user User, digest string) error {
	// Another reset or address change can win while bcrypt runs.
	n, err := activePeople().Where(Users.ID.Eq(user.ID), Users.EmailAddress.Eq(user.Email()), Users.PasswordDigest.Eq(user.PasswordDigest)).UpdateAll(ctx, tx, Users.PasswordDigest.Set(digest))
	if err != nil {
		return err
	}
	if n != 1 {
		return signed.ErrInvalid
	}
	return revokeSessions(ctx, store, tx, user.ID)
}

func (m MailLinks) replace(ctx context.Context, store events.Store, user User, token, digest string) (string, error) {
	return record.Transaction(ctx, store.DB, func(tx record.Tx) (string, error) {
		if err := changePassword(ctx, store, tx, user, digest); err != nil {
			return "", err
		}
		// Either write can wait for a lock. A late result rolls both back.
		user.PasswordDigest = digest
		session, err := issueSession(ctx, tx, user, "")
		if err != nil {
			return "", err
		}
		if _, err = m.resets.Decrypt(token); err != nil {
			return "", err
		}
		return session, nil
	})
}
