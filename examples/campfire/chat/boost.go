package chat

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"grail/record"
)

var ErrBoost = errors.New("Enter a boost of up to 16 characters.")

func MessageBoosts() record.Association[Message, Boost] {
	return Messages.Boosts.Order(Boosts.CreatedAt.Asc(), Boosts.ID.Asc()).Preload(Boosts.Booster)
}

func (u User) BoostMessage(ctx context.Context, db record.DB, roomID, messageID int64, content string) error {
	if !utf8.ValidString(content) || strings.ContainsRune(content, 0) || strings.TrimSpace(content) == "" || utf8.RuneCountInString(content) > 16 {
		return ErrBoost
	}
	return u.changeBoost(ctx, db, roomID, messageID, func(tx pgx.Tx) error {
		_, err := Boosts.Create(ctx, tx, Boosts.MessageID.Set(messageID), Boosts.BoosterID.Set(u.ID), Boosts.Content.Set(content))
		return err
	})
}

func (u User) DeleteBoost(ctx context.Context, db record.DB, roomID, messageID, boostID int64) error {
	return u.changeBoost(ctx, db, roomID, messageID, func(tx pgx.Tx) error {
		n, err := Boosts.Where(Boosts.MessageID.Eq(messageID), Boosts.BoosterID.Eq(u.ID), Boosts.ID.Eq(boostID)).DeleteAll(ctx, tx)
		if err == nil && n == 0 {
			return pgx.ErrNoRows
		}
		return err
	})
}

// Serialize with membership edits. The parent touch publishes one replacement
// through the existing room trigger, in the same transaction as the boost.
func (u User) changeBoost(ctx context.Context, db record.DB, roomID, messageID int64, write func(pgx.Tx) error) error {
	return record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := u.lockConversation(ctx, tx, roomID); err != nil {
			return err
		}
		if _, err := record.Pick(ctx, tx, Messages.ID.SelectFrom(Messages.Where(Messages.ID.Eq(messageID), Messages.RoomID.Eq(roomID)).ForUpdate())); err != nil {
			return err
		}
		if err := write(tx); err != nil {
			return err
		}
		return Messages.TouchLater(ctx, tx, messageID)
	})
}
