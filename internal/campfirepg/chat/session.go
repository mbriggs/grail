package chat

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/record"
	"golang.org/x/crypto/bcrypt"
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
	digest := tokenDigest(token)
	s, err := activeSession(ctx, db, digest)
	if err != nil || time.Since(s.LastActiveAt) <= time.Hour {
		return s, err
	}
	// Competing requests may all see the old activity. Only the first
	// refresh can still match it after waiting for the row lock.
	now := time.Now()
	_, err = Sessions.Where(Sessions.ID.Eq(s.ID), Sessions.LastActiveAt.Eq(s.LastActiveAt)).UpdateAll(ctx, db,
		Sessions.LastActiveAt.Set(now), Sessions.UpdatedAt.Set(now),
		Sessions.IPAddress.Set(d.IP), Sessions.UserAgent.Set(d.UserAgent))
	if err != nil {
		return Session{}, err
	}
	// A lost race can mean either another refresh or session revocation.
	return activeSession(ctx, db, digest)
}

// Read the session and its user at one statement snapshot. Both subqueries
// pin the generated fields in struct order, even during additive migrations.
var sessionSQL = sync.OnceValues(func() (string, error) {
	sessions, sa, err := Sessions.SQL()
	if err != nil {
		return "", err
	}
	users, ua, err := Users.SQL()
	if err != nil {
		return "", err
	}
	if len(sa)+len(ua) != 0 {
		return "", errors.New("expected unfiltered session and user tables")
	}
	return "SELECT s.*,u.* FROM (" + sessions + ") s JOIN (" + users + ") u ON u.id=s.user_id WHERE s.token_digest=$1 AND u.status='active'", nil
})

func activeSession(ctx context.Context, db record.DB, digest string) (Session, error) {
	query, err := sessionSQL()
	if err != nil {
		return Session{}, err
	}
	rows, err := db.Query(ctx, query, digest)
	if err != nil {
		return Session{}, err
	}
	type pair struct {
		Session
		User
	}
	result, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[pair])
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrUnauthorized
	}
	if err != nil {
		return Session{}, err
	}
	// Capture only the complete, generated rows before linking the graph.
	snapshotSession(&result.Session)
	snapshotUser(&result.User)
	result.Session.User = &result.User
	return result.Session, nil
}
