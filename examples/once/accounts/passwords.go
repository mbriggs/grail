package accounts

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
	"golang.org/x/crypto/bcrypt"
)

type resetRequest struct {
	UserID   int64
	Revision string
}

func resetFor(user User) resetRequest {
	return resetRequest{user.ID, TokenDigest(user.Email() + "\x00" + user.PasswordDigest)}
}

const resets sqlitejob.Queue[resetRequest] = "passwords.reset"

type Passwords struct {
	links    *signed.Encryptor[resetRequest]
	lifetime time.Duration
}

func NewPasswords(secret string) (Passwords, error) {
	return newPasswords(secret, 15*time.Minute)
}

func newPasswords(secret string, lifetime time.Duration) (Passwords, error) {
	key, err := hex.DecodeString(secret)
	if err != nil {
		return Passwords{}, signed.ErrEncryptionKey
	}
	// A lifetime change invalidates links issued under the previous policy.
	links, err := signed.NewEncryptor[resetRequest]("password-reset/"+lifetime.String(), key)
	return Passwords{links: links, lifetime: lifetime}, err
}

func RequestReset(ctx context.Context, db *sql.DB, email string) error {
	address, err := NormalizeEmail(email)
	if err != nil || address == "" {
		return nil
	}
	user, err := activePeople().Where(Users.EmailAddress.Eq(address)).First(ctx, db)
	if report.Single(err) && errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return resets.Enqueue(ctx, db, resetFor(user))
}

func (req resetRequest) owner(ctx context.Context, db *sql.DB) (User, error) {
	user, err := activePeople().Where(Users.ID.Eq(req.UserID)).First(ctx, db)
	if report.Single(err) && errors.Is(err, sql.ErrNoRows) || err == nil && (user.Email() == "" || req != resetFor(user)) {
		return User{}, signed.ErrInvalid
	}
	return user, err
}

func (p Passwords) owner(ctx context.Context, db *sql.DB, token string) (User, error) {
	req, err := p.links.Decrypt(token)
	if err != nil {
		return User{}, err
	}
	return req.owner(ctx, db)
}

// ResetEmail supplies the username for password managers. Reset always
// resolves the token again, independently of submitted form fields.
func (p Passwords) ResetEmail(ctx context.Context, db *sql.DB, token string) (string, error) {
	user, err := p.owner(ctx, db, token)
	return user.Email(), err
}

var ErrPassword = errors.New("enter a nonblank password of at most 72 bytes")

func passwordDigest(password string) ([]byte, error) {
	if strings.TrimSpace(password) == "" || len(password) > 72 {
		return nil, ErrPassword
	}
	return bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
}

func (p Passwords) Reset(ctx context.Context, db *sql.DB, token, password string) (string, error) {
	user, err := p.owner(ctx, db, token)
	if err != nil {
		return "", err
	}
	hash, err := passwordDigest(password)
	if err != nil {
		return "", err
	}
	return p.replace(ctx, db, user, token, string(hash))
}

// AdminResetPassword is for operators with direct database access only.
// It never creates a login session or requires a working mail service.
func AdminResetPassword(ctx context.Context, db *sql.DB, email, password string) error {
	address, err := NormalizeEmail(email)
	if err != nil || address == "" {
		return ErrUnauthorized
	}
	user, err := activePeople().Where(Users.EmailAddress.Eq(address)).First(ctx, db)
	if report.Single(err) && errors.Is(err, sql.ErrNoRows) {
		return errors.New("active user not found")
	}
	if err != nil {
		return err
	}
	hash, err := passwordDigest(password)
	if err != nil {
		return err
	}
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		return changePassword(ctx, db, tx, user, string(hash))
	})
}

func changePassword(ctx context.Context, db *sql.DB, tx *sqlite.Tx, user User, digest string) error {
	// Another reset or address change can win while bcrypt runs.
	n, err := activePeople().Where(Users.ID.Eq(user.ID), Users.EmailAddress.Eq(user.Email()), Users.PasswordDigest.Eq(user.PasswordDigest)).UpdateAll(ctx, tx, Users.PasswordDigest.Set(digest))
	if err != nil {
		return err
	}
	if n != 1 {
		return signed.ErrInvalid
	}
	return revokeSessions(ctx, db, tx, user.ID)
}

func (p Passwords) replace(ctx context.Context, db *sql.DB, user User, token, digest string) (string, error) {
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (string, error) {
		if err := changePassword(ctx, db, tx, user, digest); err != nil {
			return "", err
		}
		// Either write can wait for a lock. A late result rolls both back.
		user.PasswordDigest = digest
		session, err := issueSession(ctx, tx, user, "")
		if err != nil {
			return "", err
		}
		if _, err = p.links.Decrypt(token); err != nil {
			return "", err
		}
		return session, nil
	})
}
