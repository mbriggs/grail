package domain

import (
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/testdb"
)

func TestRoomMentions(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	db.SetMaxOpenConns(1)
	if _, err := SetUp(ctx, db, Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users(name,email_address,password_digest) VALUES('Давид','d@example.org','d'),('Guest','g@example.org','g');
 INSERT INTO memberships(room_id,user_id) VALUES(1,2);
 INSERT INTO rooms(name,type,creator_id) VALUES('Closed','Rooms::Closed',1);
 INSERT INTO memberships(room_id,user_id) VALUES(2,1)`)
	if _, err := Suggestions(ctx, db, 3, 1, ""); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("nonmember lookup", err)
	}
	list, err := Suggestions(ctx, db, 1, 1, "дав")
	if err != nil || len(list) != 1 || list[0].Name != "Давид" {
		t.Fatalf("suggestions: %v %v", list, err)
	}
	token := list[0].Token
	tag := `<action-text-attachment sgid="` + token + `" content="fake"><b>impostor</b></action-text-attachment>`
	render := func(p Post) ([]byte, error) { return []byte(p.Body.HTML), nil }
	for _, bad := range []struct {
		room int64
		body string
	}{{2, tag}, {1, strings.Replace(tag, token, token+"x", 1)}} {
		if _, err := Publish(ctx, db, bad.room, 1, "Hello "+bad.body, "bad", render); !errors.Is(err, ErrBody) {
			t.Fatal("invalid reference", err)
		}
	}
	if ok, err := Messages.Exists(ctx, db); err != nil || ok {
		t.Fatal("rejected post persisted", err)
	}
	live, err := Publish(ctx, db, 1, 1, "Hello "+tag, "ok", render)
	if err != nil || string(live) != `Hello <span class="mention">Давид</span>` {
		t.Fatal(string(live), err)
	}
	m, err := Messages.Find(ctx, db, 1)
	if err != nil || m.Body != `Hello <action-text-attachment sgid="`+token+`"></action-text-attachment>` {
		t.Fatal("stored presentation", m.Body, err)
	}
	ref := MessageRef{Room: 1, Viewer: 1, ID: 1}
	exec("UPDATE users SET name='<em>New</em>' WHERE id=2")
	detail, err := ref.Find(ctx, db)
	if err != nil || !strings.Contains(detail.Editor, token) || !strings.Contains(string(detail.Post.Body.HTML), "&lt;em&gt;New&lt;/em&gt;") {
		t.Fatal("renamed", detail, err)
	}
	exec("UPDATE users SET status='banned' WHERE id=2")
	list, err = Suggestions(ctx, db, 1, 1, "")
	if err != nil || len(list) != 1 || list[0].Name != "Ada" {
		t.Fatal("inactive or outsider offered", list, err)
	}
	history, err := (History{Viewer: 1, Room: 1}).Page(ctx, db)
	if err != nil || len(history) != 1 || string(history[0].Body.HTML) != "Hello @someone" {
		t.Fatal("banned", history, err)
	}
	exec("UPDATE users SET status='active' WHERE id=2; DELETE FROM memberships WHERE user_id=2")
	detail, err = ref.Find(ctx, db)
	if err != nil || detail.Editor != "Hello @someone" {
		t.Fatal("revoked", detail, err)
	}
	if _, err := ref.Update(ctx, db, "replay "+tag, render); !errors.Is(err, ErrBody) {
		t.Fatal("stale edit", err)
	}
}
