package domain

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"golang.org/x/crypto/bcrypt"
)

var ErrUnauthorized = errors.New("invalid credentials")

func tokenDigest(token string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(token)))
}

// NormalizeEmail supplies the same identity for writes, sign-in and resets.
// Validate the original bytes before lowercasing can replace malformed UTF-8.
func NormalizeEmail(raw string) (string, error) {
	if !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
		return "", errors.New("invalid email address")
	}
	return strings.ToLower(strings.TrimSpace(raw)), nil
}

func SignIn(ctx context.Context, db *sql.DB, email, password, previous string) (string, error) {
	if password == "" || len(password) > 72 {
		return "", ErrUnauthorized
	}
	address, err := NormalizeEmail(email)
	if err != nil {
		return "", ErrUnauthorized
	}
	user, err := Users.Where(Users.EmailAddress.Eq(address)).First(ctx, db)
	if errors.Is(err, sql.ErrNoRows) {
		// Do the expensive step even for an unknown email address.
		if _, err := bcrypt.GenerateFromPassword([]byte("missing"), bcrypt.DefaultCost); err != nil {
			return "", err
		}
		return "", ErrUnauthorized
	}
	if err != nil {
		return "", err
	}
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordDigest), []byte(password)) != nil {
		return "", ErrUnauthorized
	}
	return startSession(ctx, db, user, previous)
}

// Check the same credentials again under the writer lock after bcrypt.
func startSession(ctx context.Context, db *sql.DB, user User, previous string) (string, error) {
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (string, error) {
		return issueSession(ctx, tx, user, previous)
	})
}

func issueSession(ctx context.Context, tx *sqlite.Tx, user User, previous string) (string, error) {
	token := rand.Text()
	var id int64
	err := tx.QueryRowContext(ctx, `INSERT INTO sessions(user_id,token_digest,expires_at)
 SELECT id,$1,$2 FROM users WHERE id=$3 AND email_address=$4 AND password_digest=$5
 RETURNING user_id`, tokenDigest(token), time.Now().Add(24*time.Hour).Unix(), user.ID, user.EmailAddress, user.PasswordDigest).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrUnauthorized
	}
	if err != nil {
		return "", err
	}
	if previous != "" {
		if _, err := Sessions.Where(Sessions.TokenDigest.Eq(tokenDigest(previous))).DeleteAll(ctx, tx); err != nil {
			return "", err
		}
	}
	return token, nil
}

func Resume(ctx context.Context, db *sql.DB, token string) (int64, error) {
	if token == "" {
		return 0, ErrUnauthorized
	}
	session, err := Sessions.Where(Sessions.TokenDigest.Eq(tokenDigest(token))).First(ctx, db)
	if report.Single(err) && errors.Is(err, sql.ErrNoRows) {
		return 0, ErrUnauthorized
	}
	if err != nil {
		return 0, err
	}
	if session.ExpiresAt <= time.Now().Unix() {
		return 0, ErrUnauthorized
	}
	return session.UserID, nil
}

func SignOut(ctx context.Context, db *sql.DB, token string) error {
	_, err := Sessions.Where(Sessions.TokenDigest.Eq(tokenDigest(token))).DeleteAll(ctx, db)
	return err
}
