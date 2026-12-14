package chat

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
	"grail/record"
)

type Device struct{ UserAgent, IP string }

var ErrUnauthorized = errors.New("unauthorized")

func normalize(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

func tokenDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newSession(ctx context.Context, tx pgx.Tx, user User, d Device) (string, error) {
	token := rand.Text()
	_, err := Sessions.Create(ctx, tx,
		Sessions.UserID.Set(user.ID), Sessions.TokenDigest.Set(tokenDigest(token)),
		Sessions.UserAgent.Set(d.UserAgent), Sessions.IPAddress.Set(d.IP),
	)
	if err != nil {
		return "", err
	}
	return token, nil
}

func SignIn(ctx context.Context, db record.DB, email, password string, d Device) (string, error) {
	// Reject inputs outside bcrypt's byte limit before account discovery.
	if len(password) > 72 || !validText(email) {
		return "", ErrUnauthorized
	}
	user, err := Users.Where(Users.EmailAddress.Eq(normalize(email)), Users.Status.Eq("active")).First(ctx, db)
	if errors.Is(err, pgx.ErrNoRows) {
		// Keep the expensive step for unknown addresses too.
		bcrypt.GenerateFromPassword([]byte("missing"), passwordCost())
		return "", ErrUnauthorized
	}
	if err != nil {
		return "", err
	}
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordDigest), []byte(password)) != nil {
		return "", ErrUnauthorized
	}
	return startSession(ctx, db, user, d)
}

// Recheck the credentials under a lock after bcrypt, so a concurrent password
// change or ban cannot slip between the eligibility check and insertion.
func startSession(ctx context.Context, db record.DB, checked User, d Device) (string, error) {
	return record.Transaction(ctx, db, func(tx pgx.Tx) (string, error) {
		current, err := Users.Where(Users.ID.Eq(checked.ID)).ForShare().First(ctx, tx)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrUnauthorized
		}
		if err != nil {
			return "", err
		}
		if current.Status != "active" || current.PasswordDigest != checked.PasswordDigest || current.EmailAddress != checked.EmailAddress {
			return "", ErrUnauthorized
		}
		return newSession(ctx, tx, current, d)
	})
}

func Resume(ctx context.Context, db record.DB, token string, d Device) (Session, error) {
	if token == "" {
		return Session{}, ErrUnauthorized
	}
	s, err := Sessions.Where(Sessions.TokenDigest.Eq(tokenDigest(token))).Preload(Sessions.User).First(ctx, db)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrUnauthorized
	}
	if err != nil {
		return Session{}, err
	}
	if s.User == nil || s.User.Status != "active" {
		return Session{}, ErrUnauthorized
	}
	if time.Since(s.LastActiveAt) > time.Hour {
		updated, err := Sessions.Update(ctx, db, s.ID, Sessions.LastActiveAt.Set(time.Now()), Sessions.IPAddress.Set(d.IP), Sessions.UserAgent.Set(d.UserAgent))
		if errors.Is(err, pgx.ErrNoRows) {
			return Session{}, ErrUnauthorized
		}
		if err != nil {
			return Session{}, err
		}
		updated.User = s.User
		s = updated
	}
	return s, nil
}
