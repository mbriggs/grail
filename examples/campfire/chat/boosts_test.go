package chat

import (
	"database/sql"
	"errors"
	"os"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/testdb"
)

func TestBoosts(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	db.SetMaxOpenConns(1)
	if _, err := accounts.SetUp(ctx, db, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users(name,email_address,password_digest) VALUES('Member','m@example.org','x'),('Guest','g@example.org','x');
 INSERT INTO memberships(room_id,user_id) VALUES(1,2);
 INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'Hi','a',1),(1,2,'Hello','b',2)`)
	member := BoostTarget{MessageID: 1, Viewer: 2}
	guest := BoostTarget{MessageID: 1, Viewer: 3}
	render := func(r Reaction) ([]byte, error) { return []byte("reaction"), nil }
	if _, err := guest.List(ctx, db); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("guest list", err)
	}
	if _, err := guest.Add(ctx, db, "Hi", render); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("guest write", err)
	}
	for _, text := range []string{"", " ", "01234567890123456", "x\x00", "\xff"} {
		if _, err := member.Add(ctx, db, text, render); !errors.Is(err, ErrBoost) {
			t.Fatal(text, err)
		}
	}
	fail := func() {
		exec("CREATE TRIGGER offline BEFORE INSERT ON grail_cable_messages BEGIN SELECT RAISE(ABORT,'offline'); END")
	}
	fail()
	if _, err := member.Add(ctx, db, "lost", render); err == nil {
		t.Fatal("accepted failed append")
	}
	exec("DROP TRIGGER offline")
	for _, text := range []string{"<script>", "🔥🔥🔥🔥🔥🔥🔥🔥🔥🔥🔥🔥🔥🔥🔥🔥"} {
		if _, err := member.Add(ctx, db, text, render); err != nil {
			t.Fatal(err)
		}
	}
	checkBoostAuthors(t, db, "Member", "Member")
	exec("INSERT INTO boosts(message_id,booster_id,content,created_at) SELECT 1,1,'🎉',max(created_at)+1 FROM boosts")
	checkBoostAuthors(t, db, "Member", "Member", "Ada")
	exec("DELETE FROM boosts WHERE booster_id=1")
	list, err := member.List(ctx, db)
	if err != nil || len(list.Boosts) != 2 || list.Boosts[0].Body.HTML != "&lt;script&gt;" || list.Boosts[0].Name != "Member" || !list.Boosts[1].Body.OnlyEmoji {
		t.Fatal(list, err)
	}
	id := list.Boosts[0].ID
	for _, target := range []BoostTarget{{MessageID: 1, Viewer: 1}, {MessageID: 2, Viewer: 2}, guest} {
		if err := target.Remove(ctx, db, id, render); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(target, err)
		}
	}
	fail()
	if err := member.Remove(ctx, db, id, render); err == nil {
		t.Fatal("accepted failed removal")
	}
	exec("DROP TRIGGER offline")
	if err := member.Remove(ctx, db, id, render); err != nil {
		t.Fatal(err)
	}
	page, err := (History{Viewer: 1, Room: 1}).Page(ctx, db)
	if err != nil || len(page) != 2 || len(page[0].Boosts) != 1 || len(page[1].Boosts) != 0 {
		t.Fatal(page, err)
	}
	exec("DELETE FROM memberships WHERE user_id=2")
	if err := member.Remove(ctx, db, page[0].Boosts[0].ID, render); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("revoked", err)
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM grail_cable_messages").Scan(&count); err != nil || count != 3 {
		t.Fatal(count, err)
	}
}

func checkBoostAuthors(t *testing.T, db *sql.DB, names ...string) {
	t.Helper()
	probe := &historyProbe{DB: db}
	posts := []Post{{ID: 1, RoomID: 1}}
	if err := loadBoostsAndEmoji(t.Context(), probe, 2, posts); err != nil {
		t.Fatal(err)
	}
	boosts := posts[0].Boosts
	if probe.reads != 1 || len(boosts) != len(names) {
		t.Fatalf("got %d reads and %d boosts, want one read and %d boosts", probe.reads, len(boosts), len(names))
	}
	for i, name := range names {
		if boosts[i].Name != name || boosts[i].Avatar == "" {
			t.Fatalf("boost %d missing author %q or avatar", boosts[i].ID, name)
		}
	}
}
