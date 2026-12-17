package domain

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/once/imports"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/testdb"
)

func exportHistory(t *testing.T, source string) history {
	t.Helper()
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	if _, err := SetUp(t.Context(), db, Registration{Name: "Jason", Email: "jason@37signals.com", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("../testdata/" + source + "_export.zip")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := imports.Inspect(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	return history{db: db, creator: 1, plan: plan, limit: 1024, fetch: func(ctx context.Context, path string, f imports.File) (*storage.Upload, error) {
		if source == "discord" {
			return plan.Download(ctx, path, f, 1024)
		}
		data := []byte("Ship it")
		return storage.SpoolUpload(bytes.NewReader(data), f.Name, "", 1024)
	}}
}

func checkHistory(t *testing.T, db *sql.DB, checks map[string]int) {
	t.Helper()
	for condition, want := range checks {
		var n int
		if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM "+condition).Scan(&n); err != nil || n != want {
			t.Errorf("%s: %d want %d (%v)", condition, n, want, err)
		}
	}
}

func TestImportHistory(t *testing.T) {
	for _, source := range []string{"slack", "discord"} {
		t.Run(source, func(t *testing.T) {
			h := exportHistory(t, source)
			for range 2 {
				if err := h.run(t.Context()); err != nil {
					t.Fatal(err)
				}
				h.fetch = func(context.Context, string, imports.File) (*storage.Upload, error) {
					t.Fatal("replay fetched a file")
					return nil, nil
				}
			}
			checkHistory(t, h.db, map[string]int{
				"memberships WHERE unread_at IS NOT NULL": 0, "grail_jobs_pending": 0, "grail_cable_messages": 0,
				"message_file_parts WHERE data=CAST('Ship it' AS BLOB)":         1,
				"message_search_index WHERE message_search_index MATCH 'notes'": map[string]int{"slack": 3, "discord": 1}[source],
				"message_search_index WHERE body='notes.txt'":                   1,
				"message_search_index WHERE body='Notes from the call'":         map[string]int{"slack": 1}[source],
				"message_search_index WHERE body='Saw your note in #design'":    map[string]int{"slack": 1}[source],
				"users WHERE name='Mira Lund'":                                  1,
				"messages WHERE body LIKE '%<blockquote><div>Morning%'":         map[string]int{"slack": 1, "discord": 2}[source],
			})
			if source == "slack" {
				checkHistory(t, h.db, map[string]int{
					"messages": 10, "rooms": 4, "boosts": 3, "users": 6, "rooms WHERE id=1 AND messages_count=7": 1,
					"memberships JOIN rooms ON rooms.id=room_id WHERE rooms.name='leadership'":                                 2,
					"memberships JOIN rooms ON rooms.id=room_id WHERE rooms.type='Rooms::Direct' AND involvement='everything'": 2,
					"users WHERE name IN ('Pia Guest','Otto Berg') AND status='deactivated'":                                   2,
					"messages WHERE creator_id=1 AND created_at=1709280000000100":                                              1,
					"boosts WHERE content='👍🏼' AND created_at=1709280000000100":                                                1,
				})
			} else {
				checkHistory(t, h.db, map[string]int{
					"messages": 5, "rooms": 2, "users": 4, "boosts": 2, "rooms WHERE name='general' AND type='Rooms::Closed' AND messages_count=5": 1,
					"memberships WHERE room_id=2": 4, "import_origins WHERE room_id=2": 2,
					"messages WHERE body LIKE '%Thread reply%' AND body LIKE '%Morning team%'": 1,
					"messages WHERE created_at=1709283720001000 AND body=''":                   1,
				})
			}
		})
	}
}

func TestImportAtomicity(t *testing.T) {
	h := exportHistory(t, "slack")
	ctx := t.Context()
	exec := func(query string) {
		t.Helper()
		if _, err := h.db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	m := imports.Message{Key: "slack/message/C01/1", Parts: []string{"hello"}, CreatedAt: time.Now(), Files: []imports.File{{Name: "a.txt"}}, Reactions: []imports.Reaction{{Content: "👍", People: []imports.Person{{ID: "U02", Name: "Mira"}, {ID: "U02", Name: "Mira"}}}}}
	exec(`CREATE TRIGGER stop_import BEFORE INSERT ON import_origins WHEN NEW.message_id IS NOT NULL BEGIN SELECT RAISE(ABORT,'late fault'); END`)
	if err := h.write(ctx, 1, m); err == nil || !strings.Contains(err.Error(), "late fault") {
		t.Fatal(err)
	}
	checkHistory(t, h.db, map[string]int{"users": 1, "messages": 0, "message_files": 0, "message_search_index": 0, "boosts": 0, "import_origins": 0})
	exec("DROP TRIGGER stop_import")
	// Force both callers past the fast check before either starts its transaction.
	h.db.SetMaxOpenConns(2)
	download := h.fetch
	ready := make(chan struct{}, 2)
	release := make(chan struct{})
	h.fetch = func(ctx context.Context, path string, f imports.File) (*storage.Upload, error) {
		ready <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return download(ctx, path, f)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- h.write(ctx, 1, m) }()
	}
	for range 2 {
		select {
		case <-ready:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(release)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	checkHistory(t, h.db, map[string]int{"users": 2, "messages": 2, "message_files": 1, "message_search_index": 2, "boosts": 1, "import_origins": 2})
	exec("DELETE FROM messages")
	h.fetch = download
	if err := h.write(ctx, 1, m); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, h.db, map[string]int{"messages": 2, "boosts": 1})
}

func TestImportBoundaries(t *testing.T) {
	h := exportHistory(t, "discord")
	ctx := t.Context()
	h.creator = 999
	if err := h.run(ctx); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	h.creator = 1
	h.fetch = func(context.Context, string, imports.File) (*storage.Upload, error) { return nil, nil }
	if err := h.run(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.write(ctx, 1, imports.Message{Key: "discord/message/900", ReplyTo: "discord/message/301", CreatedAt: time.Now(), Parts: []string{"public reply"}}); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, h.db, map[string]int{"messages WHERE room_id=1 AND body LIKE '%Morning%'": 0, "messages WHERE body LIKE '%notes.txt couldn%copied over%'": 1})
}

func TestResumeHistory(t *testing.T) {
	h := exportHistory(t, "discord")
	ctx := t.Context()
	interrupted := errors.New("worker stopped")
	h.fetch = func(context.Context, string, imports.File) (*storage.Upload, error) { return nil, interrupted }
	if err := h.run(ctx); err != interrupted {
		t.Fatal(err)
	}
	checkHistory(t, h.db, map[string]int{"messages": 1, "boosts": 2, "message_files": 0})
	if err := ImportHistory(ctx, h.db, h.creator, h.plan, 1024); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, h.db, map[string]int{"messages": 5, "boosts": 2, "message_files": 1, "users": 4})
	// A deleted destination must release both the channel and thread keys.
	if _, err := h.db.ExecContext(ctx, "DELETE FROM rooms WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, h.db, map[string]int{"messages": 0, "import_origins WHERE room_id IS NOT NULL": 0})
	if err := ImportHistory(ctx, h.db, h.creator, h.plan, 1024); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, h.db, map[string]int{"messages": 5, "boosts": 2, "message_files": 1, "users": 4, "rooms WHERE id>2": 1})
}
