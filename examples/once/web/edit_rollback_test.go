package web_test

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/once/chat"
	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web/webtest"
)

func TestMessageEditRollback(t *testing.T) {
	db, token, _ := twoReaders(t)
	var path string
	if err := db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	dsn, err := sqlitefile.ApplicationDSN(path, false)
	if err != nil {
		t.Fatal(err)
	}
	// Both edits write the file before rejecting the blank caption. Only
	// the second loses the rollback reply. Verify state on the original pool.
	var rollbacks int
	requests := sql.OpenDB(testdb.SQLiteReplies{Base: db.Driver(), DSN: dsn, Rollback: func(err error) error {
		rollbacks++
		if rollbacks == 2 {
			return errors.Join(err, context.Canceled)
		}
		return err
	}})
	defer requests.Close()
	app, err := web.Routes(requests)
	if err != nil {
		t.Fatal(err)
	}
	author := signedIn(t, app, token)
	csrf := webtest.Token(t, author.Get("/rooms/1", 200))
	author.Post("/rooms/1/messages", url.Values{"authenticity_token": {csrf}, "message[body]": {"Original"}}, 303)
	var events []report.Event
	ctx := report.WithSubscriber(t.Context(), "capture", func(_ context.Context, event report.Event) {
		events = append(events, event)
	})
	reject := func(status int) string {
		t.Helper()
		fields := url.Values{"authenticity_token": {csrf}, "message[body]": {" "}}
		file := webtest.File{Field: "message[attachment]", Name: "draft.txt", Data: []byte("draft")}
		r := webtest.Multipart(t, "/rooms/1/messages/1", fields, file)
		r.Method = "PATCH"
		r.Header.Set("Turbo-Frame", "edit_message_1")
		return author.Do(r.WithContext(ctx), status).Body.String()
	}
	const invalid = "Enter a valid message."
	if body := reject(422); !strings.Contains(body, invalid) || len(events) != 0 || rollbacks != 1 {
		t.Fatal("expected ordinary validation error", body, events, rollbacks)
	}
	if body := reject(500); strings.Contains(body, invalid) || strings.Contains(body, chat.ErrBody.Error()) || strings.Contains(body, context.Canceled.Error()) {
		t.Fatal("rendered a failed rollback", body)
	}
	if rollbacks != 2 || len(events) != 1 || events[0].Handled || !errors.Is(events[0].Err, chat.ErrBody) || !errors.Is(events[0].Err, context.Canceled) {
		t.Fatal("expected both causes in one report", rollbacks, events)
	}
	post, err := chat.Messages.Find(ctx, db, 1)
	if err != nil || post.Body != "Original" {
		t.Fatal(post.Body, err)
	}
	if n, err := chat.MessageFiles.Count(ctx, db); err != nil || n != 0 {
		t.Fatal("rejected attachment persisted", n, err)
	}
}
