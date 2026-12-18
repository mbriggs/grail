package main

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/campfirepg/web"
)

func TestLiveMessages(t *testing.T) {
	t.Parallel()
	db := database(t)
	b, _ := installed(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	var hub cable.Hub
	ready := hub.Ready()
	done := make(chan struct{})
	go func() { defer close(done); hub.Listen(ctx, db.Config().ConnConfig) }()
	defer func() { cancel(); <-done }()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	server := httptest.NewServer(web.Config{Cable: &hub}.Routes(db))
	defer server.Close()
	req, err := http.NewRequestWithContext(ctx, "GET", server.URL+"/rooms/1/events", nil)
	check(t, err)
	req.AddCookie(b.cookies["session_token"])
	res, err := server.Client().Do(req)
	check(t, err)
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatal(res.Status)
	}
	lines := bufio.NewScanner(res.Body)
	event := func(want string) {
		t.Helper()
		if !lines.Scan() || lines.Text() != "data: "+want || !lines.Scan() || lines.Text() != "" {
			t.Fatalf("want %q, got %q (%v)", want, lines.Text(), lines.Err())
		}
	}
	event("refresh")
	u := chat.User{ID: 1}
	_, err = u.Post(ctx, db, 1, chat.Post{Body: "private text"})
	check(t, err)
	event("refresh")
	check(t, chat.RemoveRoom(ctx, db, u, 1, false))
	event("revoked")
	if lines.Scan() || lines.Err() != nil {
		t.Fatal("stream did not end cleanly", lines.Err())
	}
	worked, err := chat.DestroyOneRoom(ctx, db)
	check(t, err)
	if !worked {
		t.Fatal("no cleanup")
	}
	count, err := chat.Messages.Count(ctx, db)
	check(t, err)
	if count != 0 {
		t.Fatal("room messages left behind")
	}
}

func TestShutdownEndsEvents(t *testing.T) {
	t.Parallel()
	db := database(t)
	b, _ := installed(t, db)
	routes := web.Config{Cable: new(cable.Hub)}.Routes(db)
	server := httptest.NewServer(routes)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/rooms/1/events", nil)
	check(t, err)
	req.AddCookie(b.cookies["session_token"])
	res, err := server.Client().Do(req)
	check(t, err)
	defer res.Body.Close()
	lines := bufio.NewScanner(res.Body)
	if !lines.Scan() || lines.Text() != "data: refresh" || !lines.Scan() {
		t.Fatal("stream did not open", res.Status, lines.Err())
	}
	check(t, routes.Shutdown(ctx))
	if lines.Scan() || lines.Err() != nil {
		t.Fatal("stream did not end on shutdown", lines.Err())
	}
}
