package web_test

import (
	"context"
	"database/sql"
	"errors"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/internal/testcases"
	fault "github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web/webtest"
)

func TestMessageEditRollback(t *testing.T) {
	t.Parallel()
	db, token, member := twoReaders(t)
	records := sqlite.Wrap(db)
	path := testdb.SQLitePath(t, db)
	dsn, err := sqlitefile.ApplicationDSN(path, false)
	if err != nil {
		t.Fatal(err)
	}
	// Repeat each rejection with a lost rollback reply. Verify state on the
	// original pool after both edits write the file and reject the reference.
	var rollbacks int
	requests := sql.OpenDB(fault.SQLiteReplies{Base: db.Driver(), DSN: dsn, Rollback: func(err error) error {
		rollbacks++
		if rollbacks%2 == 0 {
			return errors.Join(err, context.Canceled)
		}
		return err
	}})
	defer testcases.Close(t, requests)
	app, err := web.Routes(sqlite.Wrap(requests))
	if err != nil {
		t.Fatal(err)
	}
	author := signedIn(t, app, token)
	csrf := author.GetToken("/rooms/1")
	author.Post("/rooms/1/messages", url.Values{"authenticity_token": {csrf}, "message[body]": {"Original"}}, 303)
	var events []report.Event
	ctx := report.WithSubscriber(t.Context(), "capture", func(_ context.Context, event report.Event) {
		events = append(events, event)
	})
	reject := func(status int) string {
		t.Helper()
		const invalidReference = `<action-text-attachment sgid="invalid"></action-text-attachment>`
		fields := url.Values{"authenticity_token": {csrf}, "message[body]": {invalidReference}}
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
	failedRollback := func(err, op error) bool {
		failure, ok := errors.AsType[*record.RollbackError](err)
		return ok && errors.Is(failure.OpErr, op) && !errors.Is(err, op) && errors.Is(err, context.Canceled)
	}
	if rollbacks != 2 || len(events) != 1 || events[0].Handled || !failedRollback(events[0].Err, chat.ErrBody) {
		t.Fatal("expected both causes in one report", rollbacks, events)
	}
	post, err := chat.Messages.Find(ctx, records, 1)
	if err != nil || post.Body != "Original" {
		t.Fatal(post.Body, err)
	}
	if n, err := chat.MessageFiles.Count(ctx, records); err != nil || n != 0 {
		t.Fatal("rejected attachment persisted", n, err)
	}

	reader := signedIn(t, app, member)
	for _, status := range []int{403, 500} {
		req := httptest.NewRequestWithContext(ctx, "GET", "/rooms/1/messages/1/edit", nil)
		if body := reader.Do(req, status).Body.String(); strings.Contains(body, "Original") {
			t.Fatal("denied editor returned the message")
		}
	}
	if rollbacks != 4 || len(events) != 2 || events[1].Handled || !failedRollback(events[1].Err, accounts.ErrForbidden) {
		t.Fatal("expected a single report for the failed editor rollback", rollbacks, events)
	}
}
