// Package chat owns the records and operations that must agree about room access.
package chat

import (
	"context"
	"crypto/rand"
	"errors"
	"math/big"
	"strings"

	"github.com/jackc/pgx/v5"
	"grail/record"
)

var ErrConfigured = errors.New("Campfire is already set up")

func Configured(ctx context.Context, db record.DB) (bool, error) {
	n, err := Accounts.Count(ctx, db)
	return n != 0, err
}

func joinCode() (string, error) {
	const alphabet = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	var b strings.Builder
	for i := range 12 {
		if i == 4 || i == 8 {
			b.WriteByte('-')
		}
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			return "", err
		}
		b.WriteByte(alphabet[n.Int64()])
	}
	return b.String(), nil
}

// FirstRun returns the session token only after the account, owner, room and
// membership commit. The accounts primary key decides concurrent attempts.
func FirstRun(ctx context.Context, db record.Database, r Registration, device Device) (string, error) {
	prepared, err := r.prepare()
	if err != nil {
		return "", err
	}
	code, err := joinCode()
	if err != nil {
		return "", err
	}
	return record.Transaction(ctx, db, func(tx pgx.Tx) (string, error) {
		_, err := CreateAccount(ctx, tx, Accounts.Name.Set("Campfire"), Accounts.JoinCode.Set(code))
		if err != nil {
			if record.Constraint(err, record.UniqueViolation, "accounts_pkey") {
				return "", ErrConfigured
			}
			return "", err
		}
		user, err := prepared.create(ctx, tx, "administrator")
		if err != nil {
			return "", err
		}
		room, err := CreateRoom(ctx, tx, Rooms.Name.Set("All Talk"), Rooms.Kind.Set("open"), Rooms.CreatorID.Set(user.ID))
		if err != nil {
			return "", err
		}
		if _, err = CreateMembership(ctx, tx, Memberships.RoomID.Set(room.ID), Memberships.UserID.Set(user.ID)); err != nil {
			return "", err
		}
		return newSession(ctx, tx, user, device)
	})
}
