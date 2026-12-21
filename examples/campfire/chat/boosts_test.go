package chat

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

func TestBoosts(t *testing.T) {
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	db.SetMaxOpenConns(1)
	if _, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"}); err != nil {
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
	if _, err := guest.List(ctx, records); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("guest list", err)
	}
	if _, err := guest.Add(ctx, store, "Hi", render); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("guest write", err)
	}
	for _, text := range []string{"", " ", "01234567890123456", "x\x00", "\xff"} {
		if _, err := member.Add(ctx, store, text, render); !errors.Is(err, ErrBoost) {
			t.Fatal(text, err)
		}
	}
	fail := func() {
		exec("CREATE TRIGGER offline BEFORE INSERT ON grail_cable_messages BEGIN SELECT RAISE(ABORT,'offline'); END")
	}
	fail()
	if _, err := member.Add(ctx, store, "lost", render); err == nil {
		t.Fatal("accepted failed append")
	}
	exec("DROP TRIGGER offline")
	for _, text := range []string{"<script>", "🔥🔥🔥🔥🔥🔥🔥🔥🔥🔥🔥🔥🔥🔥🔥🔥"} {
		if _, err := member.Add(ctx, store, text, render); err != nil {
			t.Fatal(err)
		}
	}
	checkBoostAuthors(t, db, "Member", "Member")
	exec("INSERT INTO boosts(message_id,booster_id,content,created_at) SELECT 1,1,'🎉',max(created_at)+1 FROM boosts")
	checkBoostAuthors(t, db, "Member", "Member", "Ada")
	exec("DELETE FROM boosts WHERE booster_id=1")
	list, err := member.List(ctx, records)
	if err != nil || len(list.Boosts) != 2 || list.Boosts[0].Body.HTML != "&lt;script&gt;" || list.Boosts[0].Name != "Member" || !list.Boosts[1].Body.OnlyEmoji {
		t.Fatal(list, err)
	}
	id := list.Boosts[0].ID
	for _, target := range []BoostTarget{{MessageID: 1, Viewer: 1}, {MessageID: 2, Viewer: 2}, guest} {
		if removeErr := target.Remove(ctx, store, id, render); !errors.Is(removeErr, sql.ErrNoRows) {
			t.Fatal(target, removeErr)
		}
	}
	fail()
	if removeErr := member.Remove(ctx, store, id, render); removeErr == nil {
		t.Fatal("accepted failed removal")
	}
	exec("DROP TRIGGER offline")
	if removeErr := member.Remove(ctx, store, id, render); removeErr != nil {
		t.Fatal(removeErr)
	}
	exec("INSERT INTO avatars(user_id,data,version) VALUES(2,x'01',17)")
	page, err := (History{Viewer: 1, Room: 1}).Page(ctx, records)
	if err != nil || len(page) != 2 || len(page[0].Boosts) != 1 || len(page[1].Boosts) != 0 {
		t.Fatal(page, err)
	}
	// Ada wrote the first message. Member boosted it and wrote the second.
	if !strings.Contains(page[0].Avatar, "?v=i") || !strings.HasSuffix(page[1].Avatar, "?v=p11") ||
		page[0].Boosts[0].Avatar != page[1].Avatar {
		t.Fatal("history and reactions must use each author's own portrait")
	}
	exec("DELETE FROM memberships WHERE user_id=2")
	if err := member.Remove(ctx, store, page[0].Boosts[0].ID, render); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("revoked", err)
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM grail_cable_messages").Scan(&count); err != nil || count != 3 {
		t.Fatal(count, err)
	}
}

func TestBoostTransaction(t *testing.T) {
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	if _, err := db.ExecContext(t.Context(), "INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'Hi','a',1)"); err != nil {
		t.Fatal(err)
	}
	target := BoostTarget{MessageID: 1, Viewer: 2}
	render := func(r Reaction) ([]byte, error) { return []byte(r.Body.Text), nil }
	abort := errors.New("outer rollback")
	check := func(want int) {
		t.Helper()
		n, err := Boosts.Count(ctx, records)
		if err != nil || n != int64(want) {
			t.Fatal(n, err)
		}
		events, err := (cable.Log{DB: records}).Read(ctx, Topic(1), 0, 10)
		if err != nil || len(events) != want {
			t.Fatal(events, err)
		}
		if want == 2 && (string(events[0].Payload) != "👍" || string(events[1].Payload) != "🎉") {
			t.Fatal("wrong boost order", events)
		}
	}
	var first Reaction
	for _, outcome := range []error{abort, nil} {
		err := records.Transaction(ctx, func(tx record.Tx) error {
			var err error
			first, err = target.Add(ctx, events.Store{DB: tx}, "👍", render)
			if err != nil {
				return err
			}
			if _, err := target.Add(ctx, events.Store{DB: tx}, "🎉", render); err != nil {
				return err
			}
			return outcome
		})
		if !errors.Is(err, outcome) {
			t.Fatal(err)
		}
		if outcome != nil {
			check(0)
		}
	}
	check(2)
	err := records.Transaction(ctx, func(tx record.Tx) error {
		if err := target.Remove(ctx, events.Store{DB: tx}, first.ID, render); err != nil {
			return err
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	check(2)
	ref := MessageRef{Room: 1, ID: 1, Viewer: accounts.Viewer{UserID: 1}}
	if _, err := ref.Destroy(ctx, events.Store{DB: records}, renderRemoval); err != nil {
		t.Fatal(err)
	}
	if n, err := Boosts.Count(ctx, records); err != nil || n != 0 {
		t.Fatal("orphaned boosts", n, err)
	}
}

func checkBoostAuthors(t *testing.T, db *sql.DB, names ...string) {
	t.Helper()
	reader, take := testdb.SQLiteQueries(t, db)
	posts := []Post{{ID: 1, RoomID: 1}}
	if err := loadBoostsAndEmoji(t.Context(), sqlite.Wrap(reader), 2, posts); err != nil {
		t.Fatal(err)
	}
	boosts := posts[0].Boosts
	if reads := take(); reads != 1 || len(boosts) != len(names) {
		t.Fatalf("got %d reads and %d boosts, want one read and %d boosts", reads, len(boosts), len(names))
	}
	for i, name := range names {
		if boosts[i].Name != name || boosts[i].Avatar == "" {
			t.Fatalf("boost %d missing author %q or avatar", boosts[i].ID, name)
		}
	}
}
