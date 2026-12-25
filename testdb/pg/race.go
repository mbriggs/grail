package pgtest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/record"
)

const (
	raceWait = 30 * time.Second
	// pg_locks is always current, unlike pg_stat_activity inside a transaction.
	blocked = "SELECT EXISTS (SELECT FROM pg_locks WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))"
)

var errNoRace = errors.New("the change ended without waiting for the transaction")

// Race checks a change against a transaction that got there first. It runs hold in a
// transaction, starts change, and commits once change waits for a lock that hold took.
// It returns change's error. The functions in during run while change waits, in the same
// transaction, so they can check something or make the change that change must notice.
// The test fails if change never waits.
func Race(t testing.TB, db record.DB, hold func(record.Tx) error, change func() error, during ...func(record.Tx) error) error {
	t.Helper()
	done := make(chan error, 1)
	err := db.Transaction(t.Context(), func(tx record.Tx) error {
		if err := hold(tx); err != nil {
			return err
		}
		go func() {
			defer close(done) // A check in change that ends the test also ends this goroutine.
			done <- change()
		}()
		if err := awaitBlock(t.Context(), tx, done); err != nil {
			return err
		}
		for _, check := range during {
			if err := check(tx); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("pgtest: race: %v", err)
	}
	select {
	case err = <-done:
		return err
	case <-time.After(raceWait):
		t.Fatal("pgtest: race: the change is still running after the commit")
		return nil
	}
}

func awaitBlock(ctx context.Context, tx record.Tx, done <-chan error) error {
	ctx, cancel := context.WithTimeout(ctx, raceWait)
	defer cancel()
	for {
		var waits bool
		if err := record.ScanRow(ctx, tx, blocked, nil, &waits); err != nil || waits {
			return err
		}
		select {
		case early := <-done:
			return errors.Join(errNoRace, early)
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Millisecond):
		}
	}
}
