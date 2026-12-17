package domain

import (
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"database/sql"
	"errors"
	"time"

	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
)

const transferLifetime = 4 * time.Hour

type transfer struct {
	UserID   int64
	Revision string
}

func transferLinks(secret []byte) (*signed.Encryptor[transfer], error) {
	// Separate the session encryption key from the account's attachment MACs.
	key, err := hkdf.Key(sha256.New, secret, nil, "campfire/session-transfer", 32)
	if err != nil {
		return nil, err
	}
	return signed.NewEncryptor[transfer]("transfer/"+transferLifetime.String(), key)
}

// TransferToken lets a person sign in on another device, or an active
// administrator help them recover access. Check both users in one snapshot.
func TransferToken(ctx context.Context, db *sql.DB, actor, target int64) (string, error) {
	var secret []byte
	var digest string
	err := db.QueryRowContext(ctx, `SELECT k.secret,u.password_digest FROM users u
 JOIN users viewer ON viewer.id=? AND viewer.status='active'
 JOIN mention_keys k ON k.account_id=1
 WHERE u.id=? AND u.status='active' AND u.role<>'bot'
 AND (viewer.id=u.id OR viewer.role='administrator')`, actor, target).Scan(&secret, &digest)
	if err != nil {
		return "", err
	}
	links, err := transferLinks(secret)
	if err != nil {
		return "", err
	}
	return links.EncryptURL(transfer{target, tokenDigest(digest)}, time.Now().Add(transferLifetime))
}

func AcceptTransfer(ctx context.Context, db *sql.DB, token, previous string) (string, error) {
	key, err := MentionKeys.Find(ctx, db, 1)
	if report.Single(err) && errors.Is(err, sql.ErrNoRows) {
		return "", ErrUnauthorized
	}
	if err != nil {
		return "", err
	}
	links, err := transferLinks(key.Secret)
	if err != nil {
		return "", err
	}
	link, err := links.Decrypt(token)
	if err != nil {
		return "", ErrUnauthorized
	}
	user, err := activePeople().Where(Users.ID.Eq(link.UserID)).First(ctx, db)
	if report.Single(err) && errors.Is(err, sql.ErrNoRows) {
		return "", ErrUnauthorized
	}
	if err != nil {
		return "", err
	}
	if tokenDigest(user.PasswordDigest) != link.Revision {
		return "", ErrUnauthorized
	}
	return redeem(ctx, db, links, user, token, previous)
}

func redeem(ctx context.Context, db *sql.DB, links *signed.Encryptor[transfer], user User, token, previous string) (string, error) {
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (string, error) {
		session, err := issueSession(ctx, tx, user, previous)
		if err != nil {
			return "", err
		}
		// A wait for the writer can carry us past expiry. Roll back both
		// session changes if the link is no longer valid.
		if _, err := links.Decrypt(token); err != nil {
			return "", ErrUnauthorized
		}
		return session, nil
	})
}
