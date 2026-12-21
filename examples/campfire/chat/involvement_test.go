package chat

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

func TestInvolvementCommit(t *testing.T) {
	ctx := t.Context()
	db, _ := presenceDB(t)
	db.SetMaxOpenConns(2)
	head := func(log cable.SQLite) int64 {
		t.Helper()
		n, err := log.Head(ctx, DirectoryTopic(1))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	outside := cable.SQLite{DB: sqlite.Wrap(db)}
	before := head(outside)
	cancel := errors.New("cancel preference change")
	err := sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		if err := ChangeInvolvement(ctx, tx, 1, 1, "invisible"); err != nil {
			return err
		}
		if head(cable.SQLite{DB: tx}) != before+1 || head(outside) != before {
			t.Fatal("refresh not isolated to the outer write")
		}
		return cancel
	})
	if !errors.Is(err, cancel) {
		t.Fatal(err)
	}
	i, err := RoomInvolvement(ctx, sqlite.Wrap(db), 1, 1)
	if err != nil || i.Mode != "mentions" || head(outside) != before {
		t.Fatal("preference or refresh survived rollback", i, err)
	}
}

func TestInvolvementSnapshot(t *testing.T) {
	ctx := t.Context()
	db, token := presenceDB(t)
	reads, takeCount := testdb.SQLiteQueries(t, db)
	viewer, err := accounts.CurrentViewer(ctx, reads, token)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := RoomInvolvement(ctx, sqlite.Wrap(reads), viewer.UserID, 1)
	if count := takeCount(); err != nil || settings.Mode != "mentions" || settings.Direct || count != 2 {
		t.Fatalf("session and settings took %d reads: %+v %v", count, settings, err)
	}
	// A second request resolves the same session just before revocation.
	viewer, err = accounts.CurrentViewer(ctx, reads, token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=1; UPDATE rooms SET type='Rooms::Direct'"); err != nil {
		t.Fatal(err)
	}
	if _, err := RoomInvolvement(ctx, sqlite.Wrap(db), viewer.UserID, 1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("read after removal", err)
	}
	if err := ChangeInvolvement(ctx, db, viewer.UserID, 1, settings.Next()); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("write after removal", err)
	}
}
