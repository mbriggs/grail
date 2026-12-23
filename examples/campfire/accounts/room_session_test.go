package accounts

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/mbriggs/grail/record/sqlite"
)

// A session that ended before a grant was never authorized for that room.
// Commit the handoff if the reader tries a second statement.
type grantBetweenReads struct {
	sqlite.DB
	writer *sql.DB
	reads  int
}

func (g *grantBetweenReads) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	g.reads++
	if g.reads == 2 {
		if _, err := g.writer.ExecContext(ctx, `BEGIN IMMEDIATE; DELETE FROM sessions WHERE user_id=1;
 INSERT INTO memberships(room_id,user_id) VALUES(1,1); COMMIT`); err != nil {
			return nil, err
		}
	}
	return g.DB.QueryContext(ctx, query, args...)
}

func TestRoomSession(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, token := presenceDB(t)
	records := sqlite.Wrap(db)
	session := &RoomSession{Token: token, UserID: 1, RoomID: 1}
	if _, err := session.Member(ctx, records); err != nil {
		t.Fatal(err)
	}
	if _, err := (&RoomSession{Token: token, UserID: 2, RoomID: 1}).Member(ctx, records); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("wrong socket owner", err)
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=1"); err != nil {
		t.Fatal(err)
	}
	reader := &grantBetweenReads{DB: db, writer: db}
	if _, err := session.Member(ctx, sqlite.Wrap(reader)); !errors.Is(err, sql.ErrNoRows) || reader.reads != 1 {
		t.Fatalf("session and membership took %d reads, expected rejection, got %v", reader.reads, err)
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE sessions SET expires_at=0 WHERE user_id=1; INSERT INTO memberships(room_id,user_id) VALUES(1,1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Member(ctx, records); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("expired session", err)
	}
}
