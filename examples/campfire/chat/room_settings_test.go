package chat

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

// Between reads, remove the viewer and give the room a new name.
type roomEditProbe struct {
	sqlite.DB
	writer *sql.DB
	reads  int
}

func (p *roomEditProbe) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	p.reads++
	if p.reads == 2 {
		if _, err := p.writer.ExecContext(ctx, `BEGIN IMMEDIATE;
 DELETE FROM memberships WHERE room_id=1 AND user_id=2;
 UPDATE rooms SET name='After removal' WHERE id=1;
 COMMIT`); err != nil {
			return nil, err
		}
	}
	return p.DB.QueryContext(ctx, query, args...)
}

func TestRoomSettingsSnapshot(t *testing.T) {
	ctx := t.Context()
	db, _ := presenceDB(t)
	db.SetMaxOpenConns(2)
	if _, err := db.Exec("UPDATE rooms SET name='Before removal' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	probe := &roomEditProbe{writer: db}
	room, err := sqlite.Snapshot(ctx, db, func(reader sqlite.DB) (RoomSettings, error) {
		probe.DB = reader
		return roomSettings(ctx, probe, 2, 1, Closed)
	})
	if err != nil || probe.reads != 3 || room.CanAdminister || room.Name != "Before removal" || len(room.People) != 2 || !room.People[1].Selected {
		t.Fatalf("%d reads: %+v, %v", probe.reads, room, err)
	}
	reader, queries := testdb.SQLiteQueries(t, db)
	// BEGIN, access, avatar key, people, COMMIT. A rejected editor
	// should never reach the participant list.
	current, err := RoomForEdit(ctx, reader, 1, 1, Closed)
	if n := queries(); err != nil || n != 5 || current.Name != "After removal" || !current.CanAdminister || len(current.People) != 2 || current.People[1].Selected {
		t.Fatalf("administrator after removal: %d calls, %+v, %v", n, current, err)
	}
	_, err = RoomForEdit(ctx, reader, 2, 1, Closed)
	if n := queries(); !errors.Is(err, sql.ErrNoRows) || n != 3 {
		t.Fatalf("former member: %d calls, %v", n, err)
	}
}
