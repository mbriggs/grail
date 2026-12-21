package events_test

import (
	"errors"
	"testing"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestLocalWakeupAfterCommit(t *testing.T) {
	db := sqlite.Wrap(testdb.SQLite(t, cable.SQLiteMigrations()))
	var hub cable.Hub
	wake, stop := hub.Subscribe("room")
	defer stop()
	ctx := t.Context()
	local := events.Store{DB: db, Hub: &hub}
	err := db.Transaction(ctx, func(tx record.Tx) error {
		if _, err := local.In(tx).Log().Broadcast(ctx, "room", nil); err != nil {
			return err
		}
		select {
		case <-wake:
			t.Fatal("uncommitted event reached the room")
		default:
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-wake:
	default:
		t.Fatal("commit did not wake the room")
	}
	if _, err := (cable.Log{DB: db}).Broadcast(t.Context(), "room", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-wake:
		t.Fatal("unrelated worker inherited the web hub")
	default:
	}
}

func TestRollbackDoesNotWakeListener(t *testing.T) {
	ctx := t.Context()
	store := events.Store{DB: sqlite.Wrap(testdb.SQLite(t, cable.SQLiteMigrations())), Hub: new(cable.Hub)}
	wake, stop := store.Hub.Subscribe("room")
	defer stop()
	rollback := errors.New("rollback")
	err := store.DB.Transaction(ctx, func(tx record.Tx) error {
		if err := tx.Transaction(ctx, func(nested record.Tx) error {
			_, err := store.In(nested).Log().Broadcast(ctx, "room", nil)
			return err
		}); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	select {
	case <-wake:
		t.Fatal("rolled back event reached the room")
	default:
	}
}
