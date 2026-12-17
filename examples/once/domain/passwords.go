package domain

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
	return resetRequest{user.ID, tokenDigest(user.Email() + "\x00" + user.PasswordDigest)}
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

func (p Passwords) Reset(ctx context.Context, db *sql.DB, token, password string) (string, error) {
	if strings.TrimSpace(password) == "" || len(password) > 72 {
		return "", ErrPassword
	}
	user, err := p.owner(ctx, db, token)
	if err != nil {
		return "", err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return p.replace(ctx, db, user, token, string(hash))
}

func (p Passwords) replace(ctx context.Context, db *sql.DB, user User, token, digest string) (string, error) {
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (string, error) {
		// Another reset or address change can win while bcrypt runs.
		n, err := activePeople().Where(Users.ID.Eq(user.ID), Users.EmailAddress.Eq(user.Email()), Users.PasswordDigest.Eq(user.PasswordDigest)).UpdateAll(ctx, tx, Users.PasswordDigest.Set(digest))
		if err != nil {
			return "", err
		}
		if n != 1 {
			return "", signed.ErrInvalid
		}
		// Either write can wait for a lock. A late result rolls both back.
		user.PasswordDigest = digest
		session, err := replaceSessions(ctx, db, tx, user)
		if err != nil {
			return "", err
		}
		if _, err = p.links.Decrypt(token); err != nil {
			return "", err
		}
		return session, nil
	})
}
