package chat

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

func TestRoomSettingsSnapshot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	db.SetMaxOpenConns(2)
	if _, err := db.ExecContext(t.Context(), "UPDATE rooms SET name='Before removal' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	// Between reads, remove the viewer and give the room a new name.
	probe := beforeSecondRead(func() {
		if _, err := db.ExecContext(ctx, `BEGIN IMMEDIATE;
 DELETE FROM memberships WHERE room_id=1 AND user_id=2;
 UPDATE rooms SET name='After removal' WHERE id=1;
 COMMIT`); err != nil {
			t.Fatal(err)
		}
	})
	room, err := sqlite.Snapshot(ctx, sqlite.Wrap(db), func(reader record.DB) (RoomSettings, error) {
		probe.DB = reader
		return roomSettings(ctx, probe, 2, 1, Closed)
	})
	if err != nil || probe.reads != 3 || room.CanAdminister || room.Name != "Before removal" || len(room.People) != 2 || !room.People[1].Selected {
		t.Fatalf("%d reads: %+v, %v", probe.reads, room, err)
	}
	reader, queries := testdb.SQLiteQueries(t, db)
	readerRecords := sqlite.Wrap(reader)
	// BEGIN, access, avatar key, people, COMMIT. A rejected editor
	// should never reach the participant list.
	current, err := RoomForEdit(ctx, readerRecords, 1, 1, Closed)
	if n := queries(); err != nil || n != 5+snapshotPragmas || current.Name != "After removal" || !current.CanAdminister || len(current.People) != 2 || current.People[1].Selected {
		t.Fatalf("administrator after removal: %d calls, %+v, %v", n, current, err)
	}
	_, err = RoomForEdit(ctx, readerRecords, 2, 1, Closed)
	if n := queries(); !errors.Is(err, sql.ErrNoRows) || n != 3+snapshotPragmas {
		t.Fatalf("former member: %d calls, %v", n, err)
	}
}
