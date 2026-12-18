package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/campfirepg/web"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/report"
)

// The initial credential check sees the old address. The locked recheck
// sees the new one. Only a clean rollback is an ordinary rejection.
func TestCredentialRollback(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"login", "reset"} {
		for _, cleanup := range []string{"clean", "failed"} {
			t.Run(action+"/"+cleanup, func(t *testing.T) { credentialRollback(t, action, cleanup == "failed") })
		}
	}
}

func credentialRollback(t *testing.T, action string, fail bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	db := database(t)
	installed(t, db)
	cfg := db.Config()
	cfg.MaxConns = 1
	fault := &testdb.CommandFault{}
	cfg.ConnConfig.Tracer = fault
	requests, err := pgxpool.NewWithConfig(ctx, cfg)
	check(t, err)
	defer requests.Close()
	var pid int32
	check(t, requests.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid))
	var events []report.Event
	requestCtx := report.WithSubscriber(ctx, "test", func(_ context.Context, e report.Event) { events = append(events, e) })
	routes := web.Routes(requests)
	b := newBrowser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { routes.ServeHTTP(w, r.WithContext(requestCtx)) }))
	page, path := "/session/new", "/session"
	values := url.Values{"email_address": {"ada@example.org"}, "password": {"secret123456"}}
	cause, status, target := chat.ErrUnauthorized, 401, ""
	if action == "reset" {
		check(t, chat.RequestPasswordReset(ctx, db, "ada@example.org"))
		path = deliverResets(t, db, 1)[0]
		page = path
		values = url.Values{"_method": {"PATCH"}, "password": {"new password"}}
		cause, status, target = chat.ErrReset, 302, resets+"/new"
	}
	expect(t, b.request(page, nil, nil), 200, "")
	change, err := db.Begin(ctx)
	check(t, err)
	defer change.Rollback(ctx)
	_, err = change.Exec(ctx, "UPDATE users SET email_address='new@example.org' WHERE email_address='ada@example.org'")
	check(t, err)
	if fail {
		fault.Prefix = "rollback"
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- b.request(path, values, nil) }()
	testdb.WaitForBlock(t, ctx, change, pid, done)
	check(t, change.Commit(ctx))
	w := <-done
	if !fail {
		expect(t, w, status, target)
		if len(events) != 0 {
			t.Fatal("reported ordinary rejection")
		}
		return
	}
	fault.Check(t)
	expect(t, w, 500, "")
	if b.cookies["session_token"] != nil || b.cookies["reset_alert"] != nil {
		t.Fatal("set session or expiry notice")
	}
	if len(events) != 1 || events[0].Handled || !errors.Is(events[0].Err, cause) || !errors.Is(events[0].Err, context.Canceled) {
		t.Fatalf("expected both causes in one report, got %v", events)
	}
}
