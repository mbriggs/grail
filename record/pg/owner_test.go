package pg_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
)

type roomOwner struct{ ID int64 }
type ownedMessage struct {
	Body        string
	ID          int64
	RoomID      int64 `db:"room_id"`
	LockVersion int64 `db:"lock_version"`
}

func TestOwnedMessage(t *testing.T) {
	const ddl = `CREATE TABLE rooms(id INTEGER PRIMARY KEY);
 INSERT INTO rooms VALUES (1),(2);
 CREATE TABLE messages(id INTEGER PRIMARY KEY,room_id INTEGER NOT NULL REFERENCES rooms(id),body TEXT NOT NULL,lock_version INTEGER NOT NULL);`
	keys := []string{"id"}
	fields := []string{"id", "room_id", "body"}
	fk := []string{"room_id"}
	key := func(room *roomOwner) []arel.Argument { return []arel.Argument{arel.Arg("pg_catalog", "int4", room.ID)} }
	attach := func(*roomOwner, []ownedMessage) {}
	t.Run("postgres", func(t *testing.T) {
		db := testdb.Postgres(t)
		if _, err := db.Exec(t.Context(), ddl); err != nil {
			t.Fatal(err)
		}
		q := pgRelation[ownedMessage]("", "messages")
		edge := record.NewAssociation("room.messages", q, fk, key, attach).WithParentKeys(keys)
		store := pgStore[ownedMessage]("", "messages", keys, fields, nil).WithLockVersion()
		exerciseOwner[record.DB](t, pgdb.Wrap(db), store, edge.For(&roomOwner{1}), func(ctx context.Context) {
			if _, err := db.Exec(ctx, "UPDATE messages SET room_id=2"); err != nil {
				t.Fatal(err)
			}
		})
	})
	t.Run("sqlite", func(t *testing.T) {
		db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "room.db")+"?_pragma=foreign_keys(1)")
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, db)
		if _, err := db.ExecContext(t.Context(), ddl); err != nil {
			t.Fatal(err)
		}
		q := sqliteRelation("", "messages", []string{"id", "room_id", "body", "lock_version"}, func(m *ownedMessage) []any { return []any{&m.ID, &m.RoomID, &m.Body, &m.LockVersion} })
		edge := record.NewAssociation("room.messages", q, fk, key, attach).WithParent("rooms", keys)
		store := sqliteStore[ownedMessage]("", "messages", keys, fields, nil).WithLockVersion()
		exerciseOwner[record.DB](t, sqlite.Wrap(db), store, edge.For(&roomOwner{1}), func(ctx context.Context) {
			if _, err := db.ExecContext(ctx, "UPDATE messages SET room_id=2"); err != nil {
				t.Fatal(err)
			}
		})
	})
}

func exerciseOwner[D any](t *testing.T, db D, store record.StoreFor[ownedMessage, D], scope arel.Scope[*ownedMessage], move func(context.Context)) {
	ctx := t.Context()
	id, room := arel.Column[*ownedMessage, int64]("id"), arel.Column[*ownedMessage, int64]("room_id")
	body := arel.Column[*ownedMessage, string]("body")
	messages := store.ForOwner(arel.Query(scope), func(m ownedMessage, _ bool) ([]any, record.Row[ownedMessage], error) {
		return []any{m.ID, m.LockVersion}, nil, nil
	})
	if _, err := messages.Create(ctx, db, id.Set(1), body.Set("draft"), room.Set(2)); err == nil {
		t.Fatal("owner override")
	}
	m, err := messages.Create(ctx, db, id.Set(1), body.Set("draft"))
	if err != nil || m.RoomID != 1 || m.LockVersion != 0 {
		t.Fatal(m, err)
	}

	if _, updateErr := messages.Update(ctx, db, m, room.Set(2)); updateErr == nil {
		t.Fatal("owner transfer")
	}
	saved, err := messages.Update(ctx, db, m, body.Set("edited"))
	if err != nil || saved.LockVersion != 1 || saved.Body != "edited" {
		t.Fatal(saved, err)
	}
	if _, updateErr := messages.Update(ctx, db, m, body.Set("stale")); !errors.Is(updateErr, record.ErrStale) {
		t.Fatal(updateErr)
	}
	if _, err = messages.Sync(ctx, db, &m, true); !errors.Is(err, record.ErrStale) {
		t.Fatal("deleted a stale version", err)
	}
	if _, err = messages.Sync(ctx, db, nil, true); err == nil {
		t.Fatal("removed an unsaved row")
	}
	added, err := messages.Sync(ctx, db, nil, false, id.Set(2), body.Set("second"))
	if err != nil || added.RoomID != 1 || added.LockVersion != 0 {
		t.Fatal(added, err)
	}
	if _, err = messages.Sync(ctx, db, &added, false, room.Set(2)); err == nil {
		t.Fatal("reassigned the owner")
	}
	changed, err := messages.Sync(ctx, db, &added, false, body.Set("updated"))
	if err != nil || changed.Body != "updated" || changed.LockVersion != 1 {
		t.Fatal(changed, err)
	}
	deleted, err := messages.Sync(ctx, db, &changed, true, body.Set("ignored"))
	if err != nil || deleted != changed {
		t.Fatal(deleted, err)
	}
	if _, err = messages.Sync(ctx, db, &changed, true); !errors.Is(err, record.ErrStale) {
		t.Fatal("missing child", err)
	}
	// Deliberately keep the version unchanged. Only the owner filter can
	// prevent a stale writer from modifying or even refreshing the moved row.
	move(ctx)
	if _, err = messages.Sync(ctx, db, &saved, true); !errors.Is(err, record.ErrStale) {
		t.Fatal("deleted a moved row", err)
	}

	for _, changes := range []record.Row[ownedMessage]{nil, {body.Set("wrong room")}} {
		if _, updateErr := messages.Update(ctx, db, saved, changes...); !errors.Is(updateErr, record.ErrStale) {
			t.Fatal(updateErr)
		}
	}
	got, err := store.Find(ctx, db, m.ID)
	if err != nil || got.RoomID != 2 || got.Body != "edited" || got.LockVersion != 1 {
		t.Fatal(got, err)
	}
}
