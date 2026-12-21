package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestDemo(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "sample?#.sqlite3")
	t.Setenv("GRAIL_SQLITE_PATH", path)
	t.Setenv("GRAIL_ENV", "production")
	if err := run(ctx, []string{"populate"}); err == nil {
		t.Fatal("accepted production")
	}
	t.Setenv("GRAIL_ENV", "development")
	if err := populate(ctx, 3, 2, 4, "sample password"); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, []string{"populate"}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("second populate: %v", err)
	}
	db, err := sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	check := func(query string, want int, args ...any) {
		t.Helper()
		var got int
		if err := record.ScanRow(ctx, db, query, args, &got); err != nil || got != want {
			t.Fatalf("%s: %d, %v, want %d", query, got, err, want)
		}
	}
	check("SELECT count(*) FROM sessions", 0)
	check("SELECT count(*) FROM memberships", 6)
	check("SELECT count(*) FROM rooms WHERE messages_count=4", 2)
	check("SELECT count(*) FROM message_search_index WHERE message_search_index MATCH 'Message'", 8)
	check("SELECT count(*) FROM grail_cable_messages WHERE topic=?", 0, chat.Topic(1))
	if _, err := accounts.SignIn(ctx, db, "reader1@example.test", "sample password", ""); err != nil {
		t.Fatal(err)
	}
	args := []string{"post", "-room", "1", "-count", "2", "-interval", "1ms"}
	if err := run(ctx, args); err != nil {
		t.Fatal(err)
	}
	check("SELECT count(*) FROM grail_cable_messages WHERE topic=?", 2, chat.Topic(1))
	check("SELECT messages_count FROM rooms WHERE id=1", 6)
	if _, err := db.Exec(ctx, "DELETE FROM grail_metadata WHERE key='campfire_demo'"); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, args); err == nil {
		t.Fatal("posted outside demo database")
	}
	check("SELECT count(*) FROM messages", 10)
}

func TestDemoOptions(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "first.sqlite3")
	t.Setenv("GRAIL_ENV", "development")
	t.Setenv("GRAIL_SQLITE_PATH", path)
	for _, args := range [][]string{nil, {"unknown"}, {"populate", "-rooms", "0"}, {"populate", "-users", "0"}, {"populate", "-messages", "-1"}, {"populate", "-rooms", "x"}, {"post"}, {"post", "-interval", "x"}, {"post", "-room", "1", "-count", "0"}, {"post", "-room", "1", "-interval", "-1s"}} {
		if err := run(ctx, args); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	if err := run(ctx, []string{"populate", "-rooms", "1", "-users", "1", "-messages", "0"}); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, []string{"post", "-room", "2"}); err == nil {
		t.Fatal("posted in missing room")
	}
	if err := run(ctx, []string{"post", "-room", "1", "-count", "1"}); err != nil {
		t.Fatal(err)
	}
}
