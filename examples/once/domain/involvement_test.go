package domain

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/record/sqlite"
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
	outside := cable.SQLite{DB: db}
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
	i, err := RoomInvolvement(ctx, db, 1, 1)
	if err != nil || i.Mode != "mentions" || head(outside) != before {
		t.Fatal("preference or refresh survived rollback", i, err)
	}
}

type settingsReads struct {
	sessionDB
	count int
}

func (d *settingsReads) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	d.count++
	return d.sessionDB.QueryContext(ctx, query, args...)
}

func TestInvolvementSnapshot(t *testing.T) {
	ctx := t.Context()
	db, token := presenceDB(t)
	reads := &settingsReads{sessionDB: db}
	viewer, err := currentViewer(ctx, reads, token, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	settings, err := RoomInvolvement(ctx, reads, viewer.UserID, 1)
	if err != nil || settings.Mode != "mentions" || settings.Direct || reads.count != 2 {
		t.Fatalf("session and settings took %d reads: %+v %v", reads.count, settings, err)
	}
	// A second request resolves the same session just before revocation.
	viewer, err = currentViewer(ctx, reads, token, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DELETE FROM memberships WHERE user_id=1; UPDATE rooms SET type='Rooms::Direct'"); err != nil {
		t.Fatal(err)
	}
	if _, err := RoomInvolvement(ctx, db, viewer.UserID, 1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("read after removal", err)
	}
	if err := ChangeInvolvement(ctx, db, viewer.UserID, 1, settings.Next()); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("write after removal", err)
	}
}
