package chat

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/record"
)

// EnsureMessageCounts repairs a missing or disabled message counter trigger.
// Set recount to audit counts even when the trigger is already installed.
// Each attempt owns its transaction so a lock conflict releases both tables.
func EnsureMessageCounts(ctx context.Context, db *pgxpool.Pool, recount bool) (int64, error) {
	delay := 10 * time.Millisecond
	for {
		var fixed *int64
		err := pgx.BeginTxFunc(ctx, db, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, "SELECT public.ensure_room_message_counts($1)", recount).Scan(&fixed)
		})
		if err == nil {
			if fixed == nil {
				return 0, nil
			}
			return *fixed, nil
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
			return 0, err
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(delay):
			delay = min(2*delay, 250*time.Millisecond)
		}
	}
}

// RecountRoom repairs a single room with the trigger in service. Every
// message change also updates its room. Lock that row first, then take a
// fresh statement snapshot to include any writer we had to wait for.
func RecountRoom(ctx context.Context, db *pgxpool.Pool, id int64) (int64, error) {
	var count int64
	err := pgx.BeginTxFunc(ctx, db, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if _, err := record.Pick(ctx, tx, Rooms.ID.SelectFrom(Rooms.Where(Rooms.ID.Eq(id)).ForNoKeyUpdate())); err != nil {
			return err
		}
		var installed bool
		if err := tx.QueryRow(ctx, "SELECT public.room_counter_installed()").Scan(&installed); err != nil {
			return err
		}
		if !installed {
			return errors.New("message counter trigger needs repair, run rooms:recount without an ID")
		}
		room, err := Rooms.UpdateCounters(ctx, tx, id, record.Recount(Rooms.MessagesCount, Rooms.Messages))
		count = room.MessagesCount
		return err
	})
	return count, err
}
