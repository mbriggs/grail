package chat

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

func TestInvolvementCommit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	db.SetMaxOpenConns(2)
	head := func(log cable.Log) int64 {
		t.Helper()
		n, err := log.Head(ctx, DirectoryTopic(1))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	outside := cable.Log{DB: records}
	before := head(outside)
	cancel := errors.New("cancel preference change")
	err := records.Transaction(ctx, func(tx record.Tx) error {
		if err := ChangeInvolvement(ctx, events.Store{DB: tx}, 1, 1, "invisible"); err != nil {
			return err
		}
		if head(cable.Log{DB: tx}) != before+1 || head(outside) != before {
			t.Fatal("refresh not isolated to the outer write")
		}
		return cancel
	})
	if !errors.Is(err, cancel) {
		t.Fatal(err)
	}
	i, err := RoomInvolvement(ctx, records, 1, 1)
	if err != nil || i.Mode != "mentions" || head(outside) != before {
		t.Fatal("preference or refresh survived rollback", i, err)
	}
}

func TestInvolvementSnapshot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, token := presenceDB(t)
	records := sqlite.Wrap(db)
	reads, takeCount := testdb.SQLiteQueries(t, db)
	readsRecords := sqlite.Wrap(reads)
	viewer, err := accounts.CurrentViewer(ctx, readsRecords, token)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := RoomInvolvement(ctx, readsRecords, viewer.UserID, 1)
	if count := takeCount(); err != nil || settings.Mode != "mentions" || settings.Direct || count != 2 {
		t.Fatalf("session and settings took %d reads: %+v %v", count, settings, err)
	}
	// A second request resolves the same session just before revocation.
	viewer, err = accounts.CurrentViewer(ctx, readsRecords, token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=1; UPDATE rooms SET type='Rooms::Direct'"); err != nil {
		t.Fatal(err)
	}
	if _, err := RoomInvolvement(ctx, records, viewer.UserID, 1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("read after removal", err)
	}
	if err := ChangeInvolvement(ctx, events.Store{DB: records}, viewer.UserID, 1, settings.Next()); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("write after removal", err)
	}
}
