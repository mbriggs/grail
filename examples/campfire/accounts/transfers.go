package accounts

import (
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"database/sql"
	"time"

	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/signed"
)

const transferLifetime = 4 * time.Hour

type transfer struct {
	Revision string
	UserID   int64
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
	credentials, err := transferCredentials(ctx, sqlite.Wrap(db), actor, target)
	if err != nil {
		return "", err
	}
	links, err := transferLinks(credentials.Secret)
	if err != nil {
		return "", err
	}
	return links.EncryptURL(transfer{UserID: target, Revision: TokenDigest(credentials.PasswordDigest)}, time.Now().Add(transferLifetime))
}

func AcceptTransfer(ctx context.Context, db *sql.DB, token, previous string) (string, error) {
	records := sqlite.Wrap(db)
	key, err := SigningSecret(ctx, records)
	if report.IsOnly(err, sql.ErrNoRows) {
		return "", ErrUnauthorized
	}
	if err != nil {
		return "", err
	}
	links, err := transferLinks(key)
	if err != nil {
		return "", err
	}
	link, err := links.Decrypt(token)
	if err != nil {
		return "", ErrUnauthorized
	}
	user, err := activePeople().Where(Users.ID.Eq(link.UserID)).First(ctx, records)
	if report.IsOnly(err, sql.ErrNoRows) {
		return "", ErrUnauthorized
	}
	if err != nil {
		return "", err
	}
	if TokenDigest(user.PasswordDigest) != link.Revision {
		return "", ErrUnauthorized
	}
	return redeem(ctx, db, links, *user, token, previous)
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
