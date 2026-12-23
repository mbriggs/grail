package chat

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

// Check display and editor markup through the same reads as the two pages.
func (ref MessageRef) displayAndEditor(ctx context.Context, db *sql.DB) (MessageDetail, error) {
	records := sqlite.Wrap(db)
	detail, err := ref.Find(ctx, records)
	if err != nil {
		return MessageDetail{}, err
	}
	edit, err := ref.Editor(ctx, records)
	detail.Editor = edit.Editor
	return detail, err
}

func TestRemoveUnrenderableMessage(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	body := strings.Repeat("<div>", 110) + "old import" + strings.Repeat("</div>", 110)
	if _, err := db.ExecContext(t.Context(), "INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,2,?,'import',1)", body); err != nil {
		t.Fatal(err)
	}
	ref := MessageRef{Room: 1, ID: 1, Viewer: accounts.Viewer{UserID: 1}}
	if _, err := ref.Find(ctx, records); !errors.Is(err, ErrBody) {
		t.Fatalf("expected a stored message that cannot render, got %v", err)
	}
	render := func(id int64) ([]byte, error) {
		if id != ref.ID {
			t.Fatalf("removed message %d", id)
		}
		return []byte("remove"), nil
	}
	if _, err := ref.Destroy(ctx, store, render); !errors.Is(err, accounts.ErrForbidden) {
		t.Errorf("without edit rights: %v", err)
	}
	ref.Viewer.Administrator = true
	if _, err := ref.Destroy(ctx, store, render); err != nil {
		t.Fatal(err)
	}
	if _, err := ref.Destroy(ctx, store, render); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("repeat removal: %v", err)
	}
}

func TestMessagePrivileges(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, token := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	render := func(Post) ([]byte, error) { return []byte("post"), nil }
	if _, err := (Draft{Body: "original"}).Publish(ctx, store, 1, 2, render); err != nil {
		t.Fatal(err)
	}
	role := func(name string) accounts.Viewer {
		t.Helper()
		if _, err := db.ExecContext(ctx, "UPDATE users SET role=? WHERE id=1", name); err != nil {
			t.Fatal(err)
		}
		v, err := accounts.CurrentViewer(ctx, records, token)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	denied := func(v accounts.Viewer) {
		t.Helper()
		ref := MessageRef{Room: 1, ID: 1, Viewer: v}
		if allowed, err := ref.CanEdit(ctx, records); err != nil || allowed {
			t.Error("preflight", allowed, err)
		}
		detail, err := ref.Find(ctx, records)
		if err != nil || detail.CanAdminister || detail.Editor != "" {
			t.Error("editor", detail.CanAdminister, err)
		}
		if _, err := ref.Editor(ctx, records); !errors.Is(err, accounts.ErrForbidden) {
			t.Error("editor permission", err)
		}
		reject := func(Post) ([]byte, error) { return nil, errors.New("unauthorized write reached renderer") }
		if _, err := ref.Update(ctx, store, Draft{Body: "replacement"}, reject); !errors.Is(err, accounts.ErrForbidden) {
			t.Error("update", err)
		}
		rejectRemoval := func(int64) ([]byte, error) { return nil, errors.New("unauthorized removal reached renderer") }
		if _, err := ref.Destroy(ctx, store, rejectRemoval); !errors.Is(err, accounts.ErrForbidden) {
			t.Error("destroy", err)
		}
	}
	admin := role("administrator")
	ref := MessageRef{Room: 1, ID: 1, Viewer: admin}
	if allowed, err := ref.CanEdit(ctx, records); err != nil || !allowed {
		t.Fatal("admin edit", allowed, err)
	}
	// A plain editor needs only the authorized lookup inside its snapshot.
	pool, calls := testdb.SQLiteQueries(t, db)
	edit, err := ref.Editor(ctx, sqlite.Wrap(pool))
	if n := calls(); err != nil || edit.Editor != "original" || n != 3+snapshotPragmas {
		t.Fatalf("editor %q in %d calls, want original in 6: %v", edit.Editor, n, err)
	}
	member := role("member")
	denied(admin)
	role("administrator")
	denied(member)
}
